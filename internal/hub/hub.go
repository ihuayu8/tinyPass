package hub

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/tinypass/tinypass/internal/crypto"
	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/netutil"
	"github.com/tinypass/tinypass/internal/store"
)

// MetricsIngester receives telemetry batches and real-time Docker anomaly events from nodes.
type MetricsIngester interface {
	IngestNodeBatch(nodeID string, batch MetricsBatchPayload)
	HandleContainerEvent(nodeID string, evt docker.ContainerEvent)
}

// LocalProxyUpdater updates the local control-plane reverse proxy routes.
type LocalProxyUpdater interface {
	UpdateRoutes(routes []ProxyRouteSpec)
}

// TerminalBridge abstracts a live PTY stream whether local or tunneled over a remote Agent WSS.
type TerminalBridge interface {
	WriteInput(data []byte) error
	Resize(ctx context.Context, rows, cols int) error
	Output() <-chan []byte
	Done() <-chan struct{}
	Close() error
}

// AgentUnsupportedCommandError reports that a connected remote Agent does not
// support the requested RPC command (typically because it runs an older build).
type AgentUnsupportedCommandError struct {
	NodeID        string
	NodeName      string
	Command       string
	AgentVersion  string
	CanSelfUpdate bool
}

func (e *AgentUnsupportedCommandError) Error() string {
	node := e.NodeName
	if node == "" {
		node = e.NodeID
	}
	ver := ""
	if e.AgentVersion != "" {
		ver = " (v" + e.AgentVersion + ")"
	}
	if e.CanSelfUpdate {
		return fmt.Sprintf("远程节点 %s 的 Agent%s 版本过旧，不支持%s，请先更新该节点的 Agent", node, ver, commandDisplayName(e.Command))
	}
	return fmt.Sprintf("远程节点 %s 的 Agent%s 版本过旧，不支持%s，请在目标服务器拉取最新镜像并重建 tinypass-agent 容器", node, ver, commandDisplayName(e.Command))
}

func commandDisplayName(cmd string) string {
	switch cmd {
	case MsgDiscoverApps:
		return "应用迁移扫描"
	case MsgStopAppSource:
		return "迁移时仅停止原应用"
	case MsgRemoveAppSource:
		return "应用迁移清理"
	case MsgSwarmInspect:
		return "Swarm 集群查询"
	case MsgSwarmAction:
		return "Swarm 节点管理"
	case MsgEnsureSwarmAgent:
		return "Swarm 节点 Agent 同步"
	case MsgRetryTLS:
		return "HTTPS 证书重试签发"
	case MsgUpdateAgent:
		return "在线自更新"
	default:
		return cmd
	}
}

var (
	preSelfUpdateSHAs = []string{"f269226", "3f9417f", "0e95a9c", "86f2c70", "3f4226d", "af60f56", "7334855"}
	preMigrationSHAs  = []string{"f269226", "3f9417f", "0e95a9c", "86f2c70", "3f4226d", "af60f56", "7334855", "d2d935c"}
	preSwarmMgmtSHAs  = []string{"f269226", "3f9417f", "0e95a9c", "86f2c70", "3f4226d", "af60f56", "7334855", "d2d935c", "4d977f7"}
)

func versionMatchesLegacyBuild(ver string, shas []string) bool {
	v := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ver), "v"))
	if v == "" {
		return false
	}
	for _, sha := range shas {
		if strings.HasSuffix(v, "-"+sha) || v == sha {
			return true
		}
	}
	// Release builds 0.2.x - 0.4.x predated remote self-update and app migration.
	// Keep 0.1.0 unrestricted because it is the default ldflags-less dev build version.
	return strings.HasPrefix(v, "0.2.") || strings.HasPrefix(v, "0.3.") || strings.HasPrefix(v, "0.4.")
}

func knownPreCommandVersion(agentVersion, cmd string) bool {
	switch cmd {
	case MsgUpdateAgent:
		return versionMatchesLegacyBuild(agentVersion, preSelfUpdateSHAs)
	case MsgDiscoverApps, MsgRemoveAppSource:
		return versionMatchesLegacyBuild(agentVersion, preMigrationSHAs)
	case MsgSwarmInspect, MsgSwarmAction:
		return versionMatchesLegacyBuild(agentVersion, preSwarmMgmtSHAs)
	default:
		return false
	}
}

type agentConn struct {
	nodeID        string
	nodeName      string
	peerIP        string
	isSwarmMember bool
	clusterNodeID string
	swarmNodeID   string
	conn          *websocket.Conn
	sendMu        sync.Mutex
	logStreams    sync.Map // request ID -> *logSubscription, scoped to this Agent connection

	closed    chan struct{}
	closeOnce sync.Once

	metaMu          sync.RWMutex
	agentVersion    string
	serverURL       string
	versionKnown    bool
	hasCapabilities bool
	capabilities    map[string]bool
}

// SwarmMemberSnapshot holds live runtime metadata for an automatically connected Swarm member agent.
type SwarmMemberSnapshot struct {
	MemberKey       string               `json:"member_key"`
	ClusterNodeID   string               `json:"cluster_node_id"`
	SwarmNodeID     string               `json:"swarm_node_id"`
	Hostname        string               `json:"hostname"`
	HostIP          string               `json:"host_ip"`
	PublicIP        string               `json:"public_ip"`
	AgentVersion    string               `json:"agent_version"`
	DockerAvailable bool                 `json:"docker_available"`
	SystemInfo      store.NodeSystemInfo `json:"system_info"`
	Online          bool                 `json:"online"`
	LastSeenAt      int64                `json:"last_seen_at"`
}

// SwarmMemberKey builds the URL-safe telemetry and RPC identifier for a Swarm cluster member node.
func SwarmMemberKey(clusterNodeID, swarmNodeID string) string {
	return "swarm__" + strings.TrimSpace(clusterNodeID) + "__" + strings.TrimSpace(swarmNodeID)
}

// ParseSwarmMemberKey parses a member key generated by SwarmMemberKey.
func ParseSwarmMemberKey(id string) (clusterNodeID, swarmNodeID string, ok bool) {
	if !strings.HasPrefix(id, "swarm__") {
		return "", "", false
	}
	rest := strings.TrimPrefix(id, "swarm__")
	parts := strings.SplitN(rest, "__", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	return parts[0], parts[1], true
}

func newAgentConn(nodeID, nodeName, fallbackVersion string, conn *websocket.Conn, headers http.Header) *agentConn {
	ac := &agentConn{
		nodeID:       nodeID,
		nodeName:     nodeName,
		conn:         conn,
		closed:       make(chan struct{}),
		agentVersion: strings.TrimSpace(fallbackVersion),
	}
	if hdrVer := strings.TrimSpace(headers.Get(HeaderAgentVersion)); hdrVer != "" {
		ac.agentVersion = hdrVer
		ac.versionKnown = true
	}
	if hdrCaps := strings.TrimSpace(headers.Get(HeaderAgentCapabilities)); hdrCaps != "" {
		caps := make(map[string]bool)
		for _, item := range strings.Split(hdrCaps, ",") {
			if c := strings.TrimSpace(item); c != "" {
				caps[c] = true
			}
		}
		if len(caps) > 0 {
			ac.capabilities = caps
			ac.hasCapabilities = true
		}
	}
	return ac
}

func (a *agentConn) displayName() string {
	if a.nodeName != "" {
		return a.nodeName
	}
	return a.nodeID
}

func (a *agentConn) markClosed() {
	a.closeOnce.Do(func() { close(a.closed) })
}

func (a *agentConn) updateHeartbeat(agentVersion, serverURL string, capabilities []string) {
	a.metaMu.Lock()
	defer a.metaMu.Unlock()
	if v := strings.TrimSpace(agentVersion); v != "" {
		a.agentVersion = v
		a.versionKnown = true
	}
	if u := strings.TrimRight(strings.TrimSpace(serverURL), "/"); u != "" {
		a.serverURL = u
	}
	if len(capabilities) > 0 {
		caps := make(map[string]bool, len(capabilities))
		for _, c := range capabilities {
			if c = strings.TrimSpace(c); c != "" {
				caps[c] = true
			}
		}
		if len(caps) > 0 {
			a.capabilities = caps
			a.hasCapabilities = true
		}
	}
}

func (a *agentConn) advertisesCapabilities() bool {
	a.metaMu.RLock()
	defer a.metaMu.RUnlock()
	return a.hasCapabilities
}

func (a *agentConn) unsupportedErr(cmd string) *AgentUnsupportedCommandError {
	a.metaMu.RLock()
	ver := a.agentVersion
	hasCaps := a.hasCapabilities
	caps := a.capabilities
	a.metaMu.RUnlock()

	canSelfUpdate := false
	if cmd != MsgUpdateAgent {
		if hasCaps {
			canSelfUpdate = caps[MsgUpdateAgent]
		} else {
			canSelfUpdate = !knownPreCommandVersion(ver, MsgUpdateAgent)
		}
	}
	return &AgentUnsupportedCommandError{
		NodeID:        a.nodeID,
		NodeName:      a.nodeName,
		Command:       cmd,
		AgentVersion:  ver,
		CanSelfUpdate: canSelfUpdate,
	}
}

func (a *agentConn) checkCommandSupport(cmd string) error {
	a.metaMu.RLock()
	hasCaps := a.hasCapabilities
	supported := a.capabilities[cmd]
	verKnown := a.versionKnown
	ver := a.agentVersion
	a.metaMu.RUnlock()

	if hasCaps {
		if !supported {
			return a.unsupportedErr(cmd)
		}
		return nil
	}
	// Stop-only migration was introduced after capability negotiation. Never
	// fall back to remove_app_source on an Agent that cannot confirm support.
	if cmd == MsgDeployServiceWithBuildSecrets || cmd == MsgDeployComposeRollback || cmd == MsgStopAppSource || cmd == MsgNetworkDiagnostics || cmd == MsgStorageStatus || cmd == MsgPinStorageNode || (verKnown && knownPreCommandVersion(ver, cmd)) {
		return a.unsupportedErr(cmd)
	}
	return nil
}

func (a *agentConn) send(ctx context.Context, env Envelope) error {
	raw, err := json.Marshal(env)
	if err != nil {
		return err
	}
	a.sendMu.Lock()
	defer a.sendMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	// Cancelling an in-flight WebSocket write closes the shared Agent connection.
	// Finish this frame even if the user has already switched tasks or tabs.
	switch env.Type {
	case MsgFollowLogs, MsgStopLogs, MsgFetchLogs, MsgListTasks, MsgSwarmInspect, MsgNetworkDiagnostics, MsgStorageStatus:
		ctx = context.WithoutCancel(ctx)
	}
	wCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return a.conn.Write(wCtx, websocket.MessageText, raw)
}

// Hub orchestrates both the local in-process node and connected remote Agent nodes.
type Hub struct {
	store       *store.Store
	localNodeID string
	localExec   *docker.Executor
	localProxy  LocalProxyUpdater
	ingester    MetricsIngester
	logger      *slog.Logger

	mu                     sync.RWMutex
	agents                 map[string]*agentConn
	swarmMembers           map[string]*SwarmMemberSnapshot
	pending                map[string]chan CommandResultPayload
	logSink                map[string]func(string)
	phaseSink              map[string]*deploymentPhaseSink
	terminals              map[string]*remoteTerminalBridge
	onSwarmMemberConnected func(clusterNodeID, memberKey string)
}

func isNilLocalProxy(p LocalProxyUpdater) bool {
	if p == nil {
		return true
	}
	v := reflect.ValueOf(p)
	switch v.Kind() {
	case reflect.Ptr, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func:
		return v.IsNil()
	default:
		return false
	}
}

func New(st *store.Store, localNodeID string, localExec *docker.Executor, localProxy LocalProxyUpdater, logger *slog.Logger) *Hub {
	if isNilLocalProxy(localProxy) {
		localProxy = nil
	}
	return &Hub{
		store:        st,
		localNodeID:  localNodeID,
		localExec:    localExec,
		localProxy:   localProxy,
		logger:       logger,
		agents:       make(map[string]*agentConn),
		swarmMembers: make(map[string]*SwarmMemberSnapshot),
		pending:      make(map[string]chan CommandResultPayload),
		logSink:      make(map[string]func(string)),
		phaseSink:    make(map[string]*deploymentPhaseSink),
		terminals:    make(map[string]*remoteTerminalBridge),
	}
}

func (h *Hub) SetMetricsIngester(ing MetricsIngester) {
	h.ingester = ing
}

// SetOnSwarmMemberConnected registers a callback invoked asynchronously when a Swarm member agent connects.
func (h *Hub) SetOnSwarmMemberConnected(fn func(clusterNodeID, memberKey string)) {
	h.mu.Lock()
	h.onSwarmMemberConnected = fn
	h.mu.Unlock()
}

// SyncSwarmEdgeIngress pushes Manager edge proxy upstream targets to all connected Swarm member agents of clusterNodeID.
func (h *Hub) SyncSwarmEdgeIngress(ctx context.Context, clusterNodeID string, upstreams []string, httpPort, httpsPort int) {
	if clusterNodeID == "" || len(upstreams) == 0 {
		return
	}
	raw, err := json.Marshal(EdgeIngressPayload{
		Upstreams: upstreams,
		HTTPPort:  httpPort,
		HTTPSPort: httpsPort,
	})
	if err != nil {
		return
	}
	h.mu.RLock()
	targets := make([]*agentConn, 0, 4)
	for _, ac := range h.agents {
		if ac.isSwarmMember && ac.clusterNodeID == clusterNodeID {
			targets = append(targets, ac)
		}
	}
	h.mu.RUnlock()
	for _, ac := range targets {
		_ = ac.send(ctx, Envelope{
			Type:    MsgSyncEdgeIngress,
			Payload: raw,
		})
	}
}

func (h *Hub) LocalNodeID() string {
	return h.localNodeID
}

func (h *Hub) IsNodeOnline(nodeID string) bool {
	if nodeID == h.localNodeID {
		return true
	}
	h.mu.RLock()
	_, ok := h.agents[nodeID]
	h.mu.RUnlock()
	return ok
}

// DisconnectNode closes any active WebSocket session for a remote node (e.g. after token rotation or deletion).
func (h *Hub) DisconnectNode(nodeID, reason string) {
	if nodeID == "" || nodeID == h.localNodeID {
		return
	}
	h.mu.RLock()
	ac, ok := h.agents[nodeID]
	h.mu.RUnlock()
	if !ok {
		return
	}
	ac.markClosed()
	_ = ac.conn.Close(websocket.StatusGoingAway, reason)
}

// PingNode measures round-trip connectivity latency in milliseconds to a local or remote node.
func (h *Hub) PingNode(ctx context.Context, nodeID string) (int64, error) {
	if nodeID == "" || nodeID == h.localNodeID {
		start := time.Now()
		if err := h.localExec.Client().Ping(ctx); err != nil {
			return 0, err
		}
		return time.Since(start).Milliseconds(), nil
	}
	h.mu.RLock()
	ac, ok := h.agents[nodeID]
	h.mu.RUnlock()
	if !ok {
		return 0, fmt.Errorf("remote node %s is offline", nodeID)
	}
	start := time.Now()
	if err := ac.conn.Ping(ctx); err != nil {
		ac.markClosed()
		_ = ac.conn.CloseNow()
		return 0, fmt.Errorf("节点无响应，已重置连接: %w", err)
	}
	return time.Since(start).Milliseconds(), nil
}

// AgentCounts returns the counts of currently connected cluster agents and Swarm member agents.
func (h *Hub) AgentCounts() (clusterAgents int, swarmMembers int) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, ac := range h.agents {
		if ac.isSwarmMember {
			swarmMembers++
		} else {
			clusterAgents++
		}
	}
	return clusterAgents, swarmMembers
}

// GetNodeServerURL returns the control-plane URL reported by a connected remote cluster Agent.
func (h *Hub) GetNodeServerURL(nodeID string) string {
	h.mu.RLock()
	ac, ok := h.agents[nodeID]
	h.mu.RUnlock()
	if !ok {
		return ""
	}
	ac.metaMu.RLock()
	defer ac.metaMu.RUnlock()
	return ac.serverURL
}

// ListSwarmMembers returns snapshots of Swarm member agents (filtered by clusterNodeID if non-empty).
func (h *Hub) ListSwarmMembers(clusterNodeID string) []SwarmMemberSnapshot {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]SwarmMemberSnapshot, 0, len(h.swarmMembers))
	for key, m := range h.swarmMembers {
		if clusterNodeID != "" && m.ClusterNodeID != clusterNodeID {
			continue
		}
		cp := *m
		_, cp.Online = h.agents[key]
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ClusterNodeID != out[j].ClusterNodeID {
			return out[i].ClusterNodeID < out[j].ClusterNodeID
		}
		return out[i].Hostname < out[j].Hostname
	})
	return out
}

// GetSwarmMember returns a single Swarm member agent snapshot by its member key.
func (h *Hub) GetSwarmMember(memberKey string) (*SwarmMemberSnapshot, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	m, ok := h.swarmMembers[memberKey]
	if !ok {
		return nil, false
	}
	cp := *m
	_, cp.Online = h.agents[memberKey]
	return &cp, true
}

// HandleAgentWS upgrades a remote Agent's WebSocket connection and runs its read loop.
func (h *Hub) HandleAgentWS(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	if token == "" {
		token = strings.TrimSpace(r.URL.Query().Get("token"))
	}
	if token == "" {
		http.Error(w, "missing agent token", http.StatusUnauthorized)
		return
	}

	if strings.EqualFold(strings.TrimSpace(r.Header.Get(HeaderAgentRole)), "swarm-member") {
		h.handleSwarmMemberWS(w, r, token)
		return
	}

	node, err := h.store.GetNodeByTokenHash(r.Context(), crypto.HashToken(token))
	if err != nil {
		http.Error(w, "invalid agent token", http.StatusUnauthorized)
		return
	}

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
	})
	if err != nil {
		h.logger.Warn("agent ws accept failed", "node", node.ID, "err", err)
		return
	}
	conn.SetReadLimit(64 * 1024 * 1024)

	ac := newAgentConn(node.ID, node.Name, node.AgentVersion, conn, r.Header)
	peer := r.RemoteAddr
	if host, _, err := net.SplitHostPort(peer); err == nil {
		peer = host
	}
	ac.peerIP = netutil.PublicIP(peer)
	h.mu.Lock()
	if prev, exists := h.agents[node.ID]; exists {
		prev.markClosed()
		_ = prev.conn.Close(websocket.StatusGoingAway, "replaced by new connection")
	}
	h.agents[node.ID] = ac
	h.mu.Unlock()

	_ = h.store.UpdateNodeStatus(context.Background(), node.ID, "online")
	h.logger.Info("remote agent connected", "node_id", node.ID, "name", node.Name)

	wsCtx, wsCancel := context.WithCancel(r.Context())
	defer wsCancel()

	go func() {
		ctx, cancel := context.WithTimeout(wsCtx, 15*time.Second)
		defer cancel()
		_ = h.SyncNodeRoutes(ctx, node.ID)
	}()

	// Periodic Ping keepalive to evict stale/half-open connections quickly.
	go func() {
		ticker := time.NewTicker(25 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-wsCtx.Done():
				return
			case <-ticker.C:
				pCtx, pCancel := context.WithTimeout(wsCtx, 10*time.Second)
				err := conn.Ping(pCtx)
				pCancel()
				if err != nil {
					h.logger.Warn("remote agent ping failed, closing stale connection", "node_id", node.ID, "name", node.Name, "err", err)
					wsCancel()
					_ = conn.CloseNow()
					return
				}
			}
		}
	}()

	defer func() {
		wsCancel()
		ac.markClosed()
		h.mu.Lock()
		removed := false
		if cur, ok := h.agents[node.ID]; ok && cur == ac {
			delete(h.agents, node.ID)
			removed = true
		}
		h.mu.Unlock()
		_ = conn.Close(websocket.StatusNormalClosure, "")
		if removed {
			_ = h.store.UpdateNodeStatus(context.Background(), node.ID, "offline")
			h.logger.Info("remote agent disconnected", "node_id", node.ID, "name", node.Name)
		}
	}()

	for {
		_, data, err := conn.Read(wsCtx)
		if err != nil {
			return
		}
		var env Envelope
		if err := json.Unmarshal(data, &env); err != nil {
			continue
		}
		h.handleAgentMessage(ac, env)
	}
}

func (h *Hub) handleSwarmMemberWS(w http.ResponseWriter, r *http.Request, token string) {
	clusterNodeID := strings.TrimSpace(r.Header.Get(HeaderClusterNodeID))
	swarmNodeID := strings.TrimSpace(r.Header.Get(HeaderSwarmNodeID))
	hostname := strings.TrimSpace(r.Header.Get(HeaderSwarmHostname))
	if clusterNodeID == "" || swarmNodeID == "" {
		http.Error(w, "missing swarm member cluster or node id", http.StatusBadRequest)
		return
	}
	expected := strings.TrimSpace(h.store.GetSetting(r.Context(), "swarm_agent_token:"+clusterNodeID))
	if expected == "" || subtle.ConstantTimeCompare([]byte(token), []byte(expected)) != 1 {
		http.Error(w, "invalid swarm member agent token", http.StatusUnauthorized)
		return
	}
	if _, err := h.store.GetNodeByID(r.Context(), clusterNodeID); err != nil {
		http.Error(w, "cluster node not found", http.StatusUnauthorized)
		return
	}

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
	})
	if err != nil {
		h.logger.Warn("swarm member agent ws accept failed", "cluster", clusterNodeID, "swarm_node", swarmNodeID, "err", err)
		return
	}
	conn.SetReadLimit(64 * 1024 * 1024)

	memberKey := SwarmMemberKey(clusterNodeID, swarmNodeID)
	displayName := hostname
	if displayName == "" {
		displayName = swarmNodeID
	}
	ac := newAgentConn(memberKey, displayName, "", conn, r.Header)
	ac.isSwarmMember = true
	ac.clusterNodeID = clusterNodeID
	ac.swarmNodeID = swarmNodeID

	peer := r.RemoteAddr
	if host, _, err := net.SplitHostPort(peer); err == nil {
		peer = host
	}
	ac.peerIP = netutil.PublicIP(peer)

	now := time.Now().Unix()
	h.mu.Lock()
	if prev, exists := h.agents[memberKey]; exists {
		prev.markClosed()
		_ = prev.conn.Close(websocket.StatusGoingAway, "replaced by new connection")
	}
	h.agents[memberKey] = ac
	snap, ok := h.swarmMembers[memberKey]
	if !ok {
		snap = &SwarmMemberSnapshot{
			MemberKey:     memberKey,
			ClusterNodeID: clusterNodeID,
			SwarmNodeID:   swarmNodeID,
		}
		h.swarmMembers[memberKey] = snap
	}
	if hostname != "" {
		snap.Hostname = hostname
	}
	if ac.agentVersion != "" {
		snap.AgentVersion = ac.agentVersion
	}
	if ac.peerIP != "" && snap.PublicIP == "" {
		snap.PublicIP = ac.peerIP
	}
	snap.Online = true
	snap.DockerAvailable = true
	snap.LastSeenAt = now
	onConnect := h.onSwarmMemberConnected
	h.mu.Unlock()

	h.logger.Info("swarm member agent connected", "cluster_node_id", clusterNodeID, "swarm_node_id", swarmNodeID, "hostname", displayName)
	if onConnect != nil {
		go onConnect(clusterNodeID, memberKey)
	}

	wsCtx, wsCancel := context.WithCancel(r.Context())
	defer wsCancel()

	go func() {
		ticker := time.NewTicker(25 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-wsCtx.Done():
				return
			case <-ticker.C:
				pCtx, pCancel := context.WithTimeout(wsCtx, 10*time.Second)
				err := conn.Ping(pCtx)
				pCancel()
				if err != nil {
					wsCancel()
					_ = conn.CloseNow()
					return
				}
			}
		}
	}()

	defer func() {
		wsCancel()
		ac.markClosed()
		h.mu.Lock()
		if cur, ok := h.agents[memberKey]; ok && cur == ac {
			delete(h.agents, memberKey)
			if m, exists := h.swarmMembers[memberKey]; exists {
				m.Online = false
			}
		}
		h.mu.Unlock()
		_ = conn.Close(websocket.StatusNormalClosure, "")
		h.logger.Info("swarm member agent disconnected", "cluster_node_id", clusterNodeID, "swarm_node_id", swarmNodeID, "hostname", displayName)
	}()

	for {
		_, data, err := conn.Read(wsCtx)
		if err != nil {
			return
		}
		var env Envelope
		if err := json.Unmarshal(data, &env); err != nil {
			continue
		}
		h.handleAgentMessage(ac, env)
	}
}

func (h *Hub) handleAgentMessage(ac *agentConn, env Envelope) {
	nodeID := ac.nodeID
	switch env.Type {
	case MsgHeartbeat:
		var p HeartbeatPayload
		if err := json.Unmarshal(env.Payload, &p); err == nil {
			ac.updateHeartbeat(p.AgentVersion, p.ServerURL, p.Capabilities)
			// Older Agents report a container address. Prefer a public peer over it.
			if netutil.PublicIP(p.HostIP) == "" {
				p.HostIP = ac.peerIP
			}
			if ac.isSwarmMember {
				h.mu.Lock()
				if m, ok := h.swarmMembers[nodeID]; ok {
					m.AgentVersion = p.AgentVersion
					m.DockerAvailable = p.DockerAvailable
					m.SystemInfo = p.SystemInfo
					if strings.TrimSpace(p.SystemInfo.Hostname) != "" {
						m.Hostname = strings.TrimSpace(p.SystemInfo.Hostname)
					}
					if pub := netutil.PublicIP(p.SystemInfo.PublicIP); pub != "" {
						m.PublicIP = pub
					} else if pub := netutil.PublicIP(p.HostIP); pub != "" {
						m.PublicIP = pub
					}
					if m.PublicIP != "" {
						m.HostIP = m.PublicIP
					} else if priv := netutil.ReachableIP(p.SystemInfo.PrivateIP); priv != "" {
						m.HostIP = priv
					}
					m.Online = true
					m.LastSeenAt = time.Now().Unix()
				}
				h.mu.Unlock()
			} else {
				_ = h.store.UpdateNodeHeartbeat(context.Background(), nodeID, "online", p.HostIP, p.AgentVersion, p.SystemInfo, p.DockerAvailable)
			}
		}
	case MsgMetricsBatch:
		var batch MetricsBatchPayload
		if err := json.Unmarshal(env.Payload, &batch); err == nil && h.ingester != nil {
			h.ingester.IngestNodeBatch(nodeID, batch)
		}
	case MsgContainerEvent:
		var evt docker.ContainerEvent
		if err := json.Unmarshal(env.Payload, &evt); err == nil && h.ingester != nil {
			h.ingester.HandleContainerEvent(nodeID, evt)
		}
	case MsgLogBatch:
		ac.receiveLogBatch(env)
	case MsgDeployLog:
		var p DeployLogPayload
		if err := json.Unmarshal(env.Payload, &p); err == nil {
			if p.Phase != "" {
				// Typed phase events are never inferred from build output. Only the
				// exact owning Agent connection may advance this release's phase.
				h.consumeDeploymentPhase(ac, p)
			} else {
				h.mu.RLock()
				fn := h.logSink[p.DeploymentID]
				h.mu.RUnlock()
				if fn != nil {
					fn(p.Line)
				}
			}
		}
	case MsgTerminalData:
		var p TerminalDataPayload
		if err := json.Unmarshal(env.Payload, &p); err == nil {
			if raw, err := base64.StdEncoding.DecodeString(p.DataB64); err == nil {
				h.mu.RLock()
				tb := h.terminals[p.SessionID]
				h.mu.RUnlock()
				if tb != nil {
					select {
					case tb.out <- raw:
					default:
					}
				}
			}
		}
	case MsgTerminalClose:
		var p TerminalClosePayload
		if err := json.Unmarshal(env.Payload, &p); err == nil {
			h.mu.Lock()
			tb := h.terminals[p.SessionID]
			delete(h.terminals, p.SessionID)
			h.mu.Unlock()
			if tb != nil {
				tb.markClosed()
			}
		}
	case MsgCommandResult:
		var res CommandResultPayload
		if err := json.Unmarshal(env.Payload, &res); err == nil && env.RequestID != "" {
			h.mu.RLock()
			ch := h.pending[env.RequestID]
			h.mu.RUnlock()
			if ch != nil {
				select {
				case ch <- res:
				default:
				}
			}
		}
	}
}

func (h *Hub) callAgent(ctx context.Context, nodeID, msgType string, payload any) (CommandResultPayload, error) {
	h.mu.RLock()
	ac, ok := h.agents[nodeID]
	h.mu.RUnlock()
	if !ok {
		return CommandResultPayload{}, fmt.Errorf("remote node %s is offline", nodeID)
	}
	if err := ac.checkCommandSupport(msgType); err != nil {
		return CommandResultPayload{}, err
	}
	rawPayload, err := json.Marshal(payload)
	if err != nil {
		return CommandResultPayload{}, err
	}
	reqID := store.NewID()
	ch := make(chan CommandResultPayload, 1)
	h.mu.Lock()
	h.pending[reqID] = ch
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.pending, reqID)
		h.mu.Unlock()
	}()

	if err := ac.send(ctx, Envelope{
		Type:      msgType,
		RequestID: reqID,
		Payload:   rawPayload,
	}); err != nil {
		return CommandResultPayload{}, fmt.Errorf("发送指令到远程节点 %s 失败: %w", ac.displayName(), err)
	}

	waitCtx := ctx
	var waitCancel context.CancelFunc
	// Legacy agents without capability advertisement silently drop unknown commands;
	// cap the wait for fast discovery calls so the UI doesn't spin for a full minute.
	if !ac.advertisesCapabilities() && (msgType == MsgDiscoverApps || msgType == MsgStopAppSource || msgType == MsgRemoveAppSource || msgType == MsgSwarmInspect || msgType == MsgSwarmAction) {
		waitCtx, waitCancel = context.WithTimeout(ctx, 20*time.Second)
		defer waitCancel()
	}

	select {
	case res := <-ch:
		if !res.OK {
			if strings.Contains(res.Error, "does not support command") {
				return res, ac.unsupportedErr(msgType)
			}
			return res, errors.New(res.Error)
		}
		return res, nil
	case <-ac.closed:
		return CommandResultPayload{}, fmt.Errorf("远程节点 %s 在执行%s期间断开连接，请稍后重试", ac.displayName(), commandDisplayName(msgType))
	case <-waitCtx.Done():
		if errors.Is(ctx.Err(), context.Canceled) {
			return CommandResultPayload{}, context.Canceled
		}
		// Distinguish a dead/half-open WebSocket from an alive legacy agent that ignored the command.
		pingCtx, pingCancel := context.WithTimeout(context.Background(), 3*time.Second)
		pingErr := ac.conn.Ping(pingCtx)
		pingCancel()
		if pingErr != nil {
			ac.markClosed()
			_ = ac.conn.CloseNow()
			return CommandResultPayload{}, fmt.Errorf("远程节点 %s 连接无响应，已重置连接，请等待节点重连后重试", ac.displayName())
		}
		if !ac.advertisesCapabilities() && (msgType == MsgDiscoverApps || msgType == MsgStopAppSource || msgType == MsgRemoveAppSource || msgType == MsgUpdateAgent || msgType == MsgSwarmInspect || msgType == MsgSwarmAction) {
			return CommandResultPayload{}, ac.unsupportedErr(msgType)
		}
		return CommandResultPayload{}, fmt.Errorf("远程节点 %s 执行%s超时，请检查该节点 Docker 服务状态后重试", ac.displayName(), commandDisplayName(msgType))
	}
}

func (h *Hub) resolveRegistryAuthForService(ctx context.Context, svc *store.Service) *docker.RegistryAuth {
	if h.store == nil || svc == nil || svc.Type == "compose" {
		return nil
	}
	if svc.RegistryID != "" {
		if reg, err := h.store.GetRegistryByID(ctx, svc.RegistryID); err == nil && reg != nil {
			return (&docker.RegistryAuth{
				Username:      reg.Username,
				Password:      reg.Password,
				ServerAddress: reg.ServerURL,
			}).Normalized(svc.Image)
		}
	}
	if strings.TrimSpace(svc.Image) == "" || svc.SourceType == "git" {
		return nil
	}
	regs, err := h.store.ListRegistriesWithSecrets(ctx)
	if err != nil || len(regs) == 0 {
		return nil
	}
	if matched := docker.MatchRegistryForImage(svc.Image, regs); matched != nil {
		return (&docker.RegistryAuth{
			Username:      matched.Username,
			Password:      matched.Password,
			ServerAddress: matched.ServerURL,
		}).Normalized(svc.Image)
	}
	return nil
}

// DeployService runs deployment (including zero-downtime / rollback / private registry) on local or remote node.
func (h *Hub) DeployService(ctx context.Context, svc *store.Service, deploymentID string, opts docker.DeployOptions, logFn func(string)) (string, string, string, error) {
	proof, err := h.serviceStorageProof(ctx, svc)
	if err != nil {
		return "", "", "", err
	}
	opts.StorageProof = proof

	if svc.NodeID == h.localNodeID || svc.NodeID == "" {
		return h.localExec.Deploy(ctx, svc, deploymentID, opts, logFn)
	}
	if svc.Type != "compose" && !svc.SwarmConfig.IsEmpty() && !h.hasNodeCapability(svc.NodeID, CapSwarmScheduling) {
		return "", "", "", fmt.Errorf("remote Agent on node %s must be upgraded before deploying custom Swarm scheduling rules", svc.NodeID)
	}
	h.mu.Lock()
	h.logSink[deploymentID] = logFn
	if opts.OnPhase != nil {
		if h.phaseSink == nil {
			h.phaseSink = make(map[string]*deploymentPhaseSink)
		}
		h.phaseSink[deploymentID] = &deploymentPhaseSink{nodeID: svc.NodeID, agent: h.agents[svc.NodeID], callback: opts.OnPhase}
	}
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.logSink, deploymentID)
		delete(h.phaseSink, deploymentID)
		h.mu.Unlock()
	}()

	command := MsgDeployService
	for _, mount := range opts.ConfigMounts {
		if mount.Kind == "build_secret" {
			command = MsgDeployServiceWithBuildSecrets
			break
		}
	}
	if opts.ComposeRollbackID != "" {
		command = MsgDeployComposeRollback
	}
	if proof != nil {
		command = MsgDeployStorageVerified
	}
	res, err := h.callAgent(ctx, svc.NodeID, command, DeployServicePayload{
		DeploymentID:      deploymentID,
		Service:           *svc,
		RegistryAuth:      opts.RegistryAuth,
		ComposeRegistries: opts.ComposeRegistries,
		OverrideImageTag:  opts.OverrideImageTag,
		ComposeRollbackID: opts.ComposeRollbackID,
		ConfigMounts:      opts.ConfigMounts,
		StorageProof:      proof,
	})
	if err != nil {
		return res.ContainerID, res.ImageTag, res.CommitSHA, err
	}
	return res.ContainerID, res.ImageTag, res.CommitSHA, nil
}

// ServiceAction runs start/stop/restart/scale/remove on local or remote node.
func (h *Hub) ServiceAction(ctx context.Context, svc *store.Service, action string) error {
	var proof *docker.StorageProof
	if action == "start" || action == "restart" || action == "scale" && svc.Replicas > 0 {
		var err error
		proof, err = h.serviceStorageProof(ctx, svc)
		if err != nil {
			return err
		}
	}

	var regAuth *docker.RegistryAuth
	if action == "start" || action == "restart" || action == "scale" {
		regAuth = h.resolveRegistryAuthForService(ctx, svc)
	}
	if svc.NodeID == h.localNodeID || svc.NodeID == "" {
		return h.localExec.ServiceActionWithAuth(docker.WithStorageProof(ctx, proof), svc, action, regAuth)
	}
	command := MsgServiceAction
	if proof != nil {
		command = MsgServiceActionStorageVerified
	}
	_, err := h.callAgent(ctx, svc.NodeID, command, ServiceActionPayload{
		Service:      *svc,
		Action:       action,
		RegistryAuth: regAuth,
		StorageProof: proof,
	})
	return err
}

// ListServiceTasks returns Docker Swarm replica tasks (or Compose containers) for a service.
func (h *Hub) ListServiceTasks(ctx context.Context, svc *store.Service) ([]docker.SwarmTask, error) {
	if svc.NodeID == h.localNodeID || svc.NodeID == "" {
		return h.localExec.ListServiceTasks(ctx, svc)
	}
	res, err := h.callAgent(ctx, svc.NodeID, MsgListTasks, ServiceActionPayload{Service: *svc})
	if err != nil {
		return nil, err
	}
	var tasks []docker.SwarmTask
	_ = json.Unmarshal(res.Data, &tasks)
	return tasks, nil
}

// StreamServiceLogs streams logs from local Docker or fetches recent logs from a remote Agent.
func (h *Hub) StreamServiceLogs(ctx context.Context, svc *store.Service, tail int, follow bool, onLine func(string)) error {
	if follow {
		return h.FollowServiceLogs(ctx, svc, "", tail, func(entry docker.LogEntry) { onLine(entry.Line) })
	}
	if svc.NodeID == h.localNodeID || svc.NodeID == "" {
		return h.localExec.StreamServiceLogs(ctx, svc, tail, follow, onLine)
	}
	res, err := h.callAgent(ctx, svc.NodeID, MsgFetchLogs, FetchLogsPayload{
		Service: *svc,
		Tail:    tail,
	})
	if err != nil {
		return err
	}
	docker.SortLogLines(res.Lines)
	for _, line := range res.Lines {
		onLine(line)
	}
	return nil
}

// OpenTerminal opens an interactive PTY shell inside a local or remote service container.
func (h *Hub) OpenTerminal(ctx context.Context, svc *store.Service, subService, shell string) (TerminalBridge, error) {
	if svc.NodeID == h.localNodeID || svc.NodeID == "" {
		cid, err := h.localExec.ResolvePrimaryContainer(ctx, svc, subService)
		if err != nil {
			return nil, err
		}
		pty, err := h.localExec.Client().StartExecPTY(ctx, cid, shell)
		if err != nil {
			return nil, err
		}
		return newLocalTerminalBridge(pty), nil
	}

	h.mu.RLock()
	ac, ok := h.agents[svc.NodeID]
	h.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("remote node %s is offline", svc.NodeID)
	}
	sessionID := store.NewID()
	tb := &remoteTerminalBridge{
		sessionID: sessionID,
		ac:        ac,
		hub:       h,
		out:       make(chan []byte, 64),
		done:      make(chan struct{}),
	}
	h.mu.Lock()
	h.terminals[sessionID] = tb
	h.mu.Unlock()

	if _, err := h.callAgent(ctx, svc.NodeID, MsgTerminalOpen, TerminalOpenPayload{
		SessionID:  sessionID,
		Service:    *svc,
		SubService: subService,
		Shell:      shell,
	}); err != nil {
		h.mu.Lock()
		delete(h.terminals, sessionID)
		h.mu.Unlock()
		return nil, err
	}
	return tb, nil
}

// UpdateNodeAgent asks a remote Agent to pull the target image and recreate its
// own container with the same configuration (remote nodes only).
func (h *Hub) UpdateNodeAgent(ctx context.Context, nodeID, image string) ([]string, error) {
	return h.UpdateNodeAgentWithLogs(ctx, nodeID, image, nil)
}

// UpdateNodeAgentWithLogs triggers remote Agent self-update while streaming live pull logs via logFn.
func (h *Hub) UpdateNodeAgentWithLogs(ctx context.Context, nodeID, image string, logFn func(string)) ([]string, error) {
	if nodeID == h.localNodeID || nodeID == "" {
		return nil, errors.New("the local control-plane node is upgraded together with the panel")
	}
	if _, err := h.store.GetNodeByID(ctx, nodeID); err != nil {
		return nil, errors.New("node not found")
	}
	h.mu.RLock()
	_, online := h.agents[nodeID]
	h.mu.RUnlock()
	if !online {
		return nil, fmt.Errorf("node %s is offline", nodeID)
	}
	if strings.TrimSpace(image) == "" {
		return nil, errors.New("agent image is not configured")
	}
	jobID := ""
	if logFn != nil {
		jobID = "agent-upd-" + store.NewID()
		h.mu.Lock()
		h.logSink[jobID] = logFn
		h.mu.Unlock()
		defer func() {
			h.mu.Lock()
			delete(h.logSink, jobID)
			h.mu.Unlock()
		}()
	}
	res, err := h.callAgent(ctx, nodeID, MsgUpdateAgent, UpdateAgentPayload{
		Image: strings.TrimSpace(image),
		JobID: jobID,
	})
	if err != nil {
		return res.Lines, err
	}
	return res.Lines, nil
}

// DiscoverNodeApps scans a local or remote node for non-tinyPass workloads that can be migrated.
func (h *Hub) DiscoverNodeApps(ctx context.Context, nodeID string) ([]docker.DiscoveredApp, error) {
	if nodeID == "" {
		nodeID = h.localNodeID
	}
	if nodeID == h.localNodeID {
		return h.localExec.DiscoverHostApps(ctx)
	}
	res, err := h.callAgent(ctx, nodeID, MsgDiscoverApps, map[string]any{})
	if err != nil {
		return nil, err
	}
	var apps []docker.DiscoveredApp
	if len(res.Data) > 0 {
		if err := json.Unmarshal(res.Data, &apps); err != nil {
			return nil, err
		}
	}
	if apps == nil {
		apps = []docker.DiscoveredApp{}
	}
	for i := range apps {
		apps[i].HydrateSourceMeta()
	}
	return apps, nil
}

// StopNodeAppSource stops the original workload and removes it only on explicit request.
func (h *Hub) StopNodeAppSource(ctx context.Context, nodeID string, app *docker.DiscoveredApp, removeOriginal bool) error {
	if nodeID == "" || nodeID == h.localNodeID {
		return h.localExec.StopDiscoveredApp(ctx, app, removeOriginal)
	}
	if err := app.PrepareSource(removeOriginal); err != nil {
		return err
	}
	cmd := MsgStopAppSource
	if removeOriginal {
		cmd = MsgRemoveAppSource
	}
	_, err := h.callAgent(ctx, nodeID, cmd, AppSourcePayload{
		Kind:           app.Kind,
		ContainerIDs:   app.ContainerIDs,
		SwarmServiceID: app.SwarmServiceID,
		SwarmName:      app.SwarmName,
	})
	return err
}

// NetworkDiagnostics must run on the selected source, including auto-installed Swarm members.
func (h *Hub) NetworkDiagnostics(ctx context.Context, nodeID string, req docker.DiagnosticRequest) (docker.DiagnosticResult, error) {
	if nodeID == h.localNodeID {
		return h.localExec.Client().NetworkDiagnostics(ctx, req)
	}
	var result docker.DiagnosticResult
	res, err := h.callAgent(ctx, nodeID, MsgNetworkDiagnostics, req)
	if err != nil {
		return result, err
	}
	if err := json.Unmarshal(res.Data, &result); err != nil {
		return result, err
	}
	if len(result.Results) != len(req.Targets) {
		return result, errors.New("incomplete diagnostic response")
	}
	return result, nil
}

// InspectNodeSwarm returns Docker Swarm cluster status and member nodes for a local or remote server.
func (h *Hub) InspectNodeSwarm(ctx context.Context, nodeID string) (*docker.SwarmClusterInfo, error) {
	if nodeID == "" || nodeID == h.localNodeID {
		return h.localExec.Client().InspectSwarmCluster(ctx)
	}
	res, err := h.callAgent(ctx, nodeID, MsgSwarmInspect, map[string]any{})
	if err != nil {
		return nil, err
	}
	var info docker.SwarmClusterInfo
	if len(res.Data) > 0 {
		if err := json.Unmarshal(res.Data, &info); err != nil {
			return nil, err
		}
	}
	if info.SwarmNodes == nil {
		info.SwarmNodes = []docker.SwarmNodeInfo{}
	}
	return &info, nil
}

// ExecuteNodeSwarmAction runs a Swarm cluster or member-node operation on a local or remote server.
func (h *Hub) ExecuteNodeSwarmAction(ctx context.Context, nodeID string, req docker.SwarmActionRequest) error {
	if nodeID == "" || nodeID == h.localNodeID {
		return h.localExec.ExecuteSwarmAction(ctx, req)
	}
	_, err := h.callAgent(ctx, nodeID, MsgSwarmAction, req)
	return err
}

// SupportsSwarmRejoin reports whether the connected node agent supports atomic Swarm rejoin.
func (h *Hub) SupportsSwarmRejoin(nodeID string) bool {
	return h.hasNodeCapability(nodeID, CapSwarmRejoin)
}

func (h *Hub) SupportsManagerRepair(nodeID string) bool {
	return h.hasNodeCapability(nodeID, CapRepairManager)
}

func (h *Hub) hasNodeCapability(nodeID, capability string) bool {
	if nodeID == "" || nodeID == h.localNodeID {
		return true
	}
	h.mu.RLock()
	ac, ok := h.agents[nodeID]
	h.mu.RUnlock()
	if !ok {
		return false
	}
	ac.metaMu.RLock()
	defer ac.metaMu.RUnlock()
	return ac.hasCapabilities && ac.capabilities[capability]
}

// SupportsWireGuardMesh reports whether the connected node agent supports automated WireGuard mesh management.
func (h *Hub) SupportsWireGuardMesh(nodeID string) bool {
	return h.hasNodeCapability(nodeID, MsgWireGuardMesh)
}

// ManageNodeWireGuard configures, queries, or tears down the WireGuard mesh container on a local or remote node.
func (h *Hub) ManageNodeWireGuard(ctx context.Context, nodeID, fallbackImage string, req docker.WireGuardSetupRequest) (*docker.WireGuardNodeStatus, error) {
	if nodeID == "" || nodeID == h.localNodeID {
		client := h.localExec.Client()
		switch strings.ToLower(strings.TrimSpace(req.Action)) {
		case "up":
			return client.ApplyWireGuardMesh(ctx, fallbackImage, req)
		case "down":
			if err := client.TeardownWireGuardMesh(ctx, fallbackImage, req.InterfaceName); err != nil {
				return nil, err
			}
			iface, _ := docker.NormalizeWireGuardInterface(req.InterfaceName)
			return &docker.WireGuardNodeStatus{InterfaceName: iface, Active: false}, nil
		case "status", "":
			return client.InspectWireGuardStatus(ctx, req.InterfaceName, req.VerifyPeers)
		default:
			return nil, fmt.Errorf("unsupported wireguard action %q", req.Action)
		}
	}
	res, err := h.callAgent(ctx, nodeID, MsgWireGuardMesh, req)
	if err != nil {
		return nil, err
	}
	var st docker.WireGuardNodeStatus
	if len(res.Data) > 0 {
		if err := json.Unmarshal(res.Data, &st); err != nil {
			return nil, err
		}
	}
	return &st, nil
}

// EnsureSwarmNodeAgent idempotently deploys or removes the automatic Swarm global-mode member agent
// service on a Swarm Manager node (local or remote).
func (h *Hub) EnsureSwarmNodeAgent(ctx context.Context, clusterNodeID string, spec docker.SwarmNodeAgentSpec, remove bool) (bool, error) {
	if clusterNodeID == "" || clusterNodeID == h.localNodeID {
		if remove {
			return true, h.localExec.Client().RemoveSwarmNodeAgentService(ctx, spec.ServiceName)
		}
		return h.localExec.Client().EnsureSwarmNodeAgentService(ctx, spec)
	}
	res, err := h.callAgent(ctx, clusterNodeID, MsgEnsureSwarmAgent, EnsureSwarmAgentPayload{
		Remove: remove,
		Spec:   spec,
	})
	if err != nil {
		return false, err
	}
	var out struct {
		Changed bool `json:"changed"`
	}
	_ = json.Unmarshal(res.Data, &out)
	return out.Changed, nil
}

// PruneNode runs Docker cleanup on local or remote node using default options.
func (h *Hub) PruneNode(ctx context.Context, nodeID string) (*docker.PruneResult, error) {
	return h.PruneNodeWithOptions(ctx, nodeID, docker.PruneOptions{
		PruneContainers: true,
		PruneImages:     true,
	})
}

// PruneNodeWithOptions runs Docker cleanup with configurable options on a local, remote, or Swarm member node.
func (h *Hub) PruneNodeWithOptions(ctx context.Context, nodeID string, opts docker.PruneOptions) (*docker.PruneResult, error) {
	if nodeID == h.localNodeID || nodeID == "" {
		return h.localExec.Client().SystemPruneWithOptions(ctx, opts)
	}
	res, err := h.callAgent(ctx, nodeID, MsgPruneNode, opts)
	if err != nil {
		return nil, err
	}
	var pr docker.PruneResult
	_ = json.Unmarshal(res.Data, &pr)
	return &pr, nil
}

const maxRemoteVolumeArchiveBytes = 42 * 1024 * 1024 // keeps base64 JSON frame safely below 64 MiB WS limit

// BackupServiceVolumes archives a service's persistent volumes to dst on either the local node or a remote Agent node.
func (h *Hub) BackupServiceVolumes(ctx context.Context, svc *store.Service, helperImage string, dst io.Writer) error {
	if svc == nil {
		return errors.New("service is required")
	}
	if svc.NodeID == "" || svc.NodeID == h.localNodeID {
		_, err := h.localExec.BackupServiceVolumes(ctx, svc, helperImage, dst)
		return err
	}
	res, err := h.callAgent(ctx, svc.NodeID, MsgBackupVolumes, BackupVolumesPayload{
		Service:     *svc,
		HelperImage: helperImage,
	})
	if err != nil {
		var unsup *AgentUnsupportedCommandError
		if errors.As(err, &unsup) {
			return errors.New("目标节点 Agent 版本较旧，暂不支持远端数据卷备份；请先在「服务器集群」执行一键更新版本")
		}
		return err
	}
	var out BackupVolumesResult
	if err := json.Unmarshal(res.Data, &out); err != nil {
		return fmt.Errorf("decode remote volume backup: %w", err)
	}
	raw, err := base64.StdEncoding.DecodeString(out.ArchiveBase64)
	if err != nil {
		return fmt.Errorf("decode remote volume archive: %w", err)
	}
	_, err = dst.Write(raw)
	return err
}

// RestoreServiceVolumes restores a volume backup archive to a service on either the local node or a remote Agent node.
func (h *Hub) RestoreServiceVolumes(ctx context.Context, svc *store.Service, helperImage, archivePath string) error {
	if svc == nil {
		return errors.New("service is required")
	}
	if svc.NodeID == "" || svc.NodeID == h.localNodeID {
		return h.localExec.RestoreServiceVolumes(ctx, svc, helperImage, archivePath)
	}
	info, err := os.Stat(archivePath)
	if err != nil {
		return err
	}
	if info.Size() > maxRemoteVolumeArchiveBytes {
		return fmt.Errorf("远端节点数据卷恢复归档体积 (%d MB) 超过单次传输上限 (42 MB)", info.Size()/(1024*1024))
	}
	raw, err := os.ReadFile(archivePath)
	if err != nil {
		return err
	}
	_, err = h.callAgent(ctx, svc.NodeID, MsgRestoreVolumes, RestoreVolumesPayload{
		Service:       *svc,
		HelperImage:   helperImage,
		ArchiveBase64: base64.StdEncoding.EncodeToString(raw),
	})
	if err != nil {
		var unsup *AgentUnsupportedCommandError
		if errors.As(err, &unsup) {
			return errors.New("目标节点 Agent 版本较旧，暂不支持远端数据卷恢复；请先在「服务器集群」执行一键更新版本")
		}
		return err
	}
	return nil
}

// BackupDatabase streams a gzipped logical dump of a managed database on local or remote node to dst.
func (h *Hub) BackupDatabase(ctx context.Context, svc *store.Service, dst io.Writer) error {
	if svc == nil {
		return errors.New("service is required")
	}
	if svc.NodeID == "" || svc.NodeID == h.localNodeID {
		return h.localExec.BackupDatabase(ctx, svc, dst)
	}
	kind := MsgBackupDatabase
	if svc.DBEngine == "mongo" {
		kind = MsgBackupMongoScoped
	}
	res, err := h.callAgent(ctx, svc.NodeID, kind, BackupDatabasePayload{Service: *svc})
	if err != nil {
		var unsup *AgentUnsupportedCommandError
		if errors.As(err, &unsup) {
			return errors.New("目标节点 Agent 版本较旧，暂不支持远端数据库备份；请先在「服务器集群」执行一键更新版本")
		}
		return err
	}
	var out BackupDatabaseResult
	if err := json.Unmarshal(res.Data, &out); err != nil {
		return fmt.Errorf("decode remote database backup: %w", err)
	}
	raw, err := base64.StdEncoding.DecodeString(out.ArchiveBase64)
	if err != nil {
		return fmt.Errorf("decode remote database archive: %w", err)
	}
	_, err = dst.Write(raw)
	return err
}

// RestoreDatabase restores a gzipped logical dump to a managed database on local or remote node.
func (h *Hub) RestoreDatabase(ctx context.Context, svc *store.Service, archivePath string) error {
	return h.restoreDatabase(ctx, svc, archivePath, "", false)
}
func (h *Hub) RestoreDatabaseToEmpty(ctx context.Context, svc *store.Service, archivePath, sourceDB string) error {
	return h.restoreDatabase(ctx, svc, archivePath, sourceDB, true)
}
func (h *Hub) restoreDatabase(ctx context.Context, svc *store.Service, archivePath, sourceDB string, requireEmpty bool) error {
	if svc == nil {
		return errors.New("service is required")
	}
	if svc.NodeID == "" || svc.NodeID == h.localNodeID {
		if requireEmpty {
			return h.localExec.RestoreDatabaseToEmpty(ctx, svc, archivePath, sourceDB)
		}
		return h.localExec.RestoreDatabase(ctx, svc, archivePath)
	}
	info, err := os.Stat(archivePath)
	if err != nil {
		return err
	}
	if info.Size() > maxRemoteVolumeArchiveBytes {
		return fmt.Errorf("远端数据库恢复文件体积 (%d MB) 超过单次传输上限 (42 MB)", info.Size()/(1024*1024))
	}
	raw, err := os.ReadFile(archivePath)
	if err != nil {
		return err
	}
	kind := MsgRestoreDatabase
	if requireEmpty {
		kind = MsgRestoreDatabaseToEmpty
	} else if svc.DBEngine == "mongo" {
		kind = MsgRestoreMongoScoped
	}
	_, err = h.callAgent(ctx, svc.NodeID, kind, RestoreDatabasePayload{
		Service:        *svc,
		SourceDatabase: sourceDB,
		ArchiveBase64:  base64.StdEncoding.EncodeToString(raw),
	})
	if err != nil {
		var unsup *AgentUnsupportedCommandError
		if errors.As(err, &unsup) {
			return errors.New("目标节点 Agent 版本较旧，暂不支持远端数据库恢复；请先在「服务器集群」执行一键更新版本")
		}
		return err
	}
	return nil
}

// RunCronJob executes a business cron job on either the local node or a remote Agent node.
func (h *Hub) RunCronJob(ctx context.Context, nodeID string, req docker.CronExecRequest) (*docker.CronExecResult, error) {
	if nodeID == "" || nodeID == h.localNodeID {
		return h.localExec.RunCronJob(ctx, req)
	}
	res, err := h.callAgent(ctx, nodeID, MsgRunCronJob, RunCronJobPayload{Request: req})
	if err != nil {
		var unsup *AgentUnsupportedCommandError
		if errors.As(err, &unsup) {
			return nil, errors.New("目标节点 Agent 版本较旧，暂不支持远端定时任务；请先在「服务器集群」执行一键更新版本")
		}
		return nil, err
	}
	var out docker.CronExecResult
	if err := json.Unmarshal(res.Data, &out); err != nil {
		return nil, fmt.Errorf("decode remote cron result: %w", err)
	}
	return &out, nil
}

// ListDockerResources returns images, volumes, and networks on the local or remote node.
func (h *Hub) ListDockerResources(ctx context.Context, nodeID string) (*docker.DockerResourcesSnapshot, error) {
	if nodeID == "" || nodeID == h.localNodeID {
		return h.localExec.Client().ListDockerResources(ctx)
	}
	res, err := h.callAgent(ctx, nodeID, MsgDockerResources, map[string]any{})
	if err != nil {
		var unsup *AgentUnsupportedCommandError
		if errors.As(err, &unsup) {
			return nil, errors.New("目标节点 Agent 版本较旧，暂不支持 Docker 资源浏览；请先在「服务器集群」执行一键更新版本")
		}
		return nil, err
	}
	var snap docker.DockerResourcesSnapshot
	if err := json.Unmarshal(res.Data, &snap); err != nil {
		return nil, fmt.Errorf("decode remote docker resources: %w", err)
	}
	return &snap, nil
}

// RemoveDockerResource deletes an individual image, volume, or network on the local or remote node.
func (h *Hub) RemoveDockerResource(ctx context.Context, nodeID, kind, resourceID string, force bool) error {
	if nodeID == "" || nodeID == h.localNodeID {
		return h.localExec.Client().RemoveDockerResource(ctx, kind, resourceID, force)
	}
	_, err := h.callAgent(ctx, nodeID, MsgDockerRemoveRes, DockerRemoveResourcePayload{
		Kind:  kind,
		ID:    resourceID,
		Force: force,
	})
	if err != nil {
		var unsup *AgentUnsupportedCommandError
		if errors.As(err, &unsup) {
			return errors.New("目标节点 Agent 版本较旧，暂不支持删除 Docker 资源；请先在「服务器集群」执行一键更新版本")
		}
		return err
	}
	return nil
}

// ManageServiceFiles lists/reads/writes/deletes files inside a service container on local or remote node.
func (h *Hub) ManageServiceFiles(ctx context.Context, svc *store.Service, req docker.ServiceFileRequest) (*docker.ServiceFileResponse, error) {
	if svc == nil {
		return nil, errors.New("service is required")
	}
	if svc.NodeID == "" || svc.NodeID == h.localNodeID {
		return h.localExec.ManageServiceFiles(ctx, svc, req)
	}
	res, err := h.callAgent(ctx, svc.NodeID, MsgServiceFiles, ServiceFilesPayload{
		Service: *svc,
		Request: req,
	})
	if err != nil {
		var unsup *AgentUnsupportedCommandError
		if errors.As(err, &unsup) {
			return nil, errors.New("目标节点 Agent 版本较旧，暂不支持远端在线文件管理；请先在「服务器集群」执行一键更新版本")
		}
		return nil, err
	}
	var out docker.ServiceFileResponse
	if err := json.Unmarshal(res.Data, &out); err != nil {
		return nil, fmt.Errorf("decode remote file response: %w", err)
	}
	return &out, nil
}

type localTLSRetrier interface {
	RetryHostCertificates(hosts []string)
	RetryPendingCertificates()
}

type localProxyDiagnostics interface {
	ListenErrors() (httpErr, httpsErr string)
	AllCertificateStatuses() []DomainTLSReport
}

// RetryDomainTLS triggers an immediate certificate retry on the owning node with live diagnostics
// (proxy enabled state, :80/:443 listener errors, and legacy-agent detection) instead of fire-and-forget.
func (h *Hub) RetryDomainTLS(ctx context.Context, nodeID, host string) (*RetryTLSResult, error) {
	if nodeID == "" {
		nodeID = h.localNodeID
	}
	host = strings.ToLower(strings.TrimSpace(host))
	payload, err := h.buildNodeRoutePayload(ctx, nodeID, []string{host}, false)
	if err != nil {
		return nil, err
	}

	// Best-effort propagate to same-Swarm peer registered nodes as well.
	for _, peerID := range h.sameSwarmClusterPeerNodeIDs(ctx, nodeID) {
		_ = h.syncSingleNodeRoutes(ctx, peerID, []string{host}, false)
	}

	if nodeID == h.localNodeID {
		if h.localProxy == nil {
			return &RetryTLSResult{ProxyEnabled: false}, errors.New("当前控制面未启用内置反向代理 (TINYPASS_ENABLE_PROXY=false)，无法签发 HTTPS 证书")
		}
		h.localProxy.UpdateRoutes(payload.Routes)
		if retrier, ok := h.localProxy.(localTLSRetrier); ok {
			retrier.RetryHostCertificates([]string{host})
		}
		res := &RetryTLSResult{ProxyEnabled: true}
		if diag, ok := h.localProxy.(localProxyDiagnostics); ok {
			res.HTTPListenError, res.HTTPSListenError = diag.ListenErrors()
			res.Statuses = diag.AllCertificateStatuses()
		}
		return res, nil
	}

	h.mu.RLock()
	ac, ok := h.agents[nodeID]
	h.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("所属远程节点当前离线，无法重试签发 HTTPS 证书")
	}

	if err := ac.checkCommandSupport(MsgRetryTLS); err != nil {
		// Older Agent build without synchronous MsgRetryTLS RPC: fall back to MsgSyncRoutes and
		// report LegacyAgent=true so the UI can guide the user to update the remote Agent.
		raw, _ := json.Marshal(payload)
		if sendErr := ac.send(ctx, Envelope{Type: MsgSyncRoutes, Payload: raw}); sendErr != nil {
			return nil, fmt.Errorf("向远程节点 %s 下发路由同步失败: %w", ac.displayName(), sendErr)
		}
		ac.metaMu.RLock()
		ver := ac.agentVersion
		ac.metaMu.RUnlock()
		return &RetryTLSResult{
			ProxyEnabled: true,
			LegacyAgent:  true,
			AgentVersion: ver,
		}, nil
	}

	cmdRes, err := h.callAgent(ctx, nodeID, MsgRetryTLS, payload)
	if err != nil {
		return nil, err
	}
	var out RetryTLSResult
	if len(cmdRes.Data) > 0 {
		_ = json.Unmarshal(cmdRes.Data, &out)
	}
	return &out, nil
}

// SyncNodeRoutes resolves and pushes all domain routing specs to the target node's Go Reverse Proxy,
// and also propagates cluster-shared peer routes to any other registered nodes in the same Swarm cluster.
func (h *Hub) SyncNodeRoutes(ctx context.Context, nodeID string) error {
	return h.SyncNodeRoutesWithTLSRetry(ctx, nodeID, nil, false)
}

// SyncNodeRoutesWithTLSRetry syncs routes (and current ACME settings for remote nodes) and optionally
// triggers immediate certificate retry for specific hosts or all pending/failed HTTPS hosts.
func (h *Hub) SyncNodeRoutesWithTLSRetry(ctx context.Context, nodeID string, retryHosts []string, retryPending bool) error {
	if nodeID == "" {
		nodeID = h.localNodeID
	}
	err := h.syncSingleNodeRoutes(ctx, nodeID, retryHosts, retryPending)

	// Propagate updated routes (and any TLS retry) to peer registered nodes sharing the same Swarm cluster.
	for _, peerID := range h.sameSwarmClusterPeerNodeIDs(ctx, nodeID) {
		_ = h.syncSingleNodeRoutes(ctx, peerID, retryHosts, retryPending)
	}
	return err
}

// SyncAllOnlineNodeRoutes pushes routes & ACME configuration to the local node and all online remote nodes.
func (h *Hub) SyncAllOnlineNodeRoutes(ctx context.Context, retryPending bool) {
	if h.store == nil {
		return
	}
	nodes, err := h.store.ListNodes(ctx)
	if err != nil {
		return
	}
	for _, n := range nodes {
		if n.ID == h.localNodeID || h.IsNodeOnline(n.ID) {
			_ = h.syncSingleNodeRoutes(ctx, n.ID, nil, retryPending)
		}
	}
}

func (h *Hub) sameSwarmClusterPeerNodeIDs(ctx context.Context, nodeID string) []string {
	if h.store == nil || nodeID == "" {
		return nil
	}
	allNodes, err := h.store.ListNodes(ctx)
	if err != nil {
		return nil
	}
	var clusterID string
	for _, n := range allNodes {
		if n.ID == nodeID {
			clusterID = strings.TrimSpace(n.SystemInfo.SwarmClusterID)
			break
		}
	}
	if clusterID == "" {
		return nil
	}
	var peers []string
	for _, n := range allNodes {
		if n.ID == nodeID {
			continue
		}
		if strings.TrimSpace(n.SystemInfo.SwarmClusterID) == clusterID && h.IsNodeOnline(n.ID) {
			peers = append(peers, n.ID)
		}
	}
	return peers
}

func nodeHTTPPeerURL(n store.Node) string {
	for _, cand := range []string{
		netutil.PrivateIP(n.SystemInfo.PrivateIP),
		n.PublicIP(),
		netutil.ReachableIP(n.HostIP),
	} {
		if cand != "" {
			return "http://" + net.JoinHostPort(cand, "80")
		}
	}
	return ""
}

func (h *Hub) buildNodeRoutePayload(ctx context.Context, nodeID string, retryHosts []string, retryPending bool) (SyncRoutesPayload, error) {
	domains, err := h.store.ListDomainsByNode(ctx, nodeID)
	if err != nil {
		return SyncRoutesPayload{}, err
	}
	services, err := h.store.ListAllServices(ctx, nodeID)
	if err != nil {
		return SyncRoutesPayload{}, err
	}
	svcMap := make(map[string]store.Service, len(services))
	for _, sv := range services {
		svcMap[sv.ID] = sv
	}

	routes := make([]ProxyRouteSpec, 0, len(domains))
	seenRoute := make(map[string]bool, len(domains))
	routeKey := func(host, prefix string) string {
		if prefix == "" {
			prefix = "/"
		}
		return strings.ToLower(strings.TrimSpace(host)) + "|" + prefix
	}

	for _, d := range domains {
		sv, ok := svcMap[d.ServiceID]
		if !ok {
			continue
		}
		spec := ProxyRouteSpec{
			DomainID:      d.ID,
			ServiceID:     d.ServiceID,
			Host:          d.Host,
			PathPrefix:    d.PathPrefix,
			TargetService: d.TargetService,
			TargetPort:    d.TargetPort,
			HTTPSEnabled:  d.HTTPSEnabled,
			ForceHTTPS:    d.ForceHTTPS,
			CustomHeaders: d.CustomHeaders,
			CustomCertPEM: d.CustomCertPEM,
			CustomKeyPEM:  d.CustomKeyPEM,
			BasicAuthUser: d.BasicAuthUser,
			BasicAuthPass: d.BasicAuthPass,
			IPAllowlist:   d.IPAllowlist,
			IPDenylist:    d.IPDenylist,
			RateLimitRPS:  d.RateLimitRPS,
			RedirectURL:   d.RedirectURL,
			RedirectCode:  d.RedirectCode,
		}
		svCopy := sv
		spec.Service = &svCopy
		if nodeID == h.localNodeID && h.localExec != nil {
			if upstream, uerr := h.localExec.ResolveServiceUpstream(ctx, &sv, d.TargetService, d.TargetPort); uerr == nil {
				spec.UpstreamURL = upstream
			}
		}
		seenRoute[routeKey(d.Host, d.PathPrefix)] = true
		routes = append(routes, spec)
	}

	// Include peer routes from other registered nodes in the same Swarm cluster.
	if peerIDs := h.sameSwarmClusterPeerNodeIDs(ctx, nodeID); len(peerIDs) > 0 {
		allNodes, _ := h.store.ListNodes(ctx)
		nodeMap := make(map[string]store.Node, len(allNodes))
		for _, n := range allNodes {
			nodeMap[n.ID] = n
		}
		for _, peerID := range peerIDs {
			peerDomains, derr := h.store.ListDomainsByNode(ctx, peerID)
			if derr != nil || len(peerDomains) == 0 {
				continue
			}
			peerSvcs, _ := h.store.ListAllServices(ctx, peerID)
			peerSvcMap := make(map[string]store.Service, len(peerSvcs))
			for _, sv := range peerSvcs {
				peerSvcMap[sv.ID] = sv
			}
			peerURL := nodeHTTPPeerURL(nodeMap[peerID])
			for _, d := range peerDomains {
				rk := routeKey(d.Host, d.PathPrefix)
				if seenRoute[rk] {
					continue
				}
				sv, ok := peerSvcMap[d.ServiceID]
				if !ok {
					continue
				}
				spec := ProxyRouteSpec{
					DomainID:      d.ID,
					ServiceID:     d.ServiceID,
					Host:          d.Host,
					PathPrefix:    d.PathPrefix,
					PeerNodeURL:   peerURL,
					TargetService: d.TargetService,
					TargetPort:    d.TargetPort,
					HTTPSEnabled:  d.HTTPSEnabled,
					ForceHTTPS:    d.ForceHTTPS,
					CustomHeaders: d.CustomHeaders,
					CustomCertPEM: d.CustomCertPEM,
					CustomKeyPEM:  d.CustomKeyPEM,
					BasicAuthUser: d.BasicAuthUser,
					BasicAuthPass: d.BasicAuthPass,
					IPAllowlist:   d.IPAllowlist,
					IPDenylist:    d.IPDenylist,
					RateLimitRPS:  d.RateLimitRPS,
					RedirectURL:   d.RedirectURL,
					RedirectCode:  d.RedirectCode,
				}
				svCopy := sv
				spec.Service = &svCopy
				if nodeID == h.localNodeID && h.localExec != nil {
					if upstream, uerr := h.localExec.ResolveServiceUpstream(ctx, &sv, d.TargetService, d.TargetPort); uerr == nil && upstream != "" {
						spec.UpstreamURL = upstream
					} else if peerURL != "" {
						spec.UpstreamURL = peerURL
					}
				}
				seenRoute[rk] = true
				routes = append(routes, spec)
			}
		}
	}

	payload := SyncRoutesPayload{
		Routes:       routes,
		RetryHosts:   retryHosts,
		RetryPending: retryPending,
	}
	if h.store != nil {
		settings := h.store.GetAllSettings(ctx)
		if settings["acme_email"] != "" || settings["dns01_provider"] != "" ||
			settings["cf_api_token"] != "" || settings["aliyun_access_key_id"] != "" || settings["tencent_secret_id"] != "" {
			payload.ACME = &ACMEConfigPayload{
				Email:                 settings["acme_email"],
				DNS01Provider:         settings["dns01_provider"],
				CFAPIToken:            settings["cf_api_token"],
				AliyunAccessKeyID:     settings["aliyun_access_key_id"],
				AliyunAccessKeySecret: settings["aliyun_access_key_secret"],
				TencentSecretID:       settings["tencent_secret_id"],
				TencentSecretKey:      settings["tencent_secret_key"],
			}
		}
	}
	return payload, nil
}

func (h *Hub) syncSingleNodeRoutes(ctx context.Context, nodeID string, retryHosts []string, retryPending bool) error {
	payload, err := h.buildNodeRoutePayload(ctx, nodeID, retryHosts, retryPending)
	if err != nil {
		return err
	}

	if nodeID == h.localNodeID {
		if h.localProxy != nil {
			h.localProxy.UpdateRoutes(payload.Routes)
			if retrier, ok := h.localProxy.(localTLSRetrier); ok {
				if len(retryHosts) > 0 {
					retrier.RetryHostCertificates(retryHosts)
				} else if retryPending {
					retrier.RetryPendingCertificates()
				}
			}
		}
		return nil
	}

	h.mu.RLock()
	ac, ok := h.agents[nodeID]
	h.mu.RUnlock()
	if !ok {
		return nil
	}
	raw, _ := json.Marshal(payload)
	return ac.send(ctx, Envelope{
		Type:    MsgSyncRoutes,
		Payload: raw,
	})
}

// ---- Terminal Bridge Implementations ----

type localTerminalBridge struct {
	pty  *docker.PTYSession
	out  chan []byte
	done chan struct{}
	once sync.Once
}

func newLocalTerminalBridge(pty *docker.PTYSession) *localTerminalBridge {
	b := &localTerminalBridge{
		pty:  pty,
		out:  make(chan []byte, 64),
		done: make(chan struct{}),
	}
	go func() {
		defer b.Close()
		buf := make([]byte, 4096)
		for {
			n, err := pty.Read(buf)
			if n > 0 {
				cp := make([]byte, n)
				copy(cp, buf[:n])
				select {
				case b.out <- cp:
				case <-b.done:
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	return b
}

func (b *localTerminalBridge) WriteInput(data []byte) error {
	_, err := b.pty.Write(data)
	return err
}

func (b *localTerminalBridge) Resize(ctx context.Context, rows, cols int) error {
	return b.pty.Resize(ctx, rows, cols)
}

func (b *localTerminalBridge) Output() <-chan []byte { return b.out }
func (b *localTerminalBridge) Done() <-chan struct{} { return b.done }

func (b *localTerminalBridge) Close() error {
	b.once.Do(func() {
		_ = b.pty.Close()
		close(b.done)
	})
	return nil
}

type remoteTerminalBridge struct {
	sessionID string
	ac        *agentConn
	hub       *Hub
	out       chan []byte
	done      chan struct{}
	once      sync.Once
}

func (b *remoteTerminalBridge) WriteInput(data []byte) error {
	raw, _ := json.Marshal(TerminalDataPayload{
		SessionID: b.sessionID,
		DataB64:   base64.StdEncoding.EncodeToString(data),
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return b.ac.send(ctx, Envelope{Type: MsgTerminalData, Payload: raw})
}

func (b *remoteTerminalBridge) Resize(ctx context.Context, rows, cols int) error {
	raw, _ := json.Marshal(TerminalResizePayload{
		SessionID: b.sessionID,
		Rows:      rows,
		Cols:      cols,
	})
	return b.ac.send(ctx, Envelope{Type: MsgTerminalResize, Payload: raw})
}

func (b *remoteTerminalBridge) Output() <-chan []byte { return b.out }
func (b *remoteTerminalBridge) Done() <-chan struct{} { return b.done }

func (b *remoteTerminalBridge) markClosed() {
	b.once.Do(func() { close(b.done) })
}

func (b *remoteTerminalBridge) Close() error {
	b.hub.mu.Lock()
	delete(b.hub.terminals, b.sessionID)
	b.hub.mu.Unlock()
	raw, _ := json.Marshal(TerminalClosePayload{SessionID: b.sessionID})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = b.ac.send(ctx, Envelope{Type: MsgTerminalClose, Payload: raw})
	b.markClosed()
	return nil
}
