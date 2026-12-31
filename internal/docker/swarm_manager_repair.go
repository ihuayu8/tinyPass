package docker

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	swarmapi "github.com/moby/swarmkit/v2/api"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
)

const (
	RepairManagerAction  = "repair_manager_addr"
	ManagerRepairCommand = "repair-local-manager"
	repairCertDir        = "/run/tinypass-manager"
)

func (c *Client) repairManagerAddress(ctx context.Context, req SwarmActionRequest) error {
	iface, err := NormalizeWireGuardInterface(req.WireGuardInterface)
	if err != nil || iface != req.WireGuardInterface {
		return errors.New("必须指定 WireGuard 网卡")
	}
	sw, err := c.inspectSwarmCluster(ctx, false)
	if err != nil {
		return err
	}
	if err := sw.CheckManagerRepair(req.SwarmClusterID, req.SwarmNodeID, req.AdvertiseAddr); err != nil {
		return err
	}
	var info struct {
		DockerRootDir string
		OSType        string
	}
	if err := c.doJSON(ctx, http.MethodGet, "/info", nil, &info); err != nil {
		return err
	}
	if info.OSType != "linux" || !path.IsAbs(info.DockerRootDir) {
		return errors.New("仅支持能够确认 Docker 数据目录的 Linux 宿主机")
	}
	settings, err := c.readSnapshotSettings(ctx, sw.ClusterID)
	if err != nil {
		return err
	}
	dir := path.Join(info.DockerRootDir, "swarm", "certificates")
	if detectRunningInContainer() {
		if err := c.runManagerRepairContainer(ctx, dir, req); err != nil {
			return err
		}
	} else if err := repairResult(repairLocalManager(ctx, dir, iface, req.AdvertiseAddr, sw.ClusterID, sw.NodeID)); err != nil {
		return err
	}
	after, err := c.inspectSwarmCluster(ctx, false)
	if err != nil {
		return err
	}
	expected := net.JoinHostPort(req.AdvertiseAddr, "2377")
	if after.NodeID != sw.NodeID || after.ClusterID != sw.ClusterID || after.Managers != 1 || after.NodeAddr != req.AdvertiseAddr ||
		!after.ControlAvailable || after.SelfManagerAddr() != expected {
		return fmt.Errorf("修复后 Manager 身份或地址校验失败，ManagerStatus.Addr 为 %s，期望 %s", after.SelfManagerAddr(), expected)
	}
	return c.snapshotManagerAddress(ctx, settings)
}

// SwarmKit skips replaying ConfChangeUpdateNode for its own Raft ID. Until
// a new snapshot includes the changed membership, a restart can revive the
// original endpoint. Use Docker's versioned swarm update API, never edit WAL.
type swarmSnapshotSettings struct {
	ID       string
	Version  struct{ Index uint64 }
	Spec     map[string]json.RawMessage
	interval uint64
}

func (c *Client) readSnapshotSettings(ctx context.Context, clusterID string) (*swarmSnapshotSettings, error) {
	var sw swarmSnapshotSettings
	if err := c.doJSON(ctx, http.MethodGet, "/swarm", nil, &sw); err != nil {
		return nil, err
	}
	var raft struct{ SnapshotInterval uint64 }
	if sw.ID != clusterID || sw.Version.Index == 0 || json.Unmarshal(sw.Spec["Raft"], &raft) != nil || raft.SnapshotInterval == 0 {
		return nil, errors.New("无法确认当前集群的 Raft 快照设置")
	}
	sw.interval = raft.SnapshotInterval
	return &sw, nil
}

func (c *Client) setSnapshotInterval(ctx context.Context, sw *swarmSnapshotSettings, interval uint64) error {
	var raft map[string]json.RawMessage
	if err := json.Unmarshal(sw.Spec["Raft"], &raft); err != nil {
		return err
	}
	raft["SnapshotInterval"] = json.RawMessage(strconv.FormatUint(interval, 10))
	raw, err := json.Marshal(raft)
	if err != nil {
		return err
	}
	sw.Spec["Raft"] = raw
	path := fmt.Sprintf("/swarm/update?version=%d", sw.Version.Index)
	return c.doJSON(ctx, http.MethodPost, path, sw.Spec, nil)
}

func (c *Client) snapshotManagerAddress(ctx context.Context, before *swarmSnapshotSettings) error {
	if before.interval == 1 {
		return nil
	}
	// A second committed update, restoring the original interval, triggers
	// the snapshot. Always reconcile even if the first response was lost.
	changeErr := c.setSnapshotInterval(ctx, before, 1)
	restoreCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var lastErr error
	observed := false
	for attempt := 0; attempt < 4; attempt++ {
		if attempt > 0 {
			select {
			case <-restoreCtx.Done():
				return fmt.Errorf("请立即核对 Raft 快照间隔并恢复为 %d: %w", before.interval, restoreCtx.Err())
			case <-time.After(250 * time.Millisecond):
			}
		}
		current, err := c.readSnapshotSettings(restoreCtx, before.ID)
		if err != nil {
			lastErr = err
			continue
		}
		switch current.interval {
		case before.interval:
			if changeErr != nil {
				return fmt.Errorf("Manager 地址已更新，但未确认触发快照: %w", changeErr)
			}
			if !observed {
				return errors.New("未观察到快照间隔生效，无法确认新地址在 Docker 重启后仍然有效")
			}
			return nil
		case 1:
			// Use the latest spec and version to preserve concurrent changes.
			observed = true
			changeErr = nil
			lastErr = c.setSnapshotInterval(restoreCtx, current, before.interval)
		default:
			return fmt.Errorf("快照间隔被其他操作改为 %d，未覆盖该变更，原值为 %d", current.interval, before.interval)
		}
	}
	return fmt.Errorf("未确认 Raft 快照间隔已恢复为 %d，请立即核对 Docker Swarm 配置 (%v)", before.interval, lastErr)
}

// Never pull an image or use a mutable tag for a container handling the
// manager's identity. Bind mounts fail if a file is absent, unlike -v.
func (c *Client) runManagerRepairContainer(ctx context.Context, dir string, req SwarmActionRequest) error {
	self, err := c.InspectSelfContainer(ctx)
	if err != nil || self == nil || !regexp.MustCompile(`^sha256:[a-f0-9]{64}$`).MatchString(self.Image) || !isOwnContainerID(self.ID) {
		return errors.New("无法确认本机 tinyPass 镜像 ID，已停止修复")
	}
	var mounts []map[string]any
	for _, name := range []string{"swarm-node.crt", "swarm-node.key", "swarm-root-ca.crt"} {
		mounts = append(mounts, map[string]any{
			"Type": "bind", "Source": path.Join(dir, name),
			"Target": path.Join(repairCertDir, name), "ReadOnly": true,
		})
	}
	body := map[string]any{
		"Image": self.Image, "Entrypoint": []string{"/usr/local/bin/tinypass"},
		"Cmd":         []string{ManagerRepairCommand, req.WireGuardInterface, req.AdvertiseAddr, req.SwarmClusterID, req.SwarmNodeID},
		"Healthcheck": map[string]any{"Test": []string{"NONE"}},
		"HostConfig": map[string]any{
			"Mounts": mounts, "NetworkMode": "host", "ReadonlyRootfs": true,
			"CapDrop": []string{"ALL"}, "SecurityOpt": []string{"no-new-privileges:true"},
			"LogConfig": map[string]string{"Type": "none"},
		},
	}
	var created struct{ ID string }
	if err := c.doJSON(ctx, http.MethodPost, "/containers/create", body, &created); err != nil {
		return fmt.Errorf("创建本机修复容器失败: %w", err)
	}
	if created.ID == "" {
		return errors.New("Docker 未返回修复容器 ID")
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = c.doJSON(cleanup, http.MethodDelete, "/containers/"+created.ID+"?force=true&v=true", nil, nil)
	}()
	if err := c.StartContainer(ctx, created.ID); err != nil {
		return err
	}
	code, err := c.WaitContainer(ctx, created.ID)
	if err != nil {
		return err
	}
	return repairResult(code)
}

// A custom hostname can also resolve to another container name through the
// Engine API. Require the Docker ID from the local process before mounting TLS.
func isOwnContainerID(id string) bool {
	if !regexp.MustCompile(`^[a-f0-9]{64}$`).MatchString(id) {
		return false
	}
	if name, err := detectHostname(); err == nil && (name == id[:12] || name == id) {
		return true
	}
	for _, p := range []string{"/proc/self/mountinfo", "/proc/self/cgroup"} {
		raw, err := readProcFile(p)
		if err == nil {
			if match := hexContainerID.FindSubmatch(raw); len(match) == 2 && string(match[1]) == id {
				return true
			}
		}
	}
	return false
}

// CheckManagerRepair binds the operation to one existing, healthy Raft member.
// A change in leadership, membership or the local address invalidates the plan.
func (sw *SwarmClusterInfo) CheckManagerRepair(clusterID, nodeID, target string) error {
	if sw == nil || clusterID == "" || nodeID == "" || sw.ClusterID != clusterID || sw.NodeID != nodeID ||
		sw.LocalNodeState != "active" || !sw.ControlAvailable || sw.Managers != 1 {
		return errors.New("仅支持当前集群的单 Manager，无法确认集群或节点身份")
	}
	ip, err := netip.ParseAddr(target)
	if err != nil || !ip.Is4() || !ip.IsPrivate() || sw.NodeAddr != target {
		return fmt.Errorf("Docker NodeAddr (%s) 尚未绑定到目标 WireGuard 私网地址 %s", sw.NodeAddr, target)
	}
	found := false
	for _, n := range sw.SwarmNodes {
		if n.ID != nodeID {
			if n.Role != "worker" || n.ManagerAddr != "" || n.IsSelf || n.Leader {
				return errors.New("检测到其他 Manager 或角色变更，已停止修复")
			}
			continue
		}
		if found || !n.IsSelf || n.Role != "manager" || !n.Leader || n.Reachability != "reachable" ||
			n.State != "ready" || n.Addr != target {
			return errors.New("本机必须是已在目标 WireGuard 地址就绪的唯一 Leader")
		}
		found = true
		addr, err := netip.ParseAddrPort(n.ManagerAddr)
		if err != nil || addr.Port() != 2377 || !(addr.Addr().IsLoopback() || addr.Addr().IsUnspecified()) {
			return fmt.Errorf("ManagerStatus.Addr (%s) 已变化，停止修复", n.ManagerAddr)
		}
	}
	if !found {
		return errors.New("Docker 未返回本机 Manager")
	}
	return nil
}

// Exit codes are the only result that crosses the helper boundary. Never copy
// certificate material, RPC responses or arbitrary container logs to the panel.
const (
	repairInterfaceError = 10 + iota
	repairIdentityError
	repairRPCError
	repairMembershipError
)

func repairResult(code int) error {
	switch code {
	case 0:
		return nil
	case repairInterfaceError:
		return errors.New("宿主机 WireGuard 网卡未启用或未绑定目标地址")
	case repairIdentityError:
		return errors.New("本机 Manager 证书不可用、身份不匹配或密钥已加密，无法执行原地修复")
	case repairRPCError:
		return errors.New("本机 SwarmKit 地址更新未确认，请检查目标 2377 监听、证书与 Docker 版本")
	case repairMembershipError:
		return errors.New("SwarmKit 返回的成员或地址不符合预期，请检查当前集群状态")
	default:
		return fmt.Errorf("本机 Manager 修复进程异常退出 (%d)", code)
	}
}

func localInterfaceHasIP(name, target string) bool {
	iface, err := net.InterfaceByName(name)
	if err != nil || iface.Flags&net.FlagUp == 0 {
		return false
	}
	addrs, err := iface.Addrs()
	if err != nil {
		return false
	}
	for _, addr := range addrs {
		if p, err := netip.ParsePrefix(addr.String()); err == nil && p.Addr().String() == target {
			return true
		}
	}
	return false
}

// RunManagerRepairHelper runs in a short-lived container with only this
// manager's three TLS files mounted read-only, without the Docker socket.
func RunManagerRepairHelper(args []string) int {
	if len(args) != 4 {
		return repairInterfaceError
	}
	return repairLocalManager(context.Background(), repairCertDir, args[0], args[1], args[2], args[3])
}

func repairLocalManager(ctx context.Context, dir, iface, ip, clusterID, nodeID string) int {
	addr, err := netip.ParseAddr(ip)
	if err != nil || !addr.Is4() || !addr.IsPrivate() || !localInterfaceHasIP(iface, ip) {
		return repairInterfaceError
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return updateLocalRaftAddress(ctx, dir, net.JoinHostPort(ip, "2377"), clusterID, nodeID)
}

// SwarmKit RaftMembership.Join authenticates the NodeID using mutual TLS.
// For an existing NodeID the leader updates its address using the same RaftID.
// Pin the server certificate to the local member as well as verifying the CA.
func updateLocalRaftAddress(ctx context.Context, dir, endpoint, clusterID, nodeID string) int {
	cert, err := tls.LoadX509KeyPair(filepath.Join(dir, "swarm-node.crt"), filepath.Join(dir, "swarm-node.key"))
	if err != nil || clusterID == "" || nodeID == "" {
		return repairIdentityError
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil || leaf.Subject.CommonName != nodeID ||
		len(leaf.Subject.Organization) != 1 || leaf.Subject.Organization[0] != clusterID ||
		len(leaf.Subject.OrganizationalUnit) != 1 || leaf.Subject.OrganizationalUnit[0] != "swarm-manager" {
		return repairIdentityError
	}
	roots := x509.NewCertPool()
	ca, err := os.ReadFile(filepath.Join(dir, "swarm-root-ca.crt"))
	if err != nil || !roots.AppendCertsFromPEM(ca) {
		return repairIdentityError
	}
	config := &tls.Config{
		MinVersion: tls.VersionTLS12, ServerName: "swarm-manager",
		RootCAs: roots, Certificates: []tls.Certificate{cert},
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 || !leaf.Equal(cs.PeerCertificates[0]) {
				return errors.New("unexpected remote manager")
			}
			return nil
		},
	}
	conn, err := grpc.NewClient("passthrough:///"+endpoint, grpc.WithTransportCredentials(credentials.NewTLS(config)),
		grpc.WithNoProxy(), grpc.WithDisableRetry())
	if err != nil {
		return repairRPCError
	}
	defer conn.Close()
	result, err := swarmapi.NewRaftMembershipClient(conn).Join(ctx, &swarmapi.JoinRequest{Addr: endpoint})
	if err != nil {
		return repairRPCError
	}
	if result.RaftID == 0 || len(result.Members) != 1 || result.Members[0] == nil ||
		result.Members[0].RaftID != result.RaftID || result.Members[0].NodeID != nodeID || result.Members[0].Addr != endpoint {
		return repairMembershipError
	}
	return 0
}
