package docker

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// SwarmTask describes a single replica task scheduled by Docker Swarm.
type SwarmTask struct {
	ID           string `json:"id"`
	Slot         int    `json:"slot"`
	NodeID       string `json:"node_id"`
	ContainerID  string `json:"container_id"`
	Image        string `json:"image"`
	DeploymentID string `json:"deployment_id,omitempty"`
	DesiredState string `json:"desired_state"`
	State        string `json:"state"`
	Message      string `json:"message"`
	Err          string `json:"err,omitempty"`
	UpdatedAt    string `json:"updated_at"`
}

// SwarmServiceMount defines a Swarm mount (volume or bind).
type SwarmServiceMount struct {
	Type     string `json:"Type"` // volume | bind
	Source   string `json:"Source"`
	Target   string `json:"Target"`
	ReadOnly bool   `json:"ReadOnly,omitempty"`
}

// SwarmPortConfig defines a Swarm EndpointSpec published port.
type SwarmPortConfig struct {
	Protocol      string `json:"Protocol"`      // tcp | udp
	TargetPort    int    `json:"TargetPort"`
	PublishedPort int    `json:"PublishedPort,omitempty"`
	PublishMode   string `json:"PublishMode"`   // ingress | host
}

// SwarmNetworkAttachment defines an overlay network and DNS aliases attached to a Swarm service.
type SwarmNetworkAttachment struct {
	Target  string
	Aliases []string
}

// SwarmDeploySpec describes the desired Docker Swarm Service state.
type SwarmDeploySpec struct {
	Name                string
	Image               string
	Env                 []string
	Command             []string
	Workdir             string
	Labels              map[string]string
	Mounts              []SwarmServiceMount
	Ports               []SwarmPortConfig
	Network             string
	NetworkAliases      []string
	ExtraNetworks       []SwarmNetworkAttachment
	Replicas            int
	UpdateOrder         string // start-first | stop-first
	CPULimit            float64
	CPUReservation      float64
	MemLimitBytes       int64
	MemReservationBytes int64
	RestartCondition    string // any | on-failure | none
	ForceUpdate         uint64
}

// EnsureSwarm checks if Docker Swarm is active on the daemon and initializes a single-node Swarm if not.
func (c *Client) EnsureSwarm(ctx context.Context) error {
	var info struct {
		Swarm struct {
			LocalNodeState string `json:"LocalNodeState"`
		} `json:"Swarm"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/info", nil, &info); err != nil {
		return err
	}
	if strings.EqualFold(info.Swarm.LocalNodeState, "active") {
		return nil
	}
	payload := map[string]any{
		"ListenAddr":    "0.0.0.0:2377",
		"AdvertiseAddr": "127.0.0.1",
	}
	if err := c.doJSON(ctx, http.MethodPost, "/swarm/init", payload, nil); err != nil {
		// Ignore if already part of a swarm due to race
		if !strings.Contains(strings.ToLower(err.Error()), "already part of a swarm") {
			return fmt.Errorf("docker swarm init: %w", err)
		}
	}
	return nil
}

// EnsureOverlayNetwork guarantees an attachable Swarm overlay network exists and returns its name.
func (c *Client) EnsureOverlayNetwork(ctx context.Context, preferredName string) (string, error) {
	if preferredName == "" {
		preferredName = "tinypass-net"
	}
	var existing struct {
		ID         string         `json:"Id"`
		Driver     string         `json:"Driver"`
		Containers map[string]any `json:"Containers"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/networks/"+url.PathEscape(preferredName), nil, &existing); err == nil {
		if existing.Driver == "overlay" {
			return preferredName, nil
		}
		// Migrate legacy bridge network if empty; otherwise create a dedicated overlay network
		if len(existing.Containers) == 0 {
			_ = c.doJSON(ctx, http.MethodDelete, "/networks/"+url.PathEscape(preferredName), nil, nil)
		} else {
			preferredName = preferredName + "-overlay"
			if err2 := c.doJSON(ctx, http.MethodGet, "/networks/"+url.PathEscape(preferredName), nil, &existing); err2 == nil && existing.Driver == "overlay" {
				return preferredName, nil
			}
		}
	}

	payload := map[string]any{
		"Name":           preferredName,
		"CheckDuplicate": true,
		"Driver":         "overlay",
		"Attachable":     true,
		"Labels": map[string]string{
			"tinypass.managed": "true",
		},
	}
	if err := c.doJSON(ctx, http.MethodPost, "/networks/create", payload, nil); err != nil {
		if !strings.Contains(strings.ToLower(err.Error()), "already exists") {
			return "", fmt.Errorf("create overlay network %s: %w", preferredName, err)
		}
	}
	return preferredName, nil
}

type SwarmServiceInspect struct {
	ID      string `json:"ID"`
	Version struct {
		Index uint64 `json:"Index"`
	} `json:"Version"`
	Spec map[string]any `json:"Spec"`
}

func (c *Client) InspectSwarmService(ctx context.Context, idOrName string) (*SwarmServiceInspect, error) {
	var out SwarmServiceInspect
	if err := c.doJSON(ctx, http.MethodGet, "/services/"+url.PathEscape(idOrName), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func buildSwarmServicePayload(spec SwarmDeploySpec) map[string]any {
	containerSpec := map[string]any{
		"Image":  spec.Image,
		"Env":    spec.Env,
		"Labels": spec.Labels,
	}
	if len(spec.Command) > 0 {
		containerSpec["Command"] = spec.Command
	}
	if spec.Workdir != "" {
		containerSpec["Dir"] = spec.Workdir
	}
	if len(spec.Mounts) > 0 {
		containerSpec["Mounts"] = spec.Mounts
	}

	resources := map[string]any{}
	limits := map[string]any{}
	if spec.CPULimit > 0 {
		limits["NanoCPUs"] = int64(spec.CPULimit * 1e9)
	}
	if spec.MemLimitBytes > 0 {
		limits["MemoryBytes"] = spec.MemLimitBytes
	}
	if len(limits) > 0 {
		resources["Limits"] = limits
	}
	reservations := map[string]any{}
	if spec.CPUReservation > 0 {
		reservations["NanoCPUs"] = int64(spec.CPUReservation * 1e9)
	}
	if spec.MemReservationBytes > 0 {
		reservations["MemoryBytes"] = spec.MemReservationBytes
	}
	if len(reservations) > 0 {
		resources["Reservations"] = reservations
	}

	restartCond := spec.RestartCondition
	switch restartCond {
	case "any", "on-failure", "none":
	case "unless-stopped", "always", "":
		restartCond = "any"
	default:
		restartCond = "on-failure"
	}

	taskTemplate := map[string]any{
		"ContainerSpec": containerSpec,
		"RestartPolicy": map[string]any{
			"Condition": restartCond,
		},
		"ForceUpdate": spec.ForceUpdate,
	}
	if len(resources) > 0 {
		taskTemplate["Resources"] = resources
	}
	var networks []map[string]any
	seenNets := map[string]bool{}
	if spec.Network != "" {
		seenNets[spec.Network] = true
		networks = append(networks, map[string]any{
			"Target":  spec.Network,
			"Aliases": spec.NetworkAliases,
		})
	}
	for _, extra := range spec.ExtraNetworks {
		tgt := strings.TrimSpace(extra.Target)
		if tgt == "" || seenNets[tgt] {
			continue
		}
		seenNets[tgt] = true
		entry := map[string]any{"Target": tgt}
		if len(extra.Aliases) > 0 {
			entry["Aliases"] = extra.Aliases
		}
		networks = append(networks, entry)
	}
	if len(networks) > 0 {
		taskTemplate["Networks"] = networks
	}

	order := spec.UpdateOrder
	if order != "stop-first" && order != "start-first" {
		order = "start-first"
	}

	replicas := spec.Replicas
	if replicas < 0 {
		replicas = 1
	}

	payload := map[string]any{
		"Name":         spec.Name,
		"Labels":       spec.Labels,
		"TaskTemplate": taskTemplate,
		"Mode": map[string]any{
			"Replicated": map[string]any{
				"Replicas": uint64(replicas),
			},
		},
		"UpdateConfig": map[string]any{
			"Parallelism":   1,
			"Delay":         int64(2 * time.Second),
			"FailureAction": "rollback",
			"Order":         order,
		},
		"RollbackConfig": map[string]any{
			"Parallelism": 1,
			"Order":       "stop-first",
		},
	}

	if len(spec.Ports) > 0 {
		payload["EndpointSpec"] = map[string]any{
			"Mode":  "vip",
			"Ports": spec.Ports,
		}
	} else {
		payload["EndpointSpec"] = map[string]any{
			"Mode": "vip",
		}
	}
	return payload
}

func (c *Client) doSwarmJSON(ctx context.Context, method, path string, body any, auth *RegistryAuth, out any) error {
	var bodyReader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		bodyReader = strings.NewReader(string(raw))
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://docker/"+apiVersion+path, bodyReader)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if auth != nil && (auth.Username != "" || auth.Password != "") {
		rawAuth, _ := json.Marshal(auth)
		req.Header.Set("X-Registry-Auth", base64.URLEncoding.EncodeToString(rawAuth))
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("docker swarm %s %s (%d): %s", method, path, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	if out != nil && resp.StatusCode != http.StatusNoContent {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

// CreateOrUpdateSwarmService idempotently deploys or performs a native Swarm rolling update.
func (c *Client) CreateOrUpdateSwarmService(ctx context.Context, spec SwarmDeploySpec, auth *RegistryAuth) (string, bool, error) {
	existing, err := c.InspectSwarmService(ctx, spec.Name)
	if err == nil && existing != nil {
		// Increment ForceUpdate to trigger a rolling update even on same tag (e.g. :latest)
		var prevForce uint64
		if tt, ok := existing.Spec["TaskTemplate"].(map[string]any); ok {
			if f, ok := tt["ForceUpdate"].(float64); ok {
				prevForce = uint64(f)
			}
		}
		spec.ForceUpdate = prevForce + 1
		payload := buildSwarmServicePayload(spec)
		path := fmt.Sprintf("/services/%s/update?version=%d", url.PathEscape(existing.ID), existing.Version.Index)
		if err := c.doSwarmJSON(ctx, http.MethodPost, path, payload, auth, nil); err != nil {
			return existing.ID, true, err
		}
		return existing.ID, true, nil
	}

	payload := buildSwarmServicePayload(spec)
	var created struct {
		ID string `json:"ID"`
	}
	if err := c.doSwarmJSON(ctx, http.MethodPost, "/services/create", payload, auth, &created); err != nil {
		return "", false, err
	}
	return created.ID, false, nil
}

// ScaleSwarmService changes the replica count of an existing Swarm service.
func (c *Client) ScaleSwarmService(ctx context.Context, idOrName string, replicas int) error {
	existing, err := c.InspectSwarmService(ctx, idOrName)
	if err != nil {
		return err
	}
	if replicas < 0 {
		replicas = 0
	}
	existing.Spec["Mode"] = map[string]any{
		"Replicated": map[string]any{
			"Replicas": uint64(replicas),
		},
	}
	path := fmt.Sprintf("/services/%s/update?version=%d", url.PathEscape(existing.ID), existing.Version.Index)
	return c.doSwarmJSON(ctx, http.MethodPost, path, existing.Spec, nil, nil)
}

// ForceRestartSwarmService increments ForceUpdate on a Swarm service to perform a rolling restart.
func (c *Client) ForceRestartSwarmService(ctx context.Context, idOrName string) error {
	existing, err := c.InspectSwarmService(ctx, idOrName)
	if err != nil {
		return err
	}
	tt, ok := existing.Spec["TaskTemplate"].(map[string]any)
	if !ok {
		tt = map[string]any{}
	}
	var prev uint64
	if f, ok := tt["ForceUpdate"].(float64); ok {
		prev = uint64(f)
	}
	tt["ForceUpdate"] = prev + 1
	existing.Spec["TaskTemplate"] = tt
	path := fmt.Sprintf("/services/%s/update?version=%d", url.PathEscape(existing.ID), existing.Version.Index)
	return c.doSwarmJSON(ctx, http.MethodPost, path, existing.Spec, nil, nil)
}

func (c *Client) RemoveSwarmService(ctx context.Context, idOrName string) error {
	return c.doJSON(ctx, http.MethodDelete, "/services/"+url.PathEscape(idOrName), nil, nil)
}

// ListSwarmServiceTasks lists all replica tasks for a Swarm service.
func (c *Client) ListSwarmServiceTasks(ctx context.Context, serviceNameOrID string) ([]SwarmTask, error) {
	filters, _ := json.Marshal(map[string][]string{"service": {serviceNameOrID}})
	path := "/tasks?filters=" + url.QueryEscape(string(filters))
	var raw []struct {
		ID           string `json:"ID"`
		Slot         int    `json:"Slot"`
		NodeID       string `json:"NodeID"`
		DesiredState string `json:"DesiredState"`
		UpdatedAt    string `json:"UpdatedAt"`
		Spec         struct {
			ContainerSpec struct {
				Image  string            `json:"Image"`
				Labels map[string]string `json:"Labels"`
			} `json:"ContainerSpec"`
		} `json:"Spec"`
		Status struct {
			State           string `json:"State"`
			Message         string `json:"Message"`
			Err             string `json:"Err"`
			ContainerStatus struct {
				ContainerID string `json:"ContainerID"`
			} `json:"ContainerStatus"`
		} `json:"Status"`
	}
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &raw); err != nil {
		return nil, err
	}
	out := make([]SwarmTask, 0, len(raw))
	for _, t := range raw {
		out = append(out, SwarmTask{
			ID:           t.ID,
			Slot:         t.Slot,
			NodeID:       t.NodeID,
			ContainerID:  t.Status.ContainerStatus.ContainerID,
			Image:        t.Spec.ContainerSpec.Image,
			DeploymentID: t.Spec.ContainerSpec.Labels["tinypass.deployment_id"],
			DesiredState: t.DesiredState,
			State:        t.Status.State,
			Message:      t.Status.Message,
			Err:          t.Status.Err,
			UpdatedAt:    t.UpdatedAt,
		})
	}
	return out, nil
}

// StreamSwarmServiceLogs streams aggregated stdout/stderr logs across all tasks of a Swarm service.
func (c *Client) StreamSwarmServiceLogs(ctx context.Context, idOrName string, tail int, follow bool, onLine func(string)) error {
	if tail <= 0 {
		tail = 200
	}
	path := fmt.Sprintf("http://docker/%s/services/%s/logs?stdout=true&stderr=true&timestamps=true&tail=%s&follow=%t",
		apiVersion, url.PathEscape(idOrName), strconv.Itoa(tail), follow)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	resp, err := c.streamClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("swarm service logs (%d): %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}

	br := bufio.NewReaderSize(resp.Body, 32*1024)
	header := make([]byte, 8)
	for {
		if _, err := io.ReadFull(br, header); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return nil
			}
			return err
		}
		size := binary.BigEndian.Uint32(header[4:8])
		if size == 0 {
			continue
		}
		payload := make([]byte, size)
		if _, err := io.ReadFull(br, payload); err != nil {
			return err
		}
		for _, line := range strings.Split(strings.TrimRight(string(payload), "\r\n"), "\n") {
			onLine(line)
		}
	}
}

// ResolveRoutableContainerIP chooses a routable container IP depending on whether tinyPass runs inside Docker or on the host.
func (c *Client) ResolveRoutableContainerIP(ctx context.Context, containerID, overlayNet string) (string, error) {
	info, err := c.InspectContainer(ctx, containerID)
	if err != nil {
		return "", err
	}
	_, inDocker := os.Stat("/.dockerenv")
	runningInContainer := inDocker == nil

	if runningInContainer {
		if n, ok := info.NetworkSettings.Networks[overlayNet]; ok && n.IPAddress != "" {
			return n.IPAddress, nil
		}
	} else {
		// On Linux host, docker_gwbridge IP is directly reachable by the host process, whereas VXLAN overlay lives in a netns
		if n, ok := info.NetworkSettings.Networks["docker_gwbridge"]; ok && n.IPAddress != "" {
			return n.IPAddress, nil
		}
	}

	for _, n := range info.NetworkSettings.Networks {
		if n.IPAddress != "" {
			return n.IPAddress, nil
		}
	}
	if info.NetworkSettings.IPAddress != "" {
		return info.NetworkSettings.IPAddress, nil
	}
	return "", errors.New("container has no routable IP")
}
