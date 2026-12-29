package agent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/tinypass/tinypass/internal/config"
	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/hub"
	"github.com/tinypass/tinypass/internal/monitor"
	"github.com/tinypass/tinypass/internal/proxy"
)

// Runner executes tinyPass in remote worker node mode (TINYPASS_MODE=agent).
type Runner struct {
	cfg       *config.Config
	version   string
	exec      *docker.Executor
	collector *monitor.NodeCollector
	proxy     *proxy.Engine
	logger    *slog.Logger

	ptyMu sync.Mutex
	ptys  map[string]*docker.PTYSession
}

func NewRunner(cfg *config.Config, version string, exec *docker.Executor, p *proxy.Engine, logger *slog.Logger) *Runner {
	return &Runner{
		cfg:       cfg,
		version:   version,
		exec:      exec,
		collector: monitor.NewNodeCollector(exec.Client()),
		proxy:     p,
		logger:    logger,
		ptys:      make(map[string]*docker.PTYSession),
	}
}

// Run maintains a resilient encrypted WebSocket connection to the Control Plane.
func (r *Runner) Run(ctx context.Context) error {
	if r.cfg.ServerURL == "" || r.cfg.NodeToken == "" {
		return fmt.Errorf("agent mode requires TINYPASS_SERVER_URL and TINYPASS_NODE_TOKEN")
	}

	if r.cfg.EnableProxy && r.proxy != nil {
		go func() {
			if err := r.proxy.Start(ctx); err != nil {
				r.logger.Error("agent reverse proxy stopped", "err", err)
			}
		}()
	}

	wsURL := buildAgentWSURL(r.cfg.ServerURL)
	backoff := 2 * time.Second

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err := r.connectOnce(ctx, wsURL)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		r.logger.Warn("agent disconnected from control plane, reconnecting...", "err", err, "backoff", backoff)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(backoff):
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}

func buildAgentWSURL(serverURL string) string {
	u := strings.TrimRight(serverURL, "/")
	if strings.HasPrefix(u, "https://") {
		u = "wss://" + strings.TrimPrefix(u, "https://")
	} else if strings.HasPrefix(u, "http://") {
		u = "ws://" + strings.TrimPrefix(u, "http://")
	}
	if !strings.HasSuffix(u, "/api/v1/agent/ws") {
		u += "/api/v1/agent/ws"
	}
	return u
}

func (r *Runner) connectOnce(ctx context.Context, wsURL string) error {
	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+r.cfg.NodeToken)

	dialCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	conn, _, err := websocket.Dial(dialCtx, wsURL, &websocket.DialOptions{HTTPHeader: headers})
	cancel()
	if err != nil {
		return err
	}
	defer conn.Close(websocket.StatusNormalClosure, "")
	conn.SetReadLimit(8 * 1024 * 1024)

	r.logger.Info("agent connected to control plane", "url", wsURL)

	var sendMu sync.Mutex
	send := func(env hub.Envelope) error {
		raw, err := json.Marshal(env)
		if err != nil {
			return err
		}
		sendMu.Lock()
		defer sendMu.Unlock()
		wCtx, wCancel := context.WithTimeout(ctx, 10*time.Second)
		defer wCancel()
		return conn.Write(wCtx, websocket.MessageText, raw)
	}

	r.sendHeartbeat(ctx, send)

	loopCtx, loopCancel := context.WithCancel(ctx)
	defer loopCancel()

	// Heartbeat + 3-tier metrics loop
	go func() {
		hbTicker := time.NewTicker(15 * time.Second)
		mTicker := time.NewTicker(5 * time.Second)
		defer hbTicker.Stop()
		defer mTicker.Stop()
		for {
			select {
			case <-loopCtx.Done():
				return
			case <-hbTicker.C:
				r.sendHeartbeat(loopCtx, send)
			case <-mTicker.C:
				r.sendMetrics(loopCtx, send)
			}
		}
	}()

	// Real-time Docker Events watcher forwarding anomalies (OOM / die / unhealthy)
	go func() {
		for loopCtx.Err() == nil {
			_ = r.exec.Client().WatchContainerEvents(loopCtx, func(evt docker.ContainerEvent) {
				raw, _ := json.Marshal(evt)
				_ = send(hub.Envelope{Type: hub.MsgContainerEvent, Payload: raw})
			})
			select {
			case <-loopCtx.Done():
				return
			case <-time.After(5 * time.Second):
			}
		}
	}()

	defer func() {
		r.ptyMu.Lock()
		for id, p := range r.ptys {
			_ = p.Close()
			delete(r.ptys, id)
		}
		r.ptyMu.Unlock()
	}()

	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return err
		}
		var env hub.Envelope
		if err := json.Unmarshal(data, &env); err != nil {
			continue
		}
		go r.handleCommand(ctx, env, send)
	}
}

func (r *Runner) sendHeartbeat(ctx context.Context, send func(hub.Envelope) error) {
	info, ip, dockerAvail := r.collector.CollectSystemInfo(ctx)
	raw, _ := json.Marshal(hub.HeartbeatPayload{
		AgentVersion:    r.version,
		HostIP:          ip,
		DockerAvailable: dockerAvail,
		SystemInfo:      info,
	})
	_ = send(hub.Envelope{Type: hub.MsgHeartbeat, Payload: raw})
}

func (r *Runner) sendMetrics(ctx context.Context, send func(hub.Envelope) error) {
	hm := r.collector.CollectHost(ctx, "")
	cms := r.collector.CollectContainers(ctx, "")
	batch := hub.MetricsBatchPayload{
		Host:       &hm,
		Containers: cms,
	}
	if r.proxy != nil {
		am, smp := r.proxy.DrainMetrics("")
		batch.Apps = am
		batch.Samples = smp
	}
	raw, _ := json.Marshal(batch)
	_ = send(hub.Envelope{Type: hub.MsgMetricsBatch, Payload: raw})
}

func (r *Runner) handleCommand(ctx context.Context, env hub.Envelope, send func(hub.Envelope) error) {
	reply := func(res hub.CommandResultPayload) {
		raw, _ := json.Marshal(res)
		_ = send(hub.Envelope{
			Type:      hub.MsgCommandResult,
			RequestID: env.RequestID,
			Payload:   raw,
		})
	}

	switch env.Type {
	case hub.MsgSyncRoutes:
		var p hub.SyncRoutesPayload
		if err := json.Unmarshal(env.Payload, &p); err != nil || r.proxy == nil {
			return
		}
		for i := range p.Routes {
			if p.Routes[i].UpstreamURL == "" && p.Routes[i].Service != nil {
				if up, err := r.exec.ResolveServiceUpstream(ctx, p.Routes[i].Service, p.Routes[i].TargetService, p.Routes[i].TargetPort); err == nil {
					p.Routes[i].UpstreamURL = up
				}
			}
		}
		r.proxy.UpdateRoutes(p.Routes)

	case hub.MsgDeployService:
		var p hub.DeployServicePayload
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		opts := docker.DeployOptions{
			RegistryAuth:     p.RegistryAuth,
			OverrideImageTag: p.OverrideImageTag,
		}
		cid, tag, sha, err := r.exec.Deploy(ctx, &p.Service, p.DeploymentID, opts, func(line string) {
			raw, _ := json.Marshal(hub.DeployLogPayload{DeploymentID: p.DeploymentID, Line: line})
			_ = send(hub.Envelope{Type: hub.MsgDeployLog, Payload: raw})
		})
		if err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		reply(hub.CommandResultPayload{OK: true, ContainerID: cid, ImageTag: tag, CommitSHA: sha})

	case hub.MsgServiceAction:
		var p hub.ServiceActionPayload
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		if err := r.exec.ServiceAction(ctx, &p.Service, p.Action); err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		reply(hub.CommandResultPayload{OK: true})

	case hub.MsgListTasks:
		var p hub.ServiceActionPayload
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		tasks, err := r.exec.ListServiceTasks(ctx, &p.Service)
		if err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		data, _ := json.Marshal(tasks)
		reply(hub.CommandResultPayload{OK: true, Data: data})

	case hub.MsgFetchLogs:
		var p hub.FetchLogsPayload
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		var lines []string
		err := r.exec.StreamServiceLogs(ctx, &p.Service, p.Tail, false, func(line string) {
			lines = append(lines, line)
		})
		if err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		reply(hub.CommandResultPayload{OK: true, Lines: lines})

	case hub.MsgUpdateAgent:
		var p hub.UpdateAgentPayload
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		lines := make([]string, 0, 64)
		logf := func(line string) {
			if len(lines) < 100 {
				lines = append(lines, line)
			}
		}
		if err := r.updateSelf(ctx, p.Image, logf); err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error(), Lines: lines})
			return
		}
		reply(hub.CommandResultPayload{OK: true, Lines: lines, ImageTag: p.Image})

	case hub.MsgDiscoverApps:
		apps, err := r.exec.DiscoverHostApps(ctx)
		if err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		data, _ := json.Marshal(apps)
		reply(hub.CommandResultPayload{OK: true, Data: data})

	case hub.MsgRemoveAppSource:
		var p hub.RemoveAppSourcePayload
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		app := &docker.DiscoveredApp{
			Kind:           p.Kind,
			ContainerIDs:   p.ContainerIDs,
			SwarmServiceID: p.SwarmServiceID,
			SwarmName:      p.SwarmName,
		}
		if err := r.exec.RemoveDiscoveredApp(ctx, app); err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		reply(hub.CommandResultPayload{OK: true})

	case hub.MsgPruneNode:
		res, err := r.exec.Client().SystemPrune(ctx)
		if err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		data, _ := json.Marshal(res)
		reply(hub.CommandResultPayload{OK: true, Data: data})

	case hub.MsgTerminalOpen:
		var p hub.TerminalOpenPayload
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		cid, err := r.exec.ResolvePrimaryContainer(ctx, &p.Service, p.SubService)
		if err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		pty, err := r.exec.Client().StartExecPTY(ctx, cid, p.Shell)
		if err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		r.ptyMu.Lock()
		r.ptys[p.SessionID] = pty
		r.ptyMu.Unlock()
		reply(hub.CommandResultPayload{OK: true})

		go func(sessID string, sess *docker.PTYSession) {
			defer func() {
				r.ptyMu.Lock()
				delete(r.ptys, sessID)
				r.ptyMu.Unlock()
				_ = sess.Close()
				raw, _ := json.Marshal(hub.TerminalClosePayload{SessionID: sessID})
				_ = send(hub.Envelope{Type: hub.MsgTerminalClose, Payload: raw})
			}()
			buf := make([]byte, 4096)
			for {
				n, err := sess.Read(buf)
				if n > 0 {
					raw, _ := json.Marshal(hub.TerminalDataPayload{
						SessionID: sessID,
						DataB64:   base64.StdEncoding.EncodeToString(buf[:n]),
					})
					if sendErr := send(hub.Envelope{Type: hub.MsgTerminalData, Payload: raw}); sendErr != nil {
						return
					}
				}
				if err != nil {
					return
				}
			}
		}(p.SessionID, pty)

	case hub.MsgTerminalData:
		var p hub.TerminalDataPayload
		if err := json.Unmarshal(env.Payload, &p); err == nil {
			if raw, err := base64.StdEncoding.DecodeString(p.DataB64); err == nil {
				r.ptyMu.Lock()
				sess := r.ptys[p.SessionID]
				r.ptyMu.Unlock()
				if sess != nil {
					_, _ = sess.Write(raw)
				}
			}
		}

	case hub.MsgTerminalResize:
		var p hub.TerminalResizePayload
		if err := json.Unmarshal(env.Payload, &p); err == nil {
			r.ptyMu.Lock()
			sess := r.ptys[p.SessionID]
			r.ptyMu.Unlock()
			if sess != nil {
				_ = sess.Resize(ctx, p.Rows, p.Cols)
			}
		}

	case hub.MsgTerminalClose:
		var p hub.TerminalClosePayload
		if err := json.Unmarshal(env.Payload, &p); err == nil {
			r.ptyMu.Lock()
			sess := r.ptys[p.SessionID]
			delete(r.ptys, p.SessionID)
			r.ptyMu.Unlock()
			if sess != nil {
				_ = sess.Close()
			}
		}
	}
}
