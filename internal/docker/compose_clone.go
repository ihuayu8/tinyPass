package docker

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"strings"

	"github.com/tinypass/tinypass/internal/store"
	"go.yaml.in/yaml/v3"
)

// CloneComposeYAML creates a new inline Compose definition that never reuses
// explicit named volume resources, external networks, container names or host
// published ports. Host binds remain only after explicit confirmation. The
// caller must require missing credentials to be supplied before deployment.
func CloneComposeYAML(raw, oldServiceID, newServiceID string, allowHostBinds bool) (string, error) {
	if strings.TrimSpace(newServiceID) == "" || newServiceID == oldServiceID {
		return "", fmt.Errorf("unique clone service ID required")
	}
	var model map[string]any
	dec := yaml.NewDecoder(strings.NewReader(raw))
	if err := dec.Decode(&model); err != nil {
		return "", fmt.Errorf("invalid Compose YAML: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return "", fmt.Errorf("multiple Compose documents not supported for isolated clone")
	}
	for _, field := range []string{"include"} {
		if _, ok := model[field]; ok {
			return "", fmt.Errorf("Compose %s must be flattened before cloning", field)
		}
	}
	services, ok := model["services"].(map[string]any)
	if !ok || len(services) == 0 {
		return "", fmt.Errorf("Compose services missing")
	}
	delete(model, "name")
	volumes, err := composeCloneDefinitions(model, "volumes")
	if err != nil {
		return "", err
	}
	networks, err := composeCloneDefinitions(model, "networks")
	if err != nil {
		return "", err
	}
	for key, raw := range volumes {
		def, err := cloneResourceDefinition(raw)
		if err != nil {
			return "", fmt.Errorf("volume %q: %w", key, err)
		}
		if driver, ok := def["driver"].(string); ok && driver != "" && driver != "local" {
			return "", fmt.Errorf("volume %q has a custom driver; create an independent destination manually", key)
		}
		if _, ok := def["driver_opts"]; ok {
			return "", fmt.Errorf("volume %q has driver options; external backing storage cannot be safely cloned", key)
		}
		volumes[key] = map[string]any{"name": cloneComposeResourceName(newServiceID, "volume", key)}
	}
	for key, raw := range networks {
		def, err := cloneResourceDefinition(raw)
		if err != nil {
			return "", fmt.Errorf("network %q: %w", key, err)
		}
		if driver, ok := def["driver"].(string); ok && driver != "" && driver != "bridge" && driver != "overlay" {
			return "", fmt.Errorf("network %q uses a custom network driver", key)
		}
		if _, ok := def["driver_opts"]; ok {
			return "", fmt.Errorf("network %q uses driver options; review before clone", key)
		}
		// Do not inherit explicit names, external state or IPAM subnets.
		networks[key] = map[string]any{"name": cloneComposeResourceName(newServiceID, "network", key)}
	}
	// File/external-backed secrets and configs cannot be copied by an inline YAML
	// clone without reading arbitrary host data. Require explicit reconstruction.
	for _, kind := range []string{"secrets", "configs"} {
		if defs, ok := model[kind]; ok && defs != nil {
			if m, ok := defs.(map[string]any); !ok || len(m) > 0 {
				return "", fmt.Errorf("Compose %s must be explicitly configured for the clone", kind)
			}
		}
	}
	for serviceName, raw := range services {
		svc, ok := raw.(map[string]any)
		if !ok {
			return "", fmt.Errorf("invalid Compose service %q", serviceName)
		}
		for _, field := range []string{"extends", "env_file", "volumes_from", "external_links", "devices", "credential_spec", "secrets", "configs"} {
			if _, exists := svc[field]; exists {
				return "", fmt.Errorf("service %q uses %s; explicitly configure the cloned value", serviceName, field)
			}
		}
		if mode, ok := svc["network_mode"]; ok && mode != "none" {
			return "", fmt.Errorf("service %q uses network_mode; remove shared/host networking before clone", serviceName)
		}
		for _, field := range []string{"pid", "ipc", "uts"} {
			if mode, ok := svc[field].(string); ok && (mode == "host" || strings.HasPrefix(mode, "container:")) {
				return "", fmt.Errorf("service %q shares host/container %s", serviceName, field)
			}
		}
		delete(svc, "container_name")
		delete(svc, "ports")
		// A new Compose project creates new named/anonymous volumes. Explicit names
		// are still rewritten so even an external source cannot reappear unchanged.
		if rawMounts, exists := svc["volumes"]; exists {
			mounts, ok := rawMounts.([]any)
			if !ok {
				return "", fmt.Errorf("invalid mounts for service %q", serviceName)
			}
			for i, mount := range mounts {
				kind, source, target, err := cloneMountParts(mount)
				if err != nil {
					return "", fmt.Errorf("service %q mounts: %w", serviceName, err)
				}
				switch kind {
				case "bind":
					if !allowHostBinds {
						return "", fmt.Errorf("service %q has host bind source requiring explicit confirmation", serviceName)
					}
				case "volume":
					if source == "" {
						// anonymous volume syntax remains anonymous, never mapped to old data
						continue
					}
					if _, ok := volumes[source]; !ok {
						volumes[source] = map[string]any{"name": cloneComposeResourceName(newServiceID, "volume", source)}
					}
				case "tmpfs":
					// memory backed, never shared with old workload
				default:
					return "", fmt.Errorf("unsupported mount type %q on service %q at %q (index %d)", kind, serviceName, target, i)
				}
			}
		}
		if v, exists := svc["environment"]; exists {
			if err := sanitizeClonedComposeValues(v, serviceName, "environment"); err != nil {
				return "", err
			}
		}
		if build, ok := svc["build"].(map[string]any); ok {
			for _, key := range []string{"ssh", "secrets", "additional_contexts"} {
				if _, ok := build[key]; ok {
					return "", fmt.Errorf("service %q build.%s requires explicit clone configuration", serviceName, key)
				}
			}
			if args, exists := build["args"]; exists {
				if err := sanitizeClonedComposeValues(args, serviceName, "build arguments"); err != nil {
					return "", err
				}
			}
		}
		if labels, ok := svc["labels"].(map[string]any); ok {
			for key := range labels {
				if strings.HasPrefix(strings.ToLower(key), "tinypass.") {
					delete(labels, key)
				}
			}
		} else if labels, ok := svc["labels"].([]any); ok {
			cleaned := make([]any, 0, len(labels))
			for _, label := range labels {
				if value, ok := label.(string); ok && !strings.HasPrefix(strings.ToLower(value), "tinypass.") {
					cleaned = append(cleaned, value)
				}
			}
			svc["labels"] = cleaned
		}
	}
	if len(volumes) > 0 {
		model["volumes"] = volumes
	}
	if len(networks) > 0 {
		model["networks"] = networks
	}
	out, err := yaml.Marshal(model)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func sanitizeClonedComposeValues(v any, serviceName, field string) error {
	switch env := v.(type) {
	case map[string]any:
		for key, val := range env {
			if cloneCredentialKey(key) || val == nil {
				env[key] = store.RequiredCloneValue
			}
		}
	case []any:
		for i, item := range env {
			line, ok := item.(string)
			if !ok {
				return fmt.Errorf("invalid %s entry in %q", field, serviceName)
			}
			key, _, has := strings.Cut(line, "=")
			if cloneCredentialKey(key) || !has {
				env[i] = key + "=" + store.RequiredCloneValue
			}
		}
	default:
		return fmt.Errorf("invalid %s definition in %q", field, serviceName)
	}
	return nil
}

func composeCloneDefinitions(model map[string]any, key string) (map[string]any, error) {
	raw := model[key]
	if raw == nil {
		return map[string]any{}, nil
	}
	out, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("invalid Compose %s definitions", key)
	}
	return out, nil
}
func cloneResourceDefinition(raw any) (map[string]any, error) {
	if raw == nil {
		return map[string]any{}, nil
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("invalid resource definition")
	}
	return m, nil
}
func cloneComposeResourceName(id, kind, key string) string {
	h := sha256.Sum256([]byte(id + "|" + kind + "|" + key))
	return "tp-clone-" + kind + "-" + hex.EncodeToString(h[:12])
}
func cloneCredentialKey(key string) bool {
	k := strings.ToUpper(key)
	for _, part := range []string{"PASSWORD", "PASSWD", "PASS", "TOKEN", "SECRET", "CREDENTIAL", "API_KEY", "APIKEY", "PRIVATE_KEY", "ACCESS_KEY", "DSN", "CONNECTION_STRING", "DATABASE_URL", "DB_URL", "DB_HOST", "DATABASE_HOST", "REDIS_URL", "POSTGRES_URL", "MYSQL_URL", "MONGO_URI", "MONGODB_URI"} {
		if strings.Contains(k, part) {
			return true
		}
	}
	return false
}
func cloneMountParts(raw any) (kind, source, target string, err error) {
	switch m := raw.(type) {
	case string:
		// Compose short syntax cannot safely be classified if interpolated or
		// includes Windows drive/colon paths. Use explicit long syntax instead.
		if strings.Contains(m, "$") || strings.Contains(m, "\\") {
			return "", "", "", fmt.Errorf("use explicit long mount syntax for interpolated/Windows sources")
		}
		parts := strings.Split(m, ":")
		if len(parts) == 1 {
			return "volume", "", parts[0], nil
		}
		if len(parts) < 2 || len(parts) > 3 {
			return "", "", "", fmt.Errorf("ambiguous mount source")
		}
		source, target = parts[0], parts[1]
		kind = "volume"
		if strings.HasPrefix(source, "/") || strings.HasPrefix(source, ".") || strings.HasPrefix(source, "~") {
			kind = "bind"
		}
		return kind, source, target, nil
	case map[string]any:
		kind, _ = m["type"].(string)
		source, _ = m["source"].(string)
		target, _ = m["target"].(string)
		if kind == "" {
			kind = "volume"
		}
		if strings.Contains(source, "$") {
			return "", "", "", fmt.Errorf("interpolated mount source requires explicit value")
		}
		return kind, source, target, nil
	default:
		return "", "", "", fmt.Errorf("invalid mount")
	}
}
