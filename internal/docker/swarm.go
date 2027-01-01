package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tinypass/tinypass/internal/netutil"
	"github.com/tinypass/tinypass/internal/store"
)

// SwarmTask describes a single replica task scheduled by Docker Swarm.
type SwarmTask struct {
	ID           string            `json:"id"`
	Slot         int               `json:"slot"`
	NodeID       string            `json:"node_id"`
	NodeName     string            `json:"node_name,omitempty"`
	StartedAt    string            `json:"started_at,omitempty"`
	ContainerID  string            `json:"container_id"`
	Image        string            `json:"image"`
	DeploymentID string            `json:"deployment_id,omitempty"`
	SubService   string            `json:"sub_service,omitempty"`
	Health       string            `json:"health,omitempty"`
	DesiredState string            `json:"desired_state"`
	State        string            `json:"state"`
	Message      string            `json:"message"`
	Err          string            `json:"err,omitempty"`
	UpdatedAt    string            `json:"updated_at"`
	NetworkIPs   map[string]string `json:"network_ips,omitempty"`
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
	Protocol      string `json:"Protocol"` // tcp | udp
	TargetPort    int    `json:"TargetPort"`
	PublishedPort int    `json:"PublishedPort,omitempty"`
	PublishMode   string `json:"PublishMode"` // ingress | host
}

// SwarmNetworkAttachment defines an overlay network and DNS aliases attached to a Swarm service.
type SwarmNetworkAttachment struct {
	Target  string
	Aliases []string
}

// SwarmDeploySpec describes the desired Docker Swarm Service state.
type SwarmDeploySpec struct {
	Name                    string
	Image                   string
	Env                     []string
	Command                 []string
	Workdir                 string
	Labels                  map[string]string
	Mounts                  []SwarmServiceMount
	Mode                    string // replicated (default) | global
	PlacementNode           string
	PlacementConstraints    []string
	PlacementPreferences    []string
	MaxReplicasPerNode      uint64
	Configs                 []SwarmConfigMount
	Secrets                 []SwarmSecretMount
	Ports                   []SwarmPortConfig
	Network                 string
	NetworkAliases          []string
	ExtraNetworks           []SwarmNetworkAttachment
	Replicas                int
	UpdateOrder             string // start-first | stop-first
	UpdateParallelism       *uint64
	UpdateDelay             time.Duration
	UpdateDelaySet          bool
	UpdateFailureAction     string // rollback | pause | continue
	UpdateMonitor           time.Duration
	UpdateMaxFailureRatio   float32
	RollbackParallelism     *uint64
	RollbackDelay           time.Duration
	RollbackDelaySet        bool
	RollbackFailureAction   string // pause | continue
	RollbackMonitor         time.Duration
	RollbackMaxFailureRatio float32
	RollbackOrder           string // stop-first | start-first
	CPULimit                float64
	CPUReservation          float64
	MemLimitBytes           int64
	MemReservationBytes     int64
	RestartCondition        string // any | on-failure | none
	RestartDelay            time.Duration
	RestartMaxAttempts      uint64
	RestartWindow           time.Duration
	StopGracePeriod         time.Duration
	EndpointMode            string // vip | dnsrr
	Hostname                string
	ForceUpdate             uint64
}

// MatchSwarmNodeConstraints reports whether a Swarm cluster member satisfies all given
// Docker Swarm placement constraints. Unknown engine.labels.* constraints cannot be
// falsified from node metadata alone and are left to the Docker Swarm scheduler.
func MatchSwarmNodeConstraints(node SwarmNodeInfo, constraints []string) bool {
	for _, raw := range constraints {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		field, op, val, err := store.ParseSwarmConstraint(trimmed)
		if err != nil {
			return false
		}
		var matched bool
		switch {
		case field == "node.id":
			matched = node.ID == val
		case field == "node.hostname":
			matched = node.Hostname == val
		case field == "node.role":
			matched = strings.EqualFold(node.Role, val)
		case field == "node.platform.os":
			matched = strings.EqualFold(node.OS, val)
		case field == "node.platform.arch":
			matched = strings.EqualFold(node.Arch, val)
		case strings.HasPrefix(field, "node.labels."):
			key := strings.TrimPrefix(field, "node.labels.")
			actual, ok := node.Labels[key]
			matched = ok && actual == val
		case strings.HasPrefix(field, "engine.labels."):
			// Engine labels are evaluated directly by the Swarm manager.
			continue
		default:
			return false
		}
		if op == "==" && !matched {
			return false
		}
		if op == "!=" && matched {
			return false
		}
	}
	return true
}

// CountEligibleSwarmNodes counts ready & active Swarm nodes matching placement constraints.
func (c *Client) CountEligibleSwarmNodes(ctx context.Context, constraints []string) (int, error) {
	nodes, err := c.ListSwarmNodes(ctx, "")
	if err != nil {
		return 0, err
	}
	count := 0
	for _, n := range nodes {
		if n.State == "ready" && n.Availability == "active" && MatchSwarmNodeConstraints(n, constraints) {
			count++
		}
	}
	return count, nil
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
	adv := netutil.DetectLocalIP()
	if adv == "" || netutil.IsLoopbackOrUnspecified(adv) {
		return errors.New("docker swarm init: no usable advertise IP found, configure the manager address explicitly")
	}
	payload := map[string]any{
		"ListenAddr":    "0.0.0.0:2377",
		"AdvertiseAddr": adv,
	}
	if err := c.doJSON(ctx, http.MethodPost, "/swarm/init", payload, nil); err != nil {
		// Ignore if already part of a swarm due to race
		if !strings.Contains(strings.ToLower(err.Error()), "already part of a swarm") {
			return fmt.Errorf("docker swarm init: %w", err)
		}
	}
	return nil
}

// DockerNetworkSummary represents a network entry returned by GET /networks.
type DockerNetworkSummary struct {
	ID         string         `json:"Id"`
	Name       string         `json:"Name"`
	Driver     string         `json:"Driver"`
	Scope      string         `json:"Scope"`
	Attachable bool           `json:"Attachable"`
	Containers map[string]any `json:"Containers"`
}

// ListNetworks lists all Docker networks known to the daemon.
func (c *Client) ListNetworks(ctx context.Context) ([]DockerNetworkSummary, error) {
	var list []DockerNetworkSummary
	if err := c.doJSON(ctx, http.MethodGet, "/networks", nil, &list); err != nil {
		return nil, err
	}
	return list, nil
}

func isSwarmAttachableOverlay(n DockerNetworkSummary) bool {
	if !strings.EqualFold(strings.TrimSpace(n.Driver), "overlay") || !n.Attachable {
		return false
	}
	scope := strings.ToLower(strings.TrimSpace(n.Scope))
	return scope == "" || scope == "swarm"
}

// ListManagedOverlayNetworks returns all existing Swarm-scoped attachable overlay networks
// matching baseName or baseName+"-overlay", ordered deterministically with baseName first.
func (c *Client) ListManagedOverlayNetworks(ctx context.Context, baseName string) []DockerNetworkSummary {
	baseName = strings.TrimSpace(baseName)
	if baseName == "" {
		baseName = "tinypass-net"
	}
	fallbackName := baseName + "-overlay"
	all, err := c.ListNetworks(ctx)
	if err != nil {
		return nil
	}
	var primary, secondary []DockerNetworkSummary
	for _, n := range all {
		if !isSwarmAttachableOverlay(n) {
			continue
		}
		if n.Name == baseName {
			primary = append(primary, n)
		} else if n.Name == fallbackName {
			secondary = append(secondary, n)
		}
	}
	return append(primary, secondary...)
}

// ResolveSwarmNetworkTarget returns the unambiguous Target identifier for TaskTemplate.Networks.
// When a local bridge/non-overlay network shares the exact same name as the Swarm overlay network,
// returning the Swarm overlay's Network ID guarantees Docker Swarm attaches to the overlay network.
func (c *Client) ResolveSwarmNetworkTarget(ctx context.Context, name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	all, err := c.ListNetworks(ctx)
	if err != nil {
		return name
	}
	var overlayID string
	nameMatches := 0
	for _, n := range all {
		if n.Name != name {
			continue
		}
		nameMatches++
		if isSwarmAttachableOverlay(n) && overlayID == "" {
			overlayID = strings.TrimSpace(n.ID)
		}
	}
	if overlayID != "" && nameMatches > 1 {
		return overlayID
	}
	return name
}

func (c *Client) inspectNetworkContainerCount(ctx context.Context, idOrName string) int {
	var detail struct {
		Containers map[string]any `json:"Containers"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/networks/"+url.PathEscape(idOrName), nil, &detail); err != nil {
		return -1
	}
	return len(detail.Containers)
}

// EnsureOverlayNetwork guarantees a canonical attachable Swarm overlay network exists, connects
// the local tinyPass container to it (when running in Docker), and returns its name.
// It avoids split-brain between "<name>" and "<name>-overlay" by reusing an existing Swarm overlay
// and cleaning up empty conflicting local bridge networks.
func (c *Client) EnsureOverlayNetwork(ctx context.Context, preferredName string) (string, error) {
	preferredName = strings.TrimSpace(preferredName)
	if preferredName == "" {
		preferredName = "tinypass-net"
	}
	fallbackName := preferredName + "-overlay"

	if all, listErr := c.ListNetworks(ctx); listErr == nil {
		var preferredOverlay *DockerNetworkSummary
		var fallbackOverlay *DockerNetworkSummary
		var conflicts []DockerNetworkSummary

		for i := range all {
			n := all[i]
			switch n.Name {
			case preferredName:
				if isSwarmAttachableOverlay(n) {
					if preferredOverlay == nil {
						cp := n
						preferredOverlay = &cp
					}
				} else {
					conflicts = append(conflicts, n)
				}
			case fallbackName:
				if isSwarmAttachableOverlay(n) && fallbackOverlay == nil {
					cp := n
					fallbackOverlay = &cp
				}
			}
		}

		// 1. Canonical Swarm overlay already exists under preferredName.
		if preferredOverlay != nil {
			for _, bad := range conflicts {
				if bad.ID != "" && c.inspectNetworkContainerCount(ctx, bad.ID) == 0 {
					_ = c.doJSON(ctx, http.MethodDelete, "/networks/"+url.PathEscape(bad.ID), nil, nil)
				}
			}
			target := preferredOverlay.Name
			if len(conflicts) > 0 && preferredOverlay.ID != "" {
				target = preferredOverlay.ID
			}
			_ = c.EnsureSelfConnectedToNetwork(ctx, target)
			return preferredOverlay.Name, nil
		}

		// 2. Fallback Swarm overlay already exists: keep reusing it so all services stay on ONE overlay
		//    instead of creating a second isolated overlay network under preferredName.
		if fallbackOverlay != nil {
			_ = c.EnsureSelfConnectedToNetwork(ctx, fallbackOverlay.Name)
			return fallbackOverlay.Name, nil
		}

		// 3. Neither overlay exists yet: remove empty conflicting bridge/non-attachable networks if possible,
		//    otherwise fall back to preferredName+"-overlay".
		useFallback := false
		for _, bad := range conflicts {
			ref := bad.ID
			if ref == "" {
				ref = bad.Name
			}
			cnt := c.inspectNetworkContainerCount(ctx, ref)
			if cnt == 0 {
				if derr := c.doJSON(ctx, http.MethodDelete, "/networks/"+url.PathEscape(ref), nil, nil); derr != nil {
					useFallback = true
				}
			} else {
				useFallback = true
			}
		}
		if useFallback {
			preferredName = fallbackName
		}
	} else {
		// Fallback for minimal mock/legacy daemons that do not expose GET /networks
		var existing DockerNetworkSummary
		if err := c.doJSON(ctx, http.MethodGet, "/networks/"+url.PathEscape(preferredName), nil, &existing); err == nil {
			if isSwarmAttachableOverlay(existing) {
				_ = c.EnsureSelfConnectedToNetwork(ctx, preferredName)
				return preferredName, nil
			}
			if len(existing.Containers) == 0 {
				_ = c.doJSON(ctx, http.MethodDelete, "/networks/"+url.PathEscape(preferredName), nil, nil)
			} else {
				preferredName = fallbackName
				if err2 := c.doJSON(ctx, http.MethodGet, "/networks/"+url.PathEscape(preferredName), nil, &existing); err2 == nil && isSwarmAttachableOverlay(existing) {
					_ = c.EnsureSelfConnectedToNetwork(ctx, preferredName)
					return preferredName, nil
				}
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
	// When a WireGuard mesh interface (tpwg0) is active on this host with reduced MTU (e.g. 1360),
	// set the Swarm overlay MTU to wgMTU - 50 (e.g. 1310, floored at 1280) so VXLAN-encapsulated
	// container frames never exceed the WireGuard tunnel MTU and fragment on every packet.
	if overlayMTU := detectOverlayMTUForWireGuard(DefaultWireGuardInterface); overlayMTU > 0 {
		payload["Options"] = map[string]string{
			"com.docker.network.driver.mtu": strconv.Itoa(overlayMTU),
		}
	}
	if err := c.doJSON(ctx, http.MethodPost, "/networks/create", payload, nil); err != nil {
		if !strings.Contains(strings.ToLower(err.Error()), "already exists") {
			return "", fmt.Errorf("create overlay network %s: %w", preferredName, err)
		}
	}
	_ = c.EnsureSelfConnectedToNetwork(ctx, c.ResolveSwarmNetworkTarget(ctx, preferredName))
	return preferredName, nil
}

func detectOverlayMTUForWireGuard(ifaceName string) int {
	iface, err := net.InterfaceByName(ifaceName)
	if err != nil || iface == nil || iface.MTU <= 0 || iface.MTU >= 1500 {
		return 0
	}
	overlayMTU := iface.MTU - 50 // VXLAN encapsulation overhead (50 bytes)
	if overlayMTU < MinWireGuardMTU {
		overlayMTU = MinWireGuardMTU
	}
	return overlayMTU
}

type SwarmServiceInspect struct {
	ID       string `json:"ID"`
	Endpoint struct {
		Ports []SwarmPortConfig `json:"Ports"`
	} `json:"Endpoint"`
	Version struct {
		Index uint64 `json:"Index"`
	} `json:"Version"`
	Spec         map[string]any `json:"Spec"`
	UpdateStatus struct {
		State   string
		Message string
	} `json:"UpdateStatus"`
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
	if hn := strings.TrimSpace(spec.Hostname); hn != "" {
		containerSpec["Hostname"] = hn
	}
	if spec.StopGracePeriod > 0 {
		containerSpec["StopGracePeriod"] = int64(spec.StopGracePeriod)
	}
	if len(spec.Mounts) > 0 {
		containerSpec["Mounts"] = spec.Mounts
	}
	if len(spec.Configs) > 0 {
		containerSpec["Configs"] = spec.Configs
	}
	if len(spec.Secrets) > 0 {
		containerSpec["Secrets"] = spec.Secrets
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

	restartPolicy := map[string]any{
		"Condition": restartCond,
	}
	if spec.RestartDelay > 0 {
		restartPolicy["Delay"] = int64(spec.RestartDelay)
	}
	if spec.RestartMaxAttempts > 0 {
		restartPolicy["MaxAttempts"] = spec.RestartMaxAttempts
	}
	if spec.RestartWindow > 0 {
		restartPolicy["Window"] = int64(spec.RestartWindow)
	}

	isGlobal := strings.EqualFold(strings.TrimSpace(spec.Mode), "global")

	taskTemplate := map[string]any{
		"ContainerSpec": containerSpec,
		"RestartPolicy": restartPolicy,
		"ForceUpdate":   spec.ForceUpdate,
	}

	placement := map[string]any{}
	var constraints []string
	seenConstraint := map[string]bool{}
	addConstraint := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		normKey := strings.ReplaceAll(raw, " ", "")
		if seenConstraint[normKey] {
			return
		}
		seenConstraint[normKey] = true
		constraints = append(constraints, raw)
	}
	if spec.PlacementNode != "" {
		addConstraint("node.id==" + strings.TrimSpace(spec.PlacementNode))
	}
	for _, c := range spec.PlacementConstraints {
		addConstraint(c)
	}
	if len(constraints) > 0 {
		placement["Constraints"] = constraints
	}
	if len(spec.PlacementPreferences) > 0 {
		prefs := make([]map[string]any, 0, len(spec.PlacementPreferences))
		seenSpread := map[string]bool{}
		for _, spread := range spec.PlacementPreferences {
			spread = strings.TrimSpace(spread)
			if spread == "" || seenSpread[spread] {
				continue
			}
			seenSpread[spread] = true
			prefs = append(prefs, map[string]any{
				"Spread": map[string]any{
					"SpreadDescriptor": spread,
				},
			})
		}
		if len(prefs) > 0 {
			placement["Preferences"] = prefs
		}
	}
	if spec.MaxReplicasPerNode > 0 && !isGlobal {
		placement["MaxReplicas"] = spec.MaxReplicasPerNode
	}
	if len(placement) > 0 {
		taskTemplate["Placement"] = placement
	}

	if len(resources) > 0 {
		taskTemplate["Resources"] = resources
	}
	dedupAliases := func(in []string) []string {
		out := make([]string, 0, len(in))
		seen := make(map[string]bool, len(in))
		for _, a := range in {
			a = strings.TrimSpace(a)
			if a == "" || seen[a] {
				continue
			}
			seen[a] = true
			out = append(out, a)
		}
		return out
	}

	var networks []map[string]any
	seenNets := map[string]bool{}
	if spec.Network != "" {
		seenNets[spec.Network] = true
		entry := map[string]any{
			"Target": spec.Network,
		}
		if aliases := dedupAliases(spec.NetworkAliases); len(aliases) > 0 {
			entry["Aliases"] = aliases
		}
		networks = append(networks, entry)
	}
	for _, extra := range spec.ExtraNetworks {
		tgt := strings.TrimSpace(extra.Target)
		if tgt == "" || seenNets[tgt] {
			continue
		}
		seenNets[tgt] = true
		entry := map[string]any{"Target": tgt}
		if aliases := dedupAliases(extra.Aliases); len(aliases) > 0 {
			entry["Aliases"] = aliases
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

	modeSpec := map[string]any{
		"Replicated": map[string]any{
			"Replicas": uint64(replicas),
		},
	}
	if isGlobal {
		modeSpec = map[string]any{
			"Global": map[string]any{},
		}
	}

	updateParallelism := uint64(1)
	if spec.UpdateParallelism != nil {
		updateParallelism = *spec.UpdateParallelism
	}
	updateDelay := int64(2 * time.Second)
	if spec.UpdateDelaySet {
		updateDelay = int64(spec.UpdateDelay)
	}
	updateFailureAction := spec.UpdateFailureAction
	switch updateFailureAction {
	case "rollback", "pause", "continue":
	default:
		updateFailureAction = "rollback"
	}
	updateCfg := map[string]any{
		"Parallelism":   updateParallelism,
		"Delay":         updateDelay,
		"FailureAction": updateFailureAction,
		"Order":         order,
	}
	if spec.UpdateMonitor > 0 {
		updateCfg["Monitor"] = int64(spec.UpdateMonitor)
	}
	if spec.UpdateMaxFailureRatio > 0 {
		updateCfg["MaxFailureRatio"] = spec.UpdateMaxFailureRatio
	}

	rollbackParallelism := uint64(1)
	if spec.RollbackParallelism != nil {
		rollbackParallelism = *spec.RollbackParallelism
	}
	rollbackOrder := spec.RollbackOrder
	if rollbackOrder != "start-first" && rollbackOrder != "stop-first" {
		rollbackOrder = "stop-first"
	}
	rollbackCfg := map[string]any{
		"Parallelism": rollbackParallelism,
		"Order":       rollbackOrder,
	}
	if spec.RollbackDelaySet {
		rollbackCfg["Delay"] = int64(spec.RollbackDelay)
	}
	if spec.RollbackFailureAction == "pause" || spec.RollbackFailureAction == "continue" {
		rollbackCfg["FailureAction"] = spec.RollbackFailureAction
	}
	if spec.RollbackMonitor > 0 {
		rollbackCfg["Monitor"] = int64(spec.RollbackMonitor)
	}
	if spec.RollbackMaxFailureRatio > 0 {
		rollbackCfg["MaxFailureRatio"] = spec.RollbackMaxFailureRatio
	}

	payload := map[string]any{
		"Name":           spec.Name,
		"Labels":         spec.Labels,
		"TaskTemplate":   taskTemplate,
		"Mode":           modeSpec,
		"UpdateConfig":   updateCfg,
		"RollbackConfig": rollbackCfg,
	}

	epMode := "vip"
	if strings.EqualFold(strings.TrimSpace(spec.EndpointMode), "dnsrr") && len(spec.Ports) == 0 {
		epMode = "dnsrr"
	}
	if len(spec.Ports) > 0 {
		payload["EndpointSpec"] = map[string]any{
			"Mode":  epMode,
			"Ports": spec.Ports,
		}
	} else {
		payload["EndpointSpec"] = map[string]any{
			"Mode": epMode,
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
	if encoded := EncodeRegistryAuthHeader(auth, ""); encoded != "" {
		req.Header.Set("X-Registry-Auth", encoded)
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

func swarmSpecImage(spec map[string]any) string {
	tt, ok := spec["TaskTemplate"].(map[string]any)
	if !ok {
		return ""
	}
	cs, ok := tt["ContainerSpec"].(map[string]any)
	if !ok {
		return ""
	}
	img, _ := cs["Image"].(string)
	return strings.TrimSpace(img)
}

// CreateOrUpdateSwarmService idempotently deploys or performs a native Swarm rolling update.
// When switching between Replicated and Global service modes (which Docker Swarm disallows
// in place), the existing service is cleanly removed and recreated with the new mode.
func (c *Client) CreateOrUpdateSwarmService(ctx context.Context, spec SwarmDeploySpec, auth *RegistryAuth) (string, bool, error) {
	normAuth := auth.Normalized(spec.Image)
	existing, err := c.InspectSwarmService(ctx, spec.Name)
	if err == nil && existing != nil {
		existingMode, _ := existing.Spec["Mode"].(map[string]any)
		_, existingGlobal := existingMode["Global"]
		wantGlobal := strings.EqualFold(strings.TrimSpace(spec.Mode), "global")

		if existingGlobal != wantGlobal {
			if rmErr := c.RemoveSwarmService(ctx, existing.ID); rmErr != nil && !dockerNotFound(rmErr) {
				return existing.ID, false, fmt.Errorf("recreate swarm service for mode change: %w", rmErr)
			}
			deadline := time.Now().Add(4 * time.Second)
			for time.Now().Before(deadline) {
				if _, ierr := c.InspectSwarmService(ctx, spec.Name); ierr != nil {
					break
				}
				select {
				case <-ctx.Done():
					return "", false, ctx.Err()
				case <-time.After(200 * time.Millisecond):
				}
			}
		} else {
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
			if normAuth == nil {
				// Preserve previously distributed registry credentials on worker nodes when no new auth is supplied.
				path += "&registryAuthFrom=spec"
			}
			if err := c.doSwarmJSON(ctx, http.MethodPost, path, payload, normAuth, nil); err != nil {
				return existing.ID, true, err
			}
			return existing.ID, true, nil
		}
	}

	payload := buildSwarmServicePayload(spec)
	var created struct {
		ID string `json:"ID"`
	}
	if err := c.doSwarmJSON(ctx, http.MethodPost, "/services/create", payload, normAuth, &created); err != nil {
		return "", false, err
	}
	return created.ID, false, nil
}

// ScaleSwarmService changes the replica count of an existing Swarm service while preserving registry auth.
func (c *Client) ScaleSwarmService(ctx context.Context, idOrName string, replicas int) error {
	return c.ScaleSwarmServiceWithAuth(ctx, idOrName, replicas, nil)
}

// ScaleSwarmServiceWithAuth changes the replica count of an existing Swarm service,
// refreshing distributed registry credentials when auth is provided or preserving previous credentials otherwise.
func (c *Client) ScaleSwarmServiceWithAuth(ctx context.Context, idOrName string, replicas int, auth *RegistryAuth) error {
	existing, err := c.InspectSwarmService(ctx, idOrName)
	if err != nil {
		return err
	}
	if replicas < 0 {
		replicas = 0
	}
	if replicas > 0 && statefulSwarmSpec(existing.Spec) {
		if replicas > 1 {
			return fmt.Errorf("stateful service requires a single writer")
		}
		if err := c.validateStatefulPlacement(ctx, idOrName, existing); err != nil {
			return err
		}
	}
	existing.Spec["Mode"] = map[string]any{
		"Replicated": map[string]any{
			"Replicas": uint64(replicas),
		},
	}
	normAuth := auth.Normalized(swarmSpecImage(existing.Spec))
	path := fmt.Sprintf("/services/%s/update?version=%d", url.PathEscape(existing.ID), existing.Version.Index)
	if normAuth == nil {
		path += "&registryAuthFrom=spec"
	}
	return c.doSwarmJSON(ctx, http.MethodPost, path, existing.Spec, normAuth, nil)
}

// ForceRestartSwarmService increments ForceUpdate on a Swarm service to perform a rolling restart while preserving registry auth.
func (c *Client) ForceRestartSwarmService(ctx context.Context, idOrName string) error {
	return c.ForceRestartSwarmServiceWithAuth(ctx, idOrName, nil)
}

// ForceRestartSwarmServiceWithAuth performs a rolling restart, refreshing distributed registry credentials
// when auth is provided or preserving previous credentials otherwise.
func (c *Client) ForceRestartSwarmServiceWithAuth(ctx context.Context, idOrName string, auth *RegistryAuth) error {
	existing, err := c.InspectSwarmService(ctx, idOrName)
	if err != nil {
		return err
	}
	if statefulSwarmSpec(existing.Spec) {
		if err := c.validateStatefulPlacement(ctx, idOrName, existing); err != nil {
			return err
		}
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
	normAuth := auth.Normalized(swarmSpecImage(existing.Spec))
	path := fmt.Sprintf("/services/%s/update?version=%d", url.PathEscape(existing.ID), existing.Version.Index)
	if normAuth == nil {
		path += "&registryAuthFrom=spec"
	}
	return c.doSwarmJSON(ctx, http.MethodPost, path, existing.Spec, normAuth, nil)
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
			Timestamp       string `json:"Timestamp"`
			State           string `json:"State"`
			Message         string `json:"Message"`
			Err             string `json:"Err"`
			ContainerStatus struct {
				ContainerID string `json:"ContainerID"`
			} `json:"ContainerStatus"`
		} `json:"Status"`
		NetworksAttachments []struct {
			Network struct {
				ID   string `json:"ID"`
				Spec struct {
					Name string `json:"Name"`
				} `json:"Spec"`
			} `json:"Network"`
			Addresses []string `json:"Addresses"`
		} `json:"NetworksAttachments"`
	}
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &raw); err != nil {
		return nil, err
	}
	out := make([]SwarmTask, 0, len(raw))
	for _, t := range raw {
		var netIPs map[string]string
		for _, na := range t.NetworksAttachments {
			name := strings.TrimSpace(na.Network.Spec.Name)
			if name == "" {
				name = strings.TrimSpace(na.Network.ID)
			}
			if name == "" || len(na.Addresses) == 0 {
				continue
			}
			addr := strings.TrimSpace(na.Addresses[0])
			if slash := strings.Index(addr, "/"); slash > 0 {
				addr = addr[:slash]
			}
			if addr == "" {
				continue
			}
			if netIPs == nil {
				netIPs = make(map[string]string)
			}
			netIPs[name] = addr
		}
		// Status.Timestamp describes the current state. Only running tasks
		// can use it as a start time when container telemetry is unavailable.
		var startedAt string
		if t.Status.State == "running" {
			startedAt = t.Status.Timestamp
		}
		out = append(out, SwarmTask{
			ID:           t.ID,
			Slot:         t.Slot,
			NodeID:       t.NodeID,
			StartedAt:    startedAt,
			ContainerID:  t.Status.ContainerStatus.ContainerID,
			Image:        t.Spec.ContainerSpec.Image,
			DeploymentID: t.Spec.ContainerSpec.Labels["tinypass.deployment_id"],
			DesiredState: t.DesiredState,
			State:        t.Status.State,
			Message:      t.Status.Message,
			Err:          t.Status.Err,
			UpdatedAt:    t.UpdatedAt,
			NetworkIPs:   netIPs,
		})
	}
	return out, nil
}

// ResolveRoutableContainerIP chooses a routable container IP depending on whether tinyPass
// runs inside a Docker container or directly on the host. When running inside a non-host
// container, it automatically attaches the tinyPass container to the target's overlay/bridge
// network if not already attached, preventing "i/o timeout" when dialing Swarm overlay IPs.
func (c *Client) ResolveRoutableContainerIP(ctx context.Context, containerID, overlayNet string) (string, error) {
	info, err := c.InspectContainer(ctx, containerID)
	if err != nil {
		return "", err
	}

	useContainerNet := detectRunningInContainer()
	var self *ContainerInspect
	if useContainerNet {
		if s, serr := c.InspectSelfContainer(ctx); serr == nil && s != nil {
			self = s
			if strings.EqualFold(self.HostConfig.NetworkMode, "host") {
				useContainerNet = false
			}
		}
	}

	if useContainerNet {
		type netCand struct {
			name string
			ip   string
		}
		var candidates []netCand
		added := map[string]bool{}
		addNet := func(name string) {
			name = strings.TrimSpace(name)
			if name == "" || added[name] || isNonAttachableDockerNetwork(name) {
				return
			}
			if n, ok := info.NetworkSettings.Networks[name]; ok && strings.TrimSpace(n.IPAddress) != "" {
				added[name] = true
				candidates = append(candidates, netCand{name: name, ip: strings.TrimSpace(n.IPAddress)})
			}
		}

		// Priority 1 & 2: managed Swarm overlay network (<name> and <name>-overlay fallback)
		addNet(overlayNet)
		if overlayNet != "" {
			addNet(overlayNet + "-overlay")
		}

		// Collect remaining attachable networks deterministically (shared with self first)
		remaining := make([]string, 0, len(info.NetworkSettings.Networks))
		for name, n := range info.NetworkSettings.Networks {
			if added[name] || isNonAttachableDockerNetwork(name) || strings.TrimSpace(n.IPAddress) == "" {
				continue
			}
			remaining = append(remaining, name)
		}
		sort.Strings(remaining)
		if self != nil {
			for _, name := range remaining {
				if _, shared := self.NetworkSettings.Networks[name]; shared {
					addNet(name)
				}
			}
		}
		for _, name := range remaining {
			addNet(name)
		}

		if self != nil {
			// Prefer any network we are already attached to
			for _, cand := range candidates {
				if _, attached := self.NetworkSettings.Networks[cand.name]; attached {
					return cand.ip, nil
				}
			}
			// Auto-attach self container to the highest-priority attachable network
			for _, cand := range candidates {
				if err := c.ConnectContainerToNetwork(ctx, cand.name, self.ID); err == nil {
					return cand.ip, nil
				}
			}
		}

		if len(candidates) > 0 {
			return candidates[0].ip, nil
		}
	} else {
		// On Linux host (or --network host), docker_gwbridge and bridge IPs are directly reachable
		// from the host routing table, whereas Swarm VXLAN overlay IPs live inside a container netns.
		if n, ok := info.NetworkSettings.Networks["docker_gwbridge"]; ok && strings.TrimSpace(n.IPAddress) != "" {
			return strings.TrimSpace(n.IPAddress), nil
		}
		if n, ok := info.NetworkSettings.Networks["bridge"]; ok && strings.TrimSpace(n.IPAddress) != "" {
			return strings.TrimSpace(n.IPAddress), nil
		}
	}

	// Deterministic final fallback avoiding Swarm internal ingress routing mesh IP
	names := make([]string, 0, len(info.NetworkSettings.Networks))
	for name := range info.NetworkSettings.Networks {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if strings.EqualFold(name, "ingress") {
			continue
		}
		if ip := strings.TrimSpace(info.NetworkSettings.Networks[name].IPAddress); ip != "" {
			return ip, nil
		}
	}
	if strings.TrimSpace(info.NetworkSettings.IPAddress) != "" {
		return strings.TrimSpace(info.NetworkSettings.IPAddress), nil
	}
	return "", errors.New("container has no routable IP")
}

func statefulSwarmSpec(spec map[string]any) bool {
	if storageNodeLabel(spec) != "" {
		return true
	}
	tt, _ := spec["TaskTemplate"].(map[string]any)
	cs, _ := tt["ContainerSpec"].(map[string]any)
	mounts, _ := cs["Mounts"].([]any)
	return len(mounts) > 0
}
func storageNodeLabel(spec map[string]any) string {
	labels, _ := spec["Labels"].(map[string]any)
	owner, _ := labels["tinypass.storage_node"].(string)
	return strings.TrimSpace(owner)
}
func swarmSpecConstraints(spec map[string]any) []string {
	tt, _ := spec["TaskTemplate"].(map[string]any)
	placement, _ := tt["Placement"].(map[string]any)
	var out []string
	switch raw := placement["Constraints"].(type) {
	case []any:
		for _, v := range raw {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
	case []string:
		for _, s := range raw {
			if strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
	}
	return out
}
func swarmSpecReplicas(spec map[string]any) uint64 {
	mode, _ := spec["Mode"].(map[string]any)
	rep, _ := mode["Replicated"].(map[string]any)
	switch v := rep["Replicas"].(type) {
	case float64:
		if v > 0 {
			return uint64(v)
		}
	case uint64:
		return v
	case int:
		if v > 0 {
			return uint64(v)
		}
	}
	return 0
}
func existingPinnedNodeID(spec map[string]any) string {
	pinned := map[string]bool{}
	for _, raw := range swarmSpecConstraints(spec) {
		field, op, val, err := store.ParseSwarmConstraint(raw)
		if err != nil {
			continue
		}
		if field == "node.id" && op == "==" && val != "" {
			pinned[val] = true
		}
	}
	if len(pinned) != 1 {
		return ""
	}
	for id := range pinned {
		return id
	}
	return ""
}
func specHasNodePin(spec map[string]any, nodeID string) bool {
	nodeID = strings.TrimSpace(nodeID)
	if nodeID == "" {
		return false
	}
	for _, raw := range swarmSpecConstraints(spec) {
		if strings.ReplaceAll(raw, " ", "") == "node.id=="+nodeID {
			return true
		}
	}
	return false
}

// ReconcileConstraintsForStorageNode removes direct node pins/exclusions and role
// constraints that conflict with target, and optionally prepends pinExpr.
func ReconcileConstraintsForStorageNode(constraints []string, target SwarmNodeInfo, pinExpr string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(constraints)+1)
	add := func(expr string) {
		expr = strings.TrimSpace(expr)
		if expr == "" {
			return
		}
		key := strings.ReplaceAll(expr, " ", "")
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, expr)
	}
	if strings.TrimSpace(pinExpr) != "" {
		add(pinExpr)
	}
	for _, raw := range constraints {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		field, op, val, err := store.ParseSwarmConstraint(trimmed)
		if err != nil {
			add(trimmed)
			continue
		}
		if op == "==" && (field == "node.id" || field == "node.hostname") {
			continue
		}
		if op == "!=" && field == "node.id" && val == target.ID {
			continue
		}
		if op == "!=" && field == "node.hostname" && target.Hostname != "" && val == target.Hostname {
			continue
		}
		if op == "==" && field == "node.role" && target.Role != "" && !strings.EqualFold(val, target.Role) {
			continue
		}
		add(trimmed)
	}
	return out
}

func (c *Client) inferUnlabelledStatefulNode(ctx context.Context, spec map[string]any, tasks []SwarmTask) (string, error) {
	observed := map[string]bool{}
	for _, t := range tasks {
		if t.NodeID != "" && t.ContainerID != "" {
			observed[t.NodeID] = true
		}
	}
	if len(observed) == 1 {
		for node := range observed {
			return node, nil
		}
	}
	if len(observed) == 0 {
		// Unambiguous fallback 1: existing Swarm service spec already carries a single node.id== constraint.
		if pinned := existingPinnedNodeID(spec); pinned != "" {
			return pinned, nil
		}
		// Unambiguous fallback 2: single-node Swarm cluster has only one possible node.
		if nodes, err := c.ListSwarmNodes(ctx, ""); err == nil && len(nodes) == 1 && nodes[0].ID != "" {
			return nodes[0].ID, nil
		}
	}
	return "", fmt.Errorf("cannot determine original local volume node; verify and migrate/restore storage before redeploy")
}

func (c *Client) resolveStatefulNode(ctx context.Context, name string, previouslyDeployed bool) (string, error) {
	return c.resolveStatefulNodeWithConstraints(ctx, name, previouslyDeployed, nil)
}

func (c *Client) resolveStatefulNodeWithConstraints(ctx context.Context, name string, previouslyDeployed bool, constraints []string) (string, error) {
	existing, err := c.InspectSwarmService(ctx, name)
	owner := ""
	isExisting := false
	if err == nil && existing != nil {
		isExisting = true
		owner = storageNodeLabel(existing.Spec)
		if owner == "" {
			tasks, err := c.ListSwarmServiceTasks(ctx, name)
			if err != nil {
				return "", err
			}
			owner, err = c.inferUnlabelledStatefulNode(ctx, existing.Spec, tasks)
			if err != nil {
				return "", err
			}
		}
	} else {
		if err != nil && !strings.Contains(err.Error(), "(404)") {
			return "", err
		}
		if previouslyDeployed {
			return "", fmt.Errorf("previously deployed stateful service missing; confirm data migration/restore before recreating")
		}
		info, err := c.Info(ctx)
		if err != nil {
			return "", err
		}
		if len(constraints) > 0 {
			nodes, nerr := c.ListSwarmNodes(ctx, info.Swarm.NodeID)
			if nerr != nil {
				return "", nerr
			}
			var matching []SwarmNodeInfo
			for _, n := range nodes {
				if n.State == "ready" && n.Availability == "active" && MatchSwarmNodeConstraints(n, constraints) {
					matching = append(matching, n)
				}
			}
			if len(matching) == 0 {
				return "", fmt.Errorf("no ready/active Swarm node matches placement constraints for stateful service")
			}
			// Prefer the local manager when it satisfies the constraints, otherwise pick the matched target node.
			owner = matching[0].ID
			for _, m := range matching {
				if m.ID == info.Swarm.NodeID {
					owner = m.ID
					break
				}
			}
		} else {
			owner = info.Swarm.NodeID
		}
	}
	ownerInfo, err := c.checkStorageNodeInfo(ctx, owner)
	if err != nil {
		return "", err
	}
	if isExisting && len(constraints) > 0 && ownerInfo != nil && !MatchSwarmNodeConstraints(*ownerInfo, constraints) {
		return "", fmt.Errorf("stateful service local volume is pinned to Swarm node %s (%s), which conflicts with placement constraints; migrate or restore data before rescheduling", ownerInfo.Hostname, owner)
	}
	return owner, nil
}

// PinSwarmServiceStorageNode explicitly records tinypass.storage_node and a matching
// node.id== placement constraint on an existing Swarm service without altering its replica count.
func (c *Client) PinSwarmServiceStorageNode(ctx context.Context, name, targetNodeID string, allowRunningSwitch bool) (*SwarmNodeInfo, error) {
	targetNodeID = strings.TrimSpace(targetNodeID)
	if targetNodeID == "" {
		return nil, fmt.Errorf("target storage node ID is required")
	}
	existing, err := c.InspectSwarmService(ctx, name)
	if err != nil {
		return nil, err
	}
	ownerInfo, err := c.checkStorageNodeInfo(ctx, targetNodeID)
	if err != nil {
		return nil, err
	}
	existingOwner := storageNodeLabel(existing.Spec)
	replicas := swarmSpecReplicas(existing.Spec)
	tasks, err := c.ListSwarmServiceTasks(ctx, name)
	if err != nil {
		return nil, err
	}
	runningElsewhere := false
	for _, t := range tasks {
		if t.DesiredState == "running" && t.State == "running" && t.NodeID != "" && t.NodeID != targetNodeID {
			runningElsewhere = true
			break
		}
	}
	if !allowRunningSwitch && (runningElsewhere || (replicas > 0 && existingOwner != "" && existingOwner != targetNodeID)) {
		return nil, fmt.Errorf("stop the stateful service before changing its storage node")
	}

	labels, _ := existing.Spec["Labels"].(map[string]any)
	if labels == nil {
		labels = map[string]any{}
	}
	labels["tinypass.storage_node"] = targetNodeID
	existing.Spec["Labels"] = labels

	tt, _ := existing.Spec["TaskTemplate"].(map[string]any)
	if tt == nil {
		tt = map[string]any{}
	}
	placement, _ := tt["Placement"].(map[string]any)
	if placement == nil {
		placement = map[string]any{}
	}
	nextConstraints := ReconcileConstraintsForStorageNode(swarmSpecConstraints(existing.Spec), *ownerInfo, "node.id=="+targetNodeID)
	if !MatchSwarmNodeConstraints(*ownerInfo, nextConstraints) {
		return nil, fmt.Errorf("target storage node %s (%s) does not satisfy existing placement constraints; update conflicting constraints first", ownerInfo.Hostname, targetNodeID)
	}
	placement["Constraints"] = nextConstraints
	tt["Placement"] = placement
	existing.Spec["TaskTemplate"] = tt

	path := fmt.Sprintf("/services/%s/update?version=%d&registryAuthFrom=spec", url.PathEscape(existing.ID), existing.Version.Index)
	if err := c.doSwarmJSON(ctx, http.MethodPost, path, existing.Spec, nil, nil); err != nil {
		return nil, err
	}
	return ownerInfo, nil
}
func (c *Client) checkStorageNode(ctx context.Context, owner string) error {
	_, err := c.checkStorageNodeInfo(ctx, owner)
	return err
}
func (c *Client) checkStorageNodeInfo(ctx context.Context, owner string) (*SwarmNodeInfo, error) {
	if owner == "" {
		return nil, fmt.Errorf("local volume ownership node unavailable")
	}
	nodes, err := c.ListSwarmNodes(ctx, owner)
	if err != nil {
		return nil, err
	}
	for i := range nodes {
		n := nodes[i]
		if n.ID == owner && n.State == "ready" && n.Availability == "active" {
			return &n, nil
		}
	}
	return nil, fmt.Errorf("local volume owner node %s is not active/ready; migrate or restore data before starting", owner)
}
func (c *Client) validateStatefulPlacement(ctx context.Context, name string, existing *SwarmServiceInspect) error {
	owner := storageNodeLabel(existing.Spec)
	if owner == "" {
		return fmt.Errorf("local volume ownership not recorded; redeploy to pin the verified original node before starting/scaling")
	}
	if !specHasNodePin(existing.Spec, owner) {
		return fmt.Errorf("storage node placement constraint not verified; redeploy before starting/scaling")
	}
	if err := c.checkStorageNode(ctx, owner); err != nil {
		return err
	}
	return c.verifyExistingVolumeSources(ctx, name, owner)
}

// verifyExistingVolumeSources validates the exact existing storage on the owner
// daemon or an authenticated, fresh attestation collected by the Hub from it.
func (c *Client) verifyExistingVolumeSources(ctx context.Context, name, owner string) error {
	req, err := c.StorageRequirementForService(ctx, name)
	if err != nil {
		return err
	}
	if req == nil {
		return nil
	}
	if req.OwnerNode != owner {
		return fmt.Errorf("storage owner changed during deployment")
	}
	if req.ManagerNode == owner {
		return c.VerifyStorageRequirement(ctx, *req)
	}
	if err := validateStorageProof(req, storageProofFrom(ctx), time.Now()); err != nil {
		return fmt.Errorf("remote storage owner %s: %w", owner, err)
	}
	return nil
}
