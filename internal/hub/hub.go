package hub

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/tinypass/tinypass/internal/crypto"
	"github.com/tinypass/tinypass/internal/docker"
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

type agentConn struct {
	nodeID string
	conn   *websocket.Conn
	sendMu sync.Mutex
}

func (a *agentConn) send(ctx context.Context, env Envelope) error {
	raw, err := json.Marshal(env)
	if err != nil {
		return err
	}
	a.sendMu.Lock()
	defer a.sendMu.Unlock()
	return a.conn.Write(ctx, websocket.MessageText, raw)
}

// Hub orchestrates both the local in-process node and connected remote Agent nodes.
type Hub struct {
	store       *store.Store
	localNodeID string
	localExec   *docker.Executor
	localProxy  LocalProxyUpdater
	ingester    MetricsIngester
	logger      *slog.Logger

	mu        sync.RWMutex
	agents    map[string]*agentConn
	pending   map[string]chan CommandResultPayload
	logSink   map[string]func(string)
	terminals map[string]*remoteTerminalBridge
}

func New(st *store.Store, localNodeID string, localExec *docker.Executor, localProxy LocalProxyUpdater, logger *slog.Logger) *Hub {
	return &Hub{
		store:       st,
		localNodeID: localNodeID,
		localExec:   localExec,
		localProxy:  localProxy,
		logger:      logger,
		agents:      make(map[string]*agentConn),
		pending:     make(map[string]chan CommandResultPayload),
		logSink:     make(map[string]func(string)),
		terminals:   make(map[string]*remoteTerminalBridge),
	}
}

func (h *Hub) SetMetricsIngester(ing MetricsIngester) {
	h.ingester = ing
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
	conn.SetReadLimit(8 * 1024 * 1024)

	ac := &agentConn{nodeID: node.ID, conn: conn}
	h.mu.Lock()
	if prev, exists := h.agents[node.ID]; exists {
		_ = prev.conn.Close(websocket.StatusGoingAway, "replaced by new connection")
	}
	h.agents[node.ID] = ac
	h.mu.Unlock()

	_ = h.store.UpdateNodeStatus(context.Background(), node.ID, "online")
	h.logger.Info("remote agent connected", "node_id", node.ID, "name", node.Name)

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = h.SyncNodeRoutes(ctx, node.ID)
	}()

	defer func() {
		h.mu.Lock()
		if cur, ok := h.agents[node.ID]; ok && cur == ac {
			delete(h.agents, node.ID)
		}
		h.mu.Unlock()
		_ = conn.Close(websocket.StatusNormalClosure, "")
		_ = h.store.UpdateNodeStatus(context.Background(), node.ID, "offline")
		h.logger.Info("remote agent disconnected", "node_id", node.ID, "name", node.Name)
	}()

	for {
		_, data, err := conn.Read(r.Context())
		if err != nil {
			return
		}
		var env Envelope
		if err := json.Unmarshal(data, &env); err != nil {
			continue
		}
		h.handleAgentMessage(node.ID, env)
	}
}

func (h *Hub) handleAgentMessage(nodeID string, env Envelope) {
	switch env.Type {
	case MsgHeartbeat:
		var p HeartbeatPayload
		if err := json.Unmarshal(env.Payload, &p); err == nil {
			_ = h.store.UpdateNodeHeartbeat(context.Background(), nodeID, "online", p.HostIP, p.AgentVersion, p.SystemInfo, p.DockerAvailable)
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
	case MsgDeployLog:
		var p DeployLogPayload
		if err := json.Unmarshal(env.Payload, &p); err == nil {
			h.mu.RLock()
			fn := h.logSink[p.DeploymentID]
			h.mu.RUnlock()
			if fn != nil {
				fn(p.Line)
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
		return CommandResultPayload{}, err
	}

	select {
	case res := <-ch:
		if !res.OK {
			return res, errors.New(res.Error)
		}
		return res, nil
	case <-ctx.Done():
		return CommandResultPayload{}, ctx.Err()
	}
}

// DeployService runs deployment (including zero-downtime / rollback / private registry) on local or remote node.
func (h *Hub) DeployService(ctx context.Context, svc *store.Service, deploymentID string, opts docker.DeployOptions, logFn func(string)) (string, string, string, error) {
	if svc.NodeID == h.localNodeID || svc.NodeID == "" {
		return h.localExec.Deploy(ctx, svc, deploymentID, opts, logFn)
	}
	h.mu.Lock()
	h.logSink[deploymentID] = logFn
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.logSink, deploymentID)
		h.mu.Unlock()
	}()

	res, err := h.callAgent(ctx, svc.NodeID, MsgDeployService, DeployServicePayload{
		DeploymentID:     deploymentID,
		Service:          *svc,
		RegistryAuth:     opts.RegistryAuth,
		OverrideImageTag: opts.OverrideImageTag,
	})
	if err != nil {
		return "", "", "", err
	}
	return res.ContainerID, res.ImageTag, res.CommitSHA, nil
}

// ServiceAction runs start/stop/restart/scale/remove on local or remote node.
func (h *Hub) ServiceAction(ctx context.Context, svc *store.Service, action string) error {
	if svc.NodeID == h.localNodeID || svc.NodeID == "" {
		return h.localExec.ServiceAction(ctx, svc, action)
	}
	_, err := h.callAgent(ctx, svc.NodeID, MsgServiceAction, ServiceActionPayload{
		Service: *svc,
		Action:  action,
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
	res, err := h.callAgent(ctx, nodeID, MsgUpdateAgent, UpdateAgentPayload{Image: strings.TrimSpace(image)})
	if err != nil {
		return nil, err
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
	return apps, nil
}

// RemoveNodeAppSource stops and removes the original local host workload (service / compose / container)
// on the target node before tinyPass deploys its managed replacement. Volumes are preserved.
func (h *Hub) RemoveNodeAppSource(ctx context.Context, nodeID string, app *docker.DiscoveredApp) error {
	if nodeID == "" {
		nodeID = h.localNodeID
	}
	if nodeID == h.localNodeID {
		return h.localExec.RemoveDiscoveredApp(ctx, app)
	}
	if app == nil {
		return errors.New("missing app")
	}
	_, err := h.callAgent(ctx, nodeID, MsgRemoveAppSource, RemoveAppSourcePayload{
		Kind:           app.Kind,
		ContainerIDs:   app.ContainerIDs,
		SwarmServiceID: app.SwarmServiceID,
		SwarmName:      app.SwarmName,
	})
	return err
}

// PruneNode runs Docker cleanup on local or remote node.
func (h *Hub) PruneNode(ctx context.Context, nodeID string) (*docker.PruneResult, error) {
	if nodeID == h.localNodeID || nodeID == "" {
		return h.localExec.Client().SystemPrune(ctx)
	}
	res, err := h.callAgent(ctx, nodeID, MsgPruneNode, map[string]any{})
	if err != nil {
		return nil, err
	}
	var pr docker.PruneResult
	_ = json.Unmarshal(res.Data, &pr)
	return &pr, nil
}

// SyncNodeRoutes resolves and pushes all domain routing specs to the target node's Go Reverse Proxy.
func (h *Hub) SyncNodeRoutes(ctx context.Context, nodeID string) error {
	domains, err := h.store.ListDomainsByNode(ctx, nodeID)
	if err != nil {
		return err
	}
	services, err := h.store.ListAllServices(ctx, nodeID)
	if err != nil {
		return err
	}
	svcMap := make(map[string]store.Service, len(services))
	for _, sv := range services {
		svcMap[sv.ID] = sv
	}

	routes := make([]ProxyRouteSpec, 0, len(domains))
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
		}
		if nodeID == h.localNodeID {
			if upstream, uerr := h.localExec.ResolveServiceUpstream(ctx, &sv, d.TargetService, d.TargetPort); uerr == nil {
				spec.UpstreamURL = upstream
			}
		} else {
			svCopy := sv
			spec.Service = &svCopy
		}
		routes = append(routes, spec)
	}

	if nodeID == h.localNodeID {
		if h.localProxy != nil {
			h.localProxy.UpdateRoutes(routes)
		}
		return nil
	}

	h.mu.RLock()
	ac, ok := h.agents[nodeID]
	h.mu.RUnlock()
	if !ok {
		return nil
	}
	raw, _ := json.Marshal(SyncRoutesPayload{Routes: routes})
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
