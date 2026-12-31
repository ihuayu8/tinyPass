package docker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tinypass/tinypass/internal/netutil"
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

// WireGuardClusterSummary exposes a lightweight overview of a cluster's WireGuard mesh in Swarm status responses.
type WireGuardClusterSummary struct {
	Configured       bool   `json:"configured"`
	Active           bool   `json:"active"`
	InterfaceName    string `json:"interface_name,omitempty"`
	SubnetCIDR       string `json:"subnet_cidr,omitempty"`
	ListenPort       int    `json:"listen_port,omitempty"`
	MTU              int    `json:"mtu,omitempty"`
	PeerCount        int    `json:"peer_count,omitempty"`
	SwarmUsingWG     bool   `json:"swarm_using_wg,omitempty"`
	NeedsRepair      bool   `json:"needs_repair,omitempty"`
	RepairReason     string `json:"repair_reason,omitempty"`
	DownOnlineAgents int    `json:"down_online_agents,omitempty"`
}

// SwarmClusterInfo captures Docker Swarm membership, join tokens, and member nodes for a host.
type SwarmClusterInfo struct {
	LocalNodeState           string                   `json:"local_node_state"` // active | inactive | pending | error | locked
	ControlAvailable         bool                     `json:"control_available"`
	NodeID                   string                   `json:"node_id,omitempty"`
	NodeAddr                 string                   `json:"node_addr,omitempty"`
	ClusterID                string                   `json:"cluster_id,omitempty"`
	Error                    string                   `json:"error,omitempty"`
	Managers                 int                      `json:"managers"`
	NodesCount               int                      `json:"nodes_count"`
	RemoteManagers           []string                 `json:"remote_managers,omitempty"`
	AdvertiseAddr            string                   `json:"advertise_addr,omitempty"`
	PublicAdvertiseAddr      string                   `json:"public_advertise_addr,omitempty"`
	PrivateAdvertiseAddr     string                   `json:"private_advertise_addr,omitempty"`
	NetworkMode              string                   `json:"network_mode,omitempty"` // public | private | loopback | mixed
	LoopbackAdvertiseWarning bool                     `json:"loopback_advertise_warning,omitempty"`
	NATVXLANWarning          bool                     `json:"nat_vxlan_warning,omitempty"`
	NATVXLANReason           string                   `json:"nat_vxlan_reason,omitempty"`
	IngressSubnets           []string                 `json:"ingress_subnets,omitempty"`
	IngressMTU               int                      `json:"ingress_mtu,omitempty"`
	DefaultAddrPool          []string                 `json:"default_addr_pool,omitempty"`
	DefaultSubnetSize        int                      `json:"default_subnet_size,omitempty"`
	OverlaySubnets           []string                 `json:"overlay_subnets,omitempty"`
	WireGuardMesh            *WireGuardClusterSummary `json:"wireguard_mesh,omitempty"`
	WorkerToken              string                   `json:"worker_token,omitempty"`
	ManagerToken             string                   `json:"manager_token,omitempty"`
	JoinWorkerCmd            string                   `json:"join_worker_cmd,omitempty"`
	JoinManagerCmd           string                   `json:"join_manager_cmd,omitempty"`
	SwarmNodes               []SwarmNodeInfo          `json:"swarm_nodes"`
}

// SwarmActionRequest describes a Swarm cluster or member-node management operation.
type SwarmActionRequest struct {
	Action             string            `json:"action"` // init | join | rejoin | leave | update_node | remove_node
	AdvertiseAddr      string            `json:"advertise_addr,omitempty"`
	ListenAddr         string            `json:"listen_addr,omitempty"`
	DataPathAddr       string            `json:"data_path_addr,omitempty"`
	RemoteAddrs        []string          `json:"remote_addrs,omitempty"`
	JoinToken          string            `json:"join_token,omitempty"`
	Force              bool              `json:"force,omitempty"`
	ForceNewCluster    bool              `json:"force_new_cluster,omitempty"`
	SwarmNodeID        string            `json:"swarm_node_id,omitempty"`
	SwarmClusterID     string            `json:"swarm_cluster_id,omitempty"`
	WireGuardInterface string            `json:"wireguard_interface,omitempty"`
	Role               string            `json:"role,omitempty"`         // manager | worker
	Availability       string            `json:"availability,omitempty"` // active | pause | drain
	Labels             map[string]string `json:"labels,omitempty"`
	UpdateLabels       bool              `json:"update_labels,omitempty"`
}

// InspectSwarmCluster queries Docker Engine for Swarm cluster status, join tokens, member nodes,
// and ingress/overlay network subnets.
func (c *Client) InspectSwarmCluster(ctx context.Context) (*SwarmClusterInfo, error) {
	return c.inspectSwarmCluster(ctx, true)
}

func (c *Client) inspectSwarmCluster(ctx context.Context, includeNetworks bool) (*SwarmClusterInfo, error) {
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

	// Pick a non-loopback advertise address from RemoteManagers or NodeAddr first.
	for _, rm := range out.RemoteManagers {
		if !netutil.IsLoopbackOrUnspecified(rm) {
			out.AdvertiseAddr = rm
			break
		}
	}
	if out.AdvertiseAddr == "" && out.NodeAddr != "" && !netutil.IsLoopbackOrUnspecified(out.NodeAddr) {
		out.AdvertiseAddr = net.JoinHostPort(out.NodeAddr, "2377")
	}
	if out.AdvertiseAddr == "" && (len(out.RemoteManagers) > 0 || out.NodeAddr != "") {
		out.LoopbackAdvertiseWarning = true
	}

	if state == "active" && sw.ControlAvailable {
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
			if out.AdvertiseAddr == "" {
				for _, n := range nodes {
					if n.Role != "manager" {
						continue
					}
					if n.ManagerAddr != "" && !netutil.IsLoopbackOrUnspecified(n.ManagerAddr) {
						out.AdvertiseAddr = n.ManagerAddr
						break
					}
					if n.Addr != "" && !netutil.IsLoopbackOrUnspecified(n.Addr) {
						out.AdvertiseAddr = net.JoinHostPort(n.Addr, "2377")
						break
					}
				}
			}
		}

		// Record detected local non-loopback IP as private/public candidate so even
		// Swarms initially bootstrapped on 127.0.0.1 never emit 127.0.0.1:2377.
		if localIP := netutil.DetectLocalIP(); localIP != "" {
			localAddr := net.JoinHostPort(localIP, "2377")
			if netutil.PublicIP(localIP) != "" {
				out.PublicAdvertiseAddr = localAddr
			} else {
				out.PrivateAdvertiseAddr = localAddr
			}
			if out.AdvertiseAddr == "" {
				out.AdvertiseAddr = localAddr
			}
		}
		if out.AdvertiseAddr != "" {
			if host, _, err := net.SplitHostPort(out.AdvertiseAddr); err == nil {
				if netutil.PublicIP(host) != "" && out.PublicAdvertiseAddr == "" {
					out.PublicAdvertiseAddr = out.AdvertiseAddr
				} else if netutil.PrivateIP(host) != "" && out.PrivateAdvertiseAddr == "" {
					out.PrivateAdvertiseAddr = out.AdvertiseAddr
				}
			}
		}

		var swarmMeta struct {
			ID                string   `json:"ID"`
			DefaultAddrPool   []string `json:"DefaultAddrPool"`
			SubnetSize        int      `json:"SubnetSize"`
			JoinTokens        struct {
				Worker  string `json:"Worker"`
				Manager string `json:"Manager"`
			} `json:"JoinTokens"`
		}
		if err := c.doJSON(ctx, http.MethodGet, "/swarm", nil, &swarmMeta); err == nil {
			if out.ClusterID == "" {
				out.ClusterID = swarmMeta.ID
			}
			if len(swarmMeta.DefaultAddrPool) > 0 {
				out.DefaultAddrPool = swarmMeta.DefaultAddrPool
			}
			if swarmMeta.SubnetSize > 0 {
				out.DefaultSubnetSize = swarmMeta.SubnetSize
			}
			out.WorkerToken = swarmMeta.JoinTokens.Worker
			out.ManagerToken = swarmMeta.JoinTokens.Manager
			out.RebuildJoinCommands()
		}

		// Inspect Swarm ingress & overlay networks so Control Plane can proactively detect
		// subnet overlaps (e.g. host LAN 10.0.2.0/24 colliding with Swarm ingress 10.0.0.0/24
		// or default 10.0.0.0/8 sequential pool) and ingress MTU mismatches.
		if includeNetworks {
			var rawNets []struct {
				Name    string            `json:"Name"`
				Driver  string            `json:"Driver"`
				Scope   string            `json:"Scope"`
				Ingress bool              `json:"Ingress"`
				Options map[string]string `json:"Options"`
				IPAM    struct {
					Config []struct {
						Subnet string `json:"Subnet"`
					} `json:"Config"`
				} `json:"IPAM"`
			}
			if err := c.doJSON(ctx, http.MethodGet, "/networks", nil, &rawNets); err == nil {
				seenIngress := map[string]bool{}
				seenOverlay := map[string]bool{}
				for _, rn := range rawNets {
					isIngress := rn.Ingress || strings.EqualFold(strings.TrimSpace(rn.Name), "ingress")
					isOverlay := strings.EqualFold(strings.TrimSpace(rn.Driver), "overlay")
					if !isIngress && !isOverlay {
						continue
					}
					if isIngress && rn.Options != nil {
						if rawMTU := strings.TrimSpace(rn.Options["com.docker.network.driver.mtu"]); rawMTU != "" {
							if v, perr := strconv.Atoi(rawMTU); perr == nil && v > 0 {
								out.IngressMTU = v
							}
						}
					}
					for _, cfg := range rn.IPAM.Config {
						sub := strings.TrimSpace(cfg.Subnet)
						if sub == "" {
							continue
						}
						if isIngress {
							if !seenIngress[sub] {
								seenIngress[sub] = true
								out.IngressSubnets = append(out.IngressSubnets, sub)
							}
						} else if !seenOverlay[sub] {
							seenOverlay[sub] = true
							out.OverlaySubnets = append(out.OverlaySubnets, sub)
						}
					}
				}
				sort.Strings(out.IngressSubnets)
				sort.Strings(out.OverlaySubnets)
			}
		}
	}

	out.LoopbackAdvertiseWarning = out.ManagerAdvertisesLoopback()
	out.NetworkMode = DetectSwarmNetworkMode(out)
	return out, nil
}

// SelfManagerAddr returns Docker's actual ManagerStatus.Addr for this node.
// Status.Addr, a generated join address, or a different manager's address
// cannot establish which endpoint this Raft member advertises.
func (info *SwarmClusterInfo) SelfManagerAddr() string {
	for _, sn := range info.SwarmNodes {
		if sn.IsSelf || (info.NodeID != "" && sn.ID == info.NodeID) {
			return strings.TrimSpace(sn.ManagerAddr)
		}
	}
	return ""
}

// ManagerAdvertisesLoopback prefers the local Raft endpoint over warnings
// inferred from /info by agents that may be running an older version.
func (info *SwarmClusterInfo) ManagerAdvertisesLoopback() bool {
	if addr := info.SelfManagerAddr(); addr != "" {
		return netutil.IsLoopbackOrUnspecified(addr)
	}
	return info.LoopbackAdvertiseWarning
}

// SwarmNodeEffectiveIP returns a Swarm node's reachable IP address, falling back to
// ManagerAddr when Docker reports Status.Addr as 0.0.0.0 or 127.0.0.1 (a known Moby/SwarmKit
// quirk on leader manager nodes, moby/moby#35437).
func SwarmNodeEffectiveIP(sn SwarmNodeInfo) string {
	if ip := netutil.ReachableIP(sn.Addr); ip != "" {
		return ip
	}
	if ma := strings.TrimSpace(sn.ManagerAddr); ma != "" {
		host := ma
		if h, _, err := net.SplitHostPort(ma); err == nil {
			host = h
		}
		if ip := netutil.ReachableIP(host); ip != "" {
			return ip
		}
	}
	return ""
}

func isUnspecifiedHost(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	if h, _, err := net.SplitHostPort(s); err == nil {
		s = h
	}
	s = strings.Trim(s, "[]")
	ip := net.ParseIP(s)
	return ip != nil && ip.IsUnspecified()
}

// DetectSwarmNetworkMode classifies the active Swarm cluster's actual advertised node addressing:
// "loopback" if any ready node (or self) advertises 127.0.0.1/0.0.0.0,
// "public" if all ready nodes advertise public IPs,
// "private" if all ready nodes advertise private LAN/VPC IPs, or "mixed" if both exist.
func DetectSwarmNetworkMode(info *SwarmClusterInfo) string {
	if info == nil || info.LocalNodeState != "active" {
		return ""
	}
	if info.ManagerAdvertisesLoopback() {
		return "loopback"
	}

	readyRemoteCount := 0
	hasReachableManagerAddr := false
	for _, rm := range info.RemoteManagers {
		if !netutil.IsLoopbackOrUnspecified(rm) {
			hasReachableManagerAddr = true
			break
		}
	}
	for _, sn := range info.SwarmNodes {
		st := strings.ToLower(strings.TrimSpace(sn.State))
		if !sn.IsSelf && (st == "" || st == "ready") {
			readyRemoteCount++
		}
		if sn.IsSelf && sn.ManagerAddr != "" && !netutil.IsLoopbackOrUnspecified(sn.ManagerAddr) {
			hasReachableManagerAddr = true
		}
	}

	canFallbackManagerAddr := func(raw, mgrAddr string) string {
		if ip := netutil.ReachableIP(raw); ip != "" {
			return ip
		}
		if mgrAddr != "" && !netutil.IsLoopbackOrUnspecified(mgrAddr) {
			if isUnspecifiedHost(raw) || readyRemoteCount > 0 {
				if h, _, err := net.SplitHostPort(strings.TrimSpace(mgrAddr)); err == nil {
					return netutil.ReachableIP(h)
				}
				return netutil.ReachableIP(mgrAddr)
			}
		}
		return ""
	}

	if info.NodeAddr != "" && netutil.IsLoopbackOrUnspecified(info.NodeAddr) {
		if !hasReachableManagerAddr || (!isUnspecifiedHost(info.NodeAddr) && readyRemoteCount == 0) {
			return "loopback"
		}
	}

	var pubCount, privCount int
	checkAddr := func(raw string) bool {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return false
		}
		if host, _, err := net.SplitHostPort(raw); err == nil {
			raw = host
		}
		if netutil.IsLoopbackOrUnspecified(raw) {
			return true
		}
		if netutil.PublicIP(raw) != "" {
			pubCount++
		} else if netutil.PrivateIP(raw) != "" {
			privCount++
		}
		return false
	}

	if len(info.SwarmNodes) > 0 {
		for _, sn := range info.SwarmNodes {
			st := strings.ToLower(strings.TrimSpace(sn.State))
			if st != "" && st != "ready" {
				continue
			}
			addr := sn.Addr
			if sn.IsSelf || sn.Role == "manager" {
				if eff := canFallbackManagerAddr(sn.Addr, sn.ManagerAddr); eff != "" {
					addr = eff
				}
			}
			if checkAddr(addr) {
				return "loopback"
			}
		}
	} else if info.NodeAddr != "" {
		if checkAddr(info.NodeAddr) {
			return "loopback"
		}
	}

	switch {
	case pubCount > 0 && privCount == 0:
		return "public"
	case privCount > 0 && pubCount == 0:
		return "private"
	case pubCount > 0 && privCount > 0:
		return "mixed"
	default:
		return ""
	}
}

// RebuildJoinCommands regenerates join_worker_cmd and join_manager_cmd from AdvertiseAddr and tokens.
func (info *SwarmClusterInfo) RebuildJoinCommands() {
	if info == nil {
		return
	}
	addr := strings.TrimSpace(info.AdvertiseAddr)
	if addr == "" || netutil.IsLoopbackOrUnspecified(addr) {
		addr = "<MANAGER-IP>:2377"
	}
	if info.WorkerToken != "" {
		info.JoinWorkerCmd = fmt.Sprintf("docker swarm join --token %s %s", info.WorkerToken, addr)
	}
	if info.ManagerToken != "" {
		info.JoinManagerCmd = fmt.Sprintf("docker swarm join --token %s %s", info.ManagerToken, addr)
	}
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
// When forceNewCluster is true, Docker rebuilds the single-node Raft quorum in place
// with the new advertise address while preserving existing Swarm services, networks, and configs.
func (c *Client) InitSwarm(ctx context.Context, advertiseAddr, listenAddr string) error {
	return c.InitSwarmWithOptions(ctx, advertiseAddr, listenAddr, false)
}

// InitSwarmWithOptions initializes or force-rebuilds a Docker Swarm cluster on this host.
func (c *Client) InitSwarmWithOptions(ctx context.Context, advertiseAddr, listenAddr string, forceNewCluster bool) error {
	return c.InitSwarmWithDataPath(ctx, advertiseAddr, listenAddr, "", forceNewCluster)
}

// InitSwarmWithDataPath initializes or force-rebuilds a Docker Swarm cluster with an optional explicit DataPathAddr
// (e.g. a WireGuard interface IPv4 address so VXLAN overlay traffic stays pinned to the tunnel NIC).
func (c *Client) InitSwarmWithDataPath(ctx context.Context, advertiseAddr, listenAddr, dataPathAddr string, forceNewCluster bool) error {
	listenAddr = strings.TrimSpace(listenAddr)
	if listenAddr == "" {
		listenAddr = "0.0.0.0:2377"
	}
	payload := map[string]any{
		"ListenAddr": listenAddr,
	}
	if forceNewCluster {
		payload["ForceNewCluster"] = true
	}
	adv := strings.TrimSpace(advertiseAddr)
	if adv == "" {
		adv = netutil.DetectLocalIP()
	}
	if adv != "" {
		payload["AdvertiseAddr"] = adv
	}
	if dp := strings.TrimSpace(dataPathAddr); dp != "" {
		payload["DataPathAddr"] = dp
	}
	// On fresh Swarm initialization, avoid Docker's default 10.0.0.0/8 address pool when the
	// host's local LAN IP sits in 10.0.0.0/16 (e.g. 10.0.2.0/24 on VirtualBox/Oracle/cloud VPCs),
	// which otherwise collides immediately with ingress (10.0.0.0/24) and early overlays (10.0.1-2.0/24).
	if !forceNewCluster {
		if pool := chooseNonOverlappingSwarmAddrPool(adv, dataPathAddr); len(pool) > 0 {
			payload["DefaultAddrPool"] = pool
			payload["SubnetSize"] = 24
		}
	}
	return c.doJSON(ctx, http.MethodPost, "/swarm/init", payload, nil)
}

func chooseNonOverlappingSwarmAddrPool(addrs ...string) []string {
	lowTen := netip.MustParsePrefix("10.0.0.0/16")
	needsCustom := false
	checkIP := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		if h, _, err := net.SplitHostPort(raw); err == nil {
			raw = h
		}
		if ip, err := netip.ParseAddr(strings.Trim(raw, "[]")); err == nil && ip.Is4() && lowTen.Contains(ip) {
			needsCustom = true
		}
	}
	for _, a := range addrs {
		checkIP(a)
	}
	checkIP(netutil.DetectLocalIP())
	if ifaces, err := net.Interfaces(); err == nil {
		for _, iface := range ifaces {
			if iface.Flags&net.FlagLoopback != 0 {
				continue
			}
			if list, err := iface.Addrs(); err == nil {
				for _, a := range list {
					if ipNet, ok := a.(*net.IPNet); ok && ipNet.IP != nil {
						checkIP(ipNet.IP.String())
					}
				}
			}
		}
	}
	if !needsCustom {
		return nil
	}
	return []string{"10.208.0.0/12"}
}

// JoinSwarm joins this host to an existing Docker Swarm cluster.
func (c *Client) JoinSwarm(ctx context.Context, remoteAddrs []string, joinToken, advertiseAddr, listenAddr string) error {
	return c.JoinSwarmWithDataPath(ctx, remoteAddrs, joinToken, advertiseAddr, listenAddr, "")
}

// JoinSwarmWithDataPath joins this host to an existing Docker Swarm cluster with an optional explicit DataPathAddr.
func (c *Client) JoinSwarmWithDataPath(ctx context.Context, remoteAddrs []string, joinToken, advertiseAddr, listenAddr, dataPathAddr string) error {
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
	if dp := strings.TrimSpace(dataPathAddr); dp != "" {
		payload["DataPathAddr"] = dp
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
	case RepairManagerAction:
		return e.client.repairManagerAddress(ctx, req)
	case "init":
		return e.client.InitSwarmWithDataPath(ctx, req.AdvertiseAddr, req.ListenAddr, req.DataPathAddr, req.ForceNewCluster)
	case "join":
		return e.client.JoinSwarmWithDataPath(ctx, req.RemoteAddrs, req.JoinToken, req.AdvertiseAddr, req.ListenAddr, req.DataPathAddr)
	case "rejoin":
		if err := e.client.LeaveSwarm(ctx, true); err != nil && !strings.Contains(strings.ToLower(err.Error()), "not part of a swarm") {
			return fmt.Errorf("leave previous swarm: %w", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(600 * time.Millisecond):
		}
		return e.client.JoinSwarmWithDataPath(ctx, req.RemoteAddrs, req.JoinToken, req.AdvertiseAddr, req.ListenAddr, req.DataPathAddr)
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

// SwarmNodeAgentSpec configures the automatic Swarm global-mode telemetry/migration agent
// deployed across non-manager/unmanaged member nodes in a multi-node Docker Swarm cluster.
type SwarmNodeAgentSpec struct {
	ServiceName    string        `json:"service_name,omitempty"`
	Image          string        `json:"image"`
	TargetVersion  string        `json:"target_version,omitempty"`
	ForceUpdate    bool          `json:"force_update,omitempty"`
	ServerURL      string        `json:"server_url"`
	Token          string        `json:"token"`
	ClusterNodeID  string        `json:"cluster_node_id"`
	ExcludeNodeIDs []string      `json:"exclude_node_ids,omitempty"`
	EdgeUpstreams  []string      `json:"edge_upstreams,omitempty"`
	EdgeHTTPPort   int           `json:"edge_http_port,omitempty"`
	EdgeHTTPSPort  int           `json:"edge_https_port,omitempty"`
	RegistryAuth   *RegistryAuth `json:"registry_auth,omitempty"`
}

const DefaultSwarmNodeAgentServiceName = "tinypass-node-agent"

func swarmAgentConfigHash(spec SwarmNodeAgentSpec, constraints []string) string {
	h := sha256.New()
	_, _ = h.Write([]byte(strings.TrimSpace(spec.Image)))
	_, _ = h.Write([]byte("|"))
	_, _ = h.Write([]byte(strings.TrimSpace(spec.TargetVersion)))
	_, _ = h.Write([]byte("|"))
	_, _ = h.Write([]byte(strings.TrimSpace(spec.ServerURL)))
	_, _ = h.Write([]byte("|"))
	_, _ = h.Write([]byte(strings.TrimSpace(spec.Token)))
	_, _ = h.Write([]byte("|"))
	_, _ = h.Write([]byte(strings.TrimSpace(spec.ClusterNodeID)))
	_, _ = h.Write([]byte("|"))
	_, _ = h.Write([]byte(strings.Join(constraints, ",")))
	_, _ = h.Write([]byte("|"))
	_, _ = h.Write([]byte(strings.Join(spec.EdgeUpstreams, ",")))
	_, _ = h.Write([]byte(fmt.Sprintf("|%d:%d", spec.EdgeHTTPPort, spec.EdgeHTTPSPort)))
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// EnsureSwarmNodeAgentService idempotently deploys a Swarm global-mode lightweight tinyPass
// agent onto every Swarm cluster member node not listed in ExcludeNodeIDs.
func (c *Client) EnsureSwarmNodeAgentService(ctx context.Context, spec SwarmNodeAgentSpec) (bool, error) {
	svcName := strings.TrimSpace(spec.ServiceName)
	if svcName == "" {
		svcName = DefaultSwarmNodeAgentServiceName
	}
	spec.Image = strings.TrimSpace(spec.Image)
	spec.ServerURL = strings.TrimRight(strings.TrimSpace(spec.ServerURL), "/")
	spec.Token = strings.TrimSpace(spec.Token)
	spec.ClusterNodeID = strings.TrimSpace(spec.ClusterNodeID)
	if spec.Image == "" || spec.ServerURL == "" || spec.Token == "" || spec.ClusterNodeID == "" {
		return false, errors.New("image, server_url, token, and cluster_node_id are required")
	}

	seen := map[string]bool{}
	constraints := make([]string, 0, len(spec.ExcludeNodeIDs))
	for _, id := range spec.ExcludeNodeIDs {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		constraints = append(constraints, "node.id != "+id)
	}
	sort.Strings(constraints)
	cfgHash := swarmAgentConfigHash(spec, constraints)

	existing, inspectErr := c.InspectSwarmService(ctx, svcName)
	var nextForceUpdate uint64
	if inspectErr == nil && existing != nil {
		if tt, ok := existing.Spec["TaskTemplate"].(map[string]any); ok {
			if f, ok := tt["ForceUpdate"].(float64); ok {
				nextForceUpdate = uint64(f) + 1
			}
		}
		if nextForceUpdate == 0 {
			nextForceUpdate = 1
		}
		if !spec.ForceUpdate {
			if labels, ok := existing.Spec["Labels"].(map[string]any); ok {
				if prevHash, _ := labels["tinypass.agent_config_hash"].(string); prevHash == cfgHash {
					return false, nil
				}
			}
		}
	}

	buildPayload := func(useHostNet bool) map[string]any {
		labels := map[string]string{
			"tinypass.managed":           "true",
			"tinypass.internal":          "swarm-agent",
			"tinypass.cluster_node_id":   spec.ClusterNodeID,
			"tinypass.agent_config_hash": cfgHash,
		}
		if tv := strings.TrimSpace(spec.TargetVersion); tv != "" {
			labels["tinypass.agent_target_version"] = tv
		}
		env := []string{
			"TINYPASS_MODE=agent",
			"TINYPASS_SWARM_MEMBER=true",
			"TINYPASS_ENABLE_PROXY=false",
			"TINYPASS_DATA_DIR=/tmp/tinypass-agent",
			"TINYPASS_CLUSTER_NODE_ID=" + spec.ClusterNodeID,
			"TINYPASS_SERVER_URL=" + spec.ServerURL,
			"TINYPASS_NODE_TOKEN=" + spec.Token,
		}
		if len(spec.EdgeUpstreams) > 0 {
			env = append(env, "TINYPASS_EDGE_UPSTREAMS="+strings.Join(spec.EdgeUpstreams, ","))
		}
		if spec.EdgeHTTPPort > 0 {
			env = append(env, fmt.Sprintf("TINYPASS_HTTP_ADDR=:%d", spec.EdgeHTTPPort))
		}
		if spec.EdgeHTTPSPort > 0 {
			env = append(env, fmt.Sprintf("TINYPASS_HTTPS_ADDR=:%d", spec.EdgeHTTPSPort))
		}
		taskTemplate := map[string]any{
			"ContainerSpec": map[string]any{
				"Image":  spec.Image,
				"Env":    env,
				"Labels": labels,
				"Mounts": []SwarmServiceMount{
					{
						Type:   "bind",
						Source: "/var/run/docker.sock",
						Target: "/var/run/docker.sock",
					},
				},
			},
			"RestartPolicy": map[string]any{
				"Condition": "any",
				"Delay":     int64(5 * time.Second),
			},
			"ForceUpdate": nextForceUpdate,
		}
		if len(constraints) > 0 {
			taskTemplate["Placement"] = map[string]any{
				"Constraints": constraints,
			}
		}
		if useHostNet {
			taskTemplate["Networks"] = []map[string]any{
				{"Target": "host"},
			}
		}
		return map[string]any{
			"Name":         svcName,
			"Labels":       labels,
			"TaskTemplate": taskTemplate,
			"Mode": map[string]any{
				"Global": map[string]any{},
			},
			"UpdateConfig": map[string]any{
				"Parallelism": 2,
				"Delay":       int64(2 * time.Second),
				"Order":       "stop-first",
			},
		}
	}

	normAuth := spec.RegistryAuth.Normalized(spec.Image)
	apply := func(useHostNet bool) error {
		payload := buildPayload(useHostNet)
		if inspectErr == nil && existing != nil {
			path := fmt.Sprintf("/services/%s/update?version=%d", url.PathEscape(existing.ID), existing.Version.Index)
			if normAuth == nil {
				path += "&registryAuthFrom=spec"
			}
			return c.doSwarmJSON(ctx, http.MethodPost, path, payload, normAuth, nil)
		}
		return c.doSwarmJSON(ctx, http.MethodPost, "/services/create", payload, normAuth, nil)
	}

	if err := apply(true); err != nil {
		// Fall back to default networking if host network attachment is disallowed on the daemon.
		if err2 := apply(false); err2 != nil {
			return false, err
		}
	}
	return true, nil
}

// RemoveSwarmNodeAgentService deletes the automatic Swarm global node agent service if present.
func (c *Client) RemoveSwarmNodeAgentService(ctx context.Context, serviceName string) error {
	if strings.TrimSpace(serviceName) == "" {
		serviceName = DefaultSwarmNodeAgentServiceName
	}
	err := c.RemoveSwarmService(ctx, serviceName)
	if err != nil && isDockerNotFound(err) {
		return nil
	}
	return err
}
