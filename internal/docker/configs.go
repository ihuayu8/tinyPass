package docker

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// MaxSwarmConfigBytes is Docker Swarm's hard limit per Config/Secret object (500 KB).
const MaxSwarmConfigBytes = 500 * 1024

// ResolvedConfigMount represents a single materialized ConfigMap/Secret key ready to be
// mounted into a Swarm service (via native Swarm Config/Secret) or a Compose stack.
type ResolvedConfigMount struct {
	RefID            string `json:"ref_id,omitempty"`
	ConfigMapID      string `json:"config_map_id"`
	ConfigMapName    string `json:"config_map_name"`
	Kind             string `json:"kind"` // config | secret
	Version          int    `json:"version"`
	Key              string `json:"key"`
	TargetPath       string `json:"target_path"`
	FileMode         string `json:"file_mode,omitempty"`
	TargetSubService string `json:"target_sub_service,omitempty"`
	Content          string `json:"content"`
}

// SwarmConfigFileTarget maps to Docker Engine API ContainerSpec.Configs[].File / Secrets[].File.
type SwarmConfigFileTarget struct {
	Name string `json:"Name"`
	UID  string `json:"UID"`
	GID  string `json:"GID"`
	Mode uint32 `json:"Mode"`
}

// SwarmConfigMount attaches an immutable Docker Swarm Config to a Swarm service container.
type SwarmConfigMount struct {
	ConfigID   string                `json:"ConfigID"`
	ConfigName string                `json:"ConfigName"`
	File       SwarmConfigFileTarget `json:"File"`
}

// SwarmSecretMount attaches an immutable Docker Swarm Secret to a Swarm service container.
type SwarmSecretMount struct {
	SecretID   string                `json:"SecretID"`
	SecretName string                `json:"SecretName"`
	File       SwarmConfigFileTarget `json:"File"`
}

// ParseFileMode parses an octal permission string like "0644" or "600" into uint32.
func ParseFileMode(raw string, fallback uint32) uint32 {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fallback
	}
	v, err := strconv.ParseUint(trimmed, 8, 32)
	if err != nil || v == 0 || v > 0o777 {
		return fallback
	}
	return uint32(v)
}

// swarmConfigObjectName generates a deterministic, <= 64 char Docker Swarm Config/Secret name
// incorporating a content hash so updates create a new immutable object and trigger rolling updates.
func swarmConfigObjectName(prefix, serviceID, key, content string) string {
	svcShort := strings.ToLower(strings.TrimSpace(serviceID))
	if len(svcShort) > 8 {
		svcShort = svcShort[len(svcShort)-8:]
	}
	sum := sha256.Sum256([]byte(key + "\x00" + content))
	hash10 := hex.EncodeToString(sum[:5])
	keySlug := sanitizeName(key)
	if len(keySlug) > 24 {
		keySlug = keySlug[:24]
	}
	name := fmt.Sprintf("tp-%s-%s-%s-%s", prefix, svcShort, keySlug, hash10)
	if len(name) > 63 {
		name = name[:63]
	}
	return strings.TrimRight(name, "-.")
}

type swarmNamedObject struct {
	ID   string `json:"ID"`
	Spec struct {
		Name   string            `json:"Name"`
		Labels map[string]string `json:"Labels"`
	} `json:"Spec"`
}

func (c *Client) findSwarmObjectByName(ctx context.Context, resourcePath, name string) (string, error) {
	var list []swarmNamedObject
	if err := c.doJSON(ctx, http.MethodGet, resourcePath, nil, &list); err != nil {
		return "", err
	}
	for _, item := range list {
		if item.Spec.Name == name && item.ID != "" {
			return item.ID, nil
		}
	}
	return "", nil
}

// EnsureSwarmConfig creates (or reuses by immutable name) a Docker Swarm Config object.
func (c *Client) EnsureSwarmConfig(ctx context.Context, name, content string, labels map[string]string) (string, error) {
	if len(content) > MaxSwarmConfigBytes {
		return "", fmt.Errorf("config %q exceeds Docker Swarm 500 KB limit (%d bytes)", name, len(content))
	}
	payload := map[string]any{
		"Name":   name,
		"Labels": labels,
		"Data":   base64.StdEncoding.EncodeToString([]byte(content)),
	}
	var resp struct {
		ID string `json:"ID"`
	}
	err := c.doJSON(ctx, http.MethodPost, "/configs/create", payload, &resp)
	if err == nil && resp.ID != "" {
		return resp.ID, nil
	}
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "already exists") {
		if existingID, ferr := c.findSwarmObjectByName(ctx, "/configs", name); ferr == nil && existingID != "" {
			return existingID, nil
		}
	}
	return "", fmt.Errorf("create swarm config %s: %w", name, err)
}

// EnsureSwarmSecret creates (or reuses by immutable name) a Docker Swarm Secret object.
func (c *Client) EnsureSwarmSecret(ctx context.Context, name, content string, labels map[string]string) (string, error) {
	if len(content) > MaxSwarmConfigBytes {
		return "", fmt.Errorf("secret %q exceeds Docker Swarm 500 KB limit (%d bytes)", name, len(content))
	}
	payload := map[string]any{
		"Name":   name,
		"Labels": labels,
		"Data":   base64.StdEncoding.EncodeToString([]byte(content)),
	}
	var resp struct {
		ID string `json:"ID"`
	}
	err := c.doJSON(ctx, http.MethodPost, "/secrets/create", payload, &resp)
	if err == nil && resp.ID != "" {
		return resp.ID, nil
	}
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "already exists") {
		if existingID, ferr := c.findSwarmObjectByName(ctx, "/secrets", name); ferr == nil && existingID != "" {
			return existingID, nil
		}
	}
	return "", fmt.Errorf("create swarm secret %s: %w", name, err)
}

// PruneUnusedServiceSwarmConfigs removes orphaned Swarm Configs and Secrets previously created
// for serviceID that are no longer referenced after a rolling update converges.
func (c *Client) PruneUnusedServiceSwarmConfigs(ctx context.Context, serviceID string, activeConfigIDs, activeSecretIDs map[string]bool) {
	if strings.TrimSpace(serviceID) == "" {
		return
	}
	pruneKind := func(resourcePath string, active map[string]bool) {
		var list []swarmNamedObject
		if err := c.doJSON(ctx, http.MethodGet, resourcePath, nil, &list); err != nil {
			return
		}
		for _, item := range list {
			if item.ID == "" || active[item.ID] {
				continue
			}
			if item.Spec.Labels["tinypass.managed"] != "true" || item.Spec.Labels["tinypass.service_id"] != serviceID {
				continue
			}
			// Ignore errors if a draining old task still holds a reference.
			_ = c.doJSON(ctx, http.MethodDelete, resourcePath+"/"+url.PathEscape(item.ID), nil, nil)
		}
	}
	pruneKind("/configs", activeConfigIDs)
	pruneKind("/secrets", activeSecretIDs)
}
