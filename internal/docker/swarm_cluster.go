package docker

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

// SwarmNodeInfo represents a single member node inside a Docker Swarm cluster.
type SwarmNodeInfo struct {
	ID            string            `json:"id"`
	Version       uint64            `json:"version"`
	Hostname      string            `json:"hostname"`
	Role          string            `json:"role"`         // manager | worker
	Availability  string            `json:"availability"` // active | pause | drain
	Labels        map[string]string `json:"labels"`
	State         string            `json:"state"` // ready | down | unknown | disconnected
	Addr          string            `json:"addr"`
	Leader        bool              `json:"leader"`
	Reachability  string            `json:"reachability,omitempty"`
	ManagerAddr   string            `json:"manager_addr,omitempty"`
	EngineVersion string            `json:"engine_version,omitempty"`
	OS            string            `json:"os,omitempty"`
	Arch          string            `json:"arch,omitempty"`
	CPUCores      float64           `json:"cpu_cores"`
	MemBytes      int64             `json:"mem_bytes"`
	IsSelf        bool              `json:"is_self"`
}

// SwarmClusterInfo captures Docker Swarm membership, join tokens, and member nodes for a host.
type SwarmClusterInfo struct {
	LocalNodeState   string          `json:"local_node_state"` // active | inactive | pending | error | locked
	ControlAvailable bool            `json:"control_available"`
	NodeID           string          `json:"node_id,omitempty"`
	NodeAddr         string          `json:"node_addr,omitempty"`
	ClusterID        string          `json:"cluster_id,omitempty"`
	Error            string          `json:"error,omitempty"`
	Managers         int             `json:"managers"`
	NodesCount       int             `json:"nodes_count"`
	RemoteManagers   []string        `json:"remote_managers,omitempty"`
	AdvertiseAddr    string          `json:"advertise_addr,omitempty"`
	WorkerToken      string          `json:"worker_token,omitempty"`
	ManagerToken     string          `json:"manager_token,omitempty"`
	JoinWorkerCmd    string          `json:"join_worker_cmd,omitempty"`
	JoinManagerCmd   string          `json:"join_manager_cmd,omitempty"`
	SwarmNodes       []SwarmNodeInfo `json:"swarm_nodes"`
}

// SwarmActionRequest describes a Swarm cluster or member-node management operation.
type SwarmActionRequest struct {
	Action        string            `json:"action"` // init | join | leave | update_node | remove_node
	AdvertiseAddr string            `json:"advertise_addr,omitempty"`
	ListenAddr    string            `json:"listen_addr,omitempty"`
	RemoteAddrs   []string          `json:"remote_addrs,omitempty"`
	JoinToken     string            `json:"join_token,omitempty"`
	Force         bool              `json:"force,omitempty"`
	SwarmNodeID   string            `json:"swarm_node_id,omitempty"`
	Role          string            `json:"role,omitempty"`         // manager | worker
	Availability  string            `json:"availability,omitempty"` // active | pause | drain
	Labels        map[string]string `json:"labels,omitempty"`
	UpdateLabels  bool              `json:"update_labels,omitempty"`
}

// InspectSwarmCluster queries Docker Engine for Swarm cluster status, join tokens, and member nodes.
func (c *Client) InspectSwarmCluster(ctx context.Context) (*SwarmClusterInfo, error) {
	var rawInfo struct {
		Swarm struct {
			NodeID           string `json:"NodeID"`
			NodeAddr         string `json:"NodeAddr"`
			LocalNodeState   string `json:"LocalNodeState"`
			ControlAvailable bool   `json:"ControlAvailable"`
			Error            string `json:"Error"`
			Managers         int    `json:"Managers"`
			Nodes            int    `json:"Nodes"`
			RemoteManagers   []struct {
				NodeID string `json:"NodeID"`
				Addr   string `json:"Addr"`
			} `json:"RemoteManagers"`
			Cluster *struct {
				ID string `json:"ID"`
			} `json:"Cluster"`
		} `json:"Swarm"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/info", nil, &rawInfo); err != nil {
		return nil, err
	}

	sw := rawInfo.Swarm
	state := strings.ToLower(strings.TrimSpace(sw.LocalNodeState))
	if state == "" {
		state = "inactive"
	}
	out := &SwarmClusterInfo{
		LocalNodeState:   state,
		ControlAvailable: sw.ControlAvailable,
		NodeID:           sw.NodeID,
		NodeAddr:         sw.NodeAddr,
		Error:            sw.Error,
		Managers:         sw.Managers,
		NodesCount:       sw.Nodes,
		SwarmNodes:       []SwarmNodeInfo{},
	}
	if sw.Cluster != nil {
		out.ClusterID = sw.Cluster.ID
	}
	for _, rm := range sw.RemoteManagers {
		if addr := strings.TrimSpace(rm.Addr); addr != "" {
			out.RemoteManagers = append(out.RemoteManagers, addr)
		}
	}

	if len(out.RemoteManagers) > 0 {
		out.AdvertiseAddr = out.RemoteManagers[0]
	} else if out.NodeAddr != "" {
		out.AdvertiseAddr = out.NodeAddr + ":2377"
	}

	if state == "active" && sw.ControlAvailable {
		var swarmMeta struct {
			ID         string `json:"ID"`
			JoinTokens struct {
				Worker  string `json:"Worker"`
				Manager string `json:"Manager"`
			} `json:"JoinTokens"`
		}
		if err := c.doJSON(ctx, http.MethodGet, "/swarm", nil, &swarmMeta); err == nil {
			if out.ClusterID == "" {
				out.ClusterID = swarmMeta.ID
			}
			out.WorkerToken = swarmMeta.JoinTokens.Worker
			out.ManagerToken = swarmMeta.JoinTokens.Manager
			addr := out.AdvertiseAddr
			if addr == "" {
				addr = "<MANAGER-IP>:2377"
			}
			if out.WorkerToken != "" {
				out.JoinWorkerCmd = fmt.Sprintf("docker swarm join --token %s %s", out.WorkerToken, addr)
			}
			if out.ManagerToken != "" {
				out.JoinManagerCmd = fmt.Sprintf("docker swarm join --token %s %s", out.ManagerToken, addr)
			}
		}

		if nodes, err := c.ListSwarmNodes(ctx, sw.NodeID); err == nil {
			out.SwarmNodes = nodes
			out.NodesCount = len(nodes)
			mgrs := 0
			for _, n := range nodes {
				if n.Role == "manager" {
					mgrs++
				}
			}
			out.Managers = mgrs
		}
	}

	return out, nil
}

// ListSwarmNodes lists all member nodes visible from a Swarm manager.
func (c *Client) ListSwarmNodes(ctx context.Context, selfNodeID string) ([]SwarmNodeInfo, error) {
	var raw []struct {
		ID      string `json:"ID"`
		Version struct {
			Index uint64 `json:"Index"`
		} `json:"Version"`
		Spec struct {
			Role         string            `json:"Role"`
			Availability string            `json:"Availability"`
			Labels       map[string]string `json:"Labels"`
		} `json:"Spec"`
		Description struct {
			Hostname string `json:"Hostname"`
			Platform struct {
				Architecture string `json:"Architecture"`
				OS           string `json:"OS"`
			} `json:"Platform"`
			Resources struct {
				NanoCPUs    int64 `json:"NanoCPUs"`
				MemoryBytes int64 `json:"MemoryBytes"`
			} `json:"Resources"`
			Engine struct {
				EngineVersion string `json:"EngineVersion"`
			} `json:"Engine"`
		} `json:"Description"`
		Status struct {
			State string `json:"State"`
			Addr  string `json:"Addr"`
		} `json:"Status"`
		ManagerStatus *struct {
			Leader       bool   `json:"Leader"`
			Reachability string `json:"Reachability"`
			Addr         string `json:"Addr"`
		} `json:"ManagerStatus"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/nodes", nil, &raw); err != nil {
		return nil, err
	}
	out := make([]SwarmNodeInfo, 0, len(raw))
	for _, r := range raw {
		labels := r.Spec.Labels
		if labels == nil {
			labels = map[string]string{}
		}
		item := SwarmNodeInfo{
			ID:            r.ID,
			Version:       r.Version.Index,
			Hostname:      r.Description.Hostname,
			Role:          strings.ToLower(r.Spec.Role),
			Availability:  strings.ToLower(r.Spec.Availability),
			Labels:        labels,
			State:         strings.ToLower(r.Status.State),
			Addr:          r.Status.Addr,
			EngineVersion: r.Description.Engine.EngineVersion,
			OS:            r.Description.Platform.OS,
			Arch:          r.Description.Platform.Architecture,
			CPUCores:      float64(r.Description.Resources.NanoCPUs) / 1e9,
			MemBytes:      r.Description.Resources.MemoryBytes,
			IsSelf:        selfNodeID != "" && r.ID == selfNodeID,
		}
		if r.ManagerStatus != nil {
			item.Leader = r.ManagerStatus.Leader
			item.Reachability = strings.ToLower(r.ManagerStatus.Reachability)
			item.ManagerAddr = r.ManagerStatus.Addr
		}
		out = append(out, item)
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Leader != out[j].Leader {
			return out[i].Leader
		}
		if (out[i].Role == "manager") != (out[j].Role == "manager") {
			return out[i].Role == "manager"
		}
		return out[i].Hostname < out[j].Hostname
	})
	return out, nil
}

// InitSwarm initializes a Docker Swarm cluster on this host.
func (c *Client) InitSwarm(ctx context.Context, advertiseAddr, listenAddr string) error {
	listenAddr = strings.TrimSpace(listenAddr)
	if listenAddr == "" {
		listenAddr = "0.0.0.0:2377"
	}
	payload := map[string]any{
		"ListenAddr": listenAddr,
	}
	if adv := strings.TrimSpace(advertiseAddr); adv != "" {
		payload["AdvertiseAddr"] = adv
	}
	return c.doJSON(ctx, http.MethodPost, "/swarm/init", payload, nil)
}

// JoinSwarm joins this host to an existing Docker Swarm cluster.
func (c *Client) JoinSwarm(ctx context.Context, remoteAddrs []string, joinToken, advertiseAddr, listenAddr string) error {
	addrs := make([]string, 0, len(remoteAddrs))
	for _, a := range remoteAddrs {
		if s := strings.TrimSpace(a); s != "" {
			addrs = append(addrs, s)
		}
	}
	joinToken = strings.TrimSpace(joinToken)
	if len(addrs) == 0 || joinToken == "" {
		return errors.New("remote_addrs and join_token are required to join swarm")
	}
	listenAddr = strings.TrimSpace(listenAddr)
	if listenAddr == "" {
		listenAddr = "0.0.0.0:2377"
	}
	payload := map[string]any{
		"ListenAddr":  listenAddr,
		"RemoteAddrs": addrs,
		"JoinToken":   joinToken,
	}
	if adv := strings.TrimSpace(advertiseAddr); adv != "" {
		payload["AdvertiseAddr"] = adv
	}
	return c.doJSON(ctx, http.MethodPost, "/swarm/join", payload, nil)
}

// LeaveSwarm removes this host from its current Docker Swarm cluster.
func (c *Client) LeaveSwarm(ctx context.Context, force bool) error {
	path := "/swarm/leave"
	if force {
		path += "?force=true"
	}
	return c.doJSON(ctx, http.MethodPost, path, nil, nil)
}

// UpdateSwarmNode updates a Swarm member node's role, availability, and/or labels.
func (c *Client) UpdateSwarmNode(ctx context.Context, nodeID, role, availability string, labels map[string]string, updateLabels bool) error {
	nodeID = strings.TrimSpace(nodeID)
	if nodeID == "" {
		return errors.New("swarm_node_id is required")
	}
	var current struct {
		ID      string `json:"ID"`
		Version struct {
			Index uint64 `json:"Index"`
		} `json:"Version"`
		Spec map[string]any `json:"Spec"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/nodes/"+url.PathEscape(nodeID), nil, &current); err != nil {
		return err
	}
	if current.Spec == nil {
		current.Spec = map[string]any{}
	}
	if r := strings.ToLower(strings.TrimSpace(role)); r != "" {
		if r != "manager" && r != "worker" {
			return fmt.Errorf("invalid swarm node role %q", role)
		}
		current.Spec["Role"] = r
	}
	if av := strings.ToLower(strings.TrimSpace(availability)); av != "" {
		if av != "active" && av != "pause" && av != "drain" {
			return fmt.Errorf("invalid swarm node availability %q", availability)
		}
		current.Spec["Availability"] = av
	}
	if updateLabels {
		clean := map[string]string{}
		for k, v := range labels {
			if tk := strings.TrimSpace(k); tk != "" {
				clean[tk] = strings.TrimSpace(v)
			}
		}
		current.Spec["Labels"] = clean
	}
	path := fmt.Sprintf("/nodes/%s/update?version=%d", url.PathEscape(current.ID), current.Version.Index)
	return c.doJSON(ctx, http.MethodPost, path, current.Spec, nil)
}

// RemoveSwarmNode deletes a node entry from the Docker Swarm cluster.
func (c *Client) RemoveSwarmNode(ctx context.Context, nodeID string, force bool) error {
	nodeID = strings.TrimSpace(nodeID)
	if nodeID == "" {
		return errors.New("swarm_node_id is required")
	}
	path := "/nodes/" + url.PathEscape(nodeID)
	if force {
		path += "?force=true"
	}
	return c.doJSON(ctx, http.MethodDelete, path, nil, nil)
}

// ExecuteSwarmAction dispatches a Swarm cluster or member-node management command.
func (e *Executor) ExecuteSwarmAction(ctx context.Context, req SwarmActionRequest) error {
	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case "init":
		return e.client.InitSwarm(ctx, req.AdvertiseAddr, req.ListenAddr)
	case "join":
		return e.client.JoinSwarm(ctx, req.RemoteAddrs, req.JoinToken, req.AdvertiseAddr, req.ListenAddr)
	case "leave":
		return e.client.LeaveSwarm(ctx, req.Force)
	case "update_node":
		return e.client.UpdateSwarmNode(ctx, req.SwarmNodeID, req.Role, req.Availability, req.Labels, req.UpdateLabels)
	case "remove_node":
		return e.client.RemoveSwarmNode(ctx, req.SwarmNodeID, req.Force)
	default:
		return fmt.Errorf("unsupported swarm action %q", req.Action)
	}
}
