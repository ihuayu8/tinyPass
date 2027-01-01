package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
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
	cfg           *config.Config
	version       string
	exec          *docker.Executor
	collector     *monitor.NodeCollector
	proxy         *proxy.Engine
	edgeForwarder *proxy.EdgeForwarder
	logger        *slog.Logger

	ptyMu sync.Mutex
	ptys  map[string]*docker.PTYSession
}

func NewRunner(cfg *config.Config, version string, exec *docker.Executor, p *proxy.Engine, logger *slog.Logger) *Runner {
	r := &Runner{
		cfg:       cfg,
		version:   version,
		exec:      exec,
		collector: monitor.NewNodeCollector(exec.Client()),
		proxy:     p,
		logger:    logger,
		ptys:      make(map[string]*docker.PTYSession),
	}
	if cfg != nil && cfg.SwarmMember {
		r.edgeForwarder = proxy.NewEdgeForwarder(cfg.HTTPAddr, cfg.HTTPSAddr, cfg.EdgeUpstreams, logger)
	}
	if p != nil && exec != nil {
		p.SetUpstreamResolver(func(rCtx context.Context, spec hub.ProxyRouteSpec) (string, error) {
			if spec.Service == nil {
				if spec.PeerNodeURL != "" {
					return spec.PeerNodeURL, nil
				}
				return "", fmt.Errorf("missing service metadata")
			}
			if up, err := exec.ResolveServiceUpstream(rCtx, spec.Service, spec.TargetService, spec.TargetPort); err == nil && up != "" {
				return up, nil
			}
			if spec.PeerNodeURL != "" {
				return spec.PeerNodeURL, nil
			}
			return "", fmt.Errorf("no routable upstream found for service %s", spec.Service.Name)
		})
	}
	return r
}

// Run maintains a resilient encrypted WebSocket connection to the Control Plane.
func (r *Runner) Run(ctx context.Context) error {
	if r.cfg.ServerURL == "" || r.cfg.NodeToken == "" {
		return fmt.Errorf("agent mode requires TINYPASS_SERVER_URL and TINYPASS_NODE_TOKEN")
	}

	// Proactively attach the agent container to any existing managed Swarm overlay network
	// so the built-in edge reverse proxy can immediately dial Swarm service containers.
	if !r.cfg.SwarmMember {
		go func() {
			nCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			if r.cfg.SwarmMode == "public" || r.cfg.SwarmMode == "private" {
				r.autoInitSwarmIfNeeded(nCtx, r.cfg.SwarmMode)
			}
			r.exec.Client().EnsureSelfConnectedToManagedNetworks(nCtx, r.cfg.NetworkName)
		}()
	}

	if r.cfg.EnableProxy && !r.cfg.SwarmMember && r.proxy != nil {
		go func() {
			if err := r.proxy.Start(ctx); err != nil {
				r.logger.Error("agent reverse proxy stopped", "err", err)
			}
		}()
	}
	if r.cfg.SwarmMember && r.edgeForwarder != nil {
		go r.edgeForwarder.Start(ctx)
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
	headers.Set(hub.HeaderAgentVersion, r.version)
	headers.Set(hub.HeaderAgentCapabilities, strings.Join(hub.AgentCapabilities(), ","))
	if r.cfg.SwarmMember {
		headers.Set(hub.HeaderAgentRole, "swarm-member")
		headers.Set(hub.HeaderClusterNodeID, r.cfg.ClusterNodeID)
		infoCtx, infoCancel := context.WithTimeout(ctx, 5*time.Second)
		if dinfo, err := r.exec.Client().Info(infoCtx); err == nil && dinfo != nil {
			if swID := strings.TrimSpace(dinfo.Swarm.NodeID); swID != "" {
				headers.Set(hub.HeaderSwarmNodeID, swID)
			}
			if hn := strings.TrimSpace(dinfo.Name); hn != "" {
				headers.Set(hub.HeaderSwarmHostname, hn)
			}
		}
		infoCancel()
		if headers.Get(hub.HeaderSwarmHostname) == "" && r.cfg.NodeName != "" {
			headers.Set(hub.HeaderSwarmHostname, r.cfg.NodeName)
		}
	}

	dialCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	conn, _, err := websocket.Dial(dialCtx, wsURL, &websocket.DialOptions{HTTPHeader: headers})
	cancel()
	if err != nil {
		return err
	}
	defer conn.Close(websocket.StatusNormalClosure, "")
	conn.SetReadLimit(64 * 1024 * 1024)

	r.logger.Info("agent connected to control plane", "url", wsURL)

	connCtx, connCancel := context.WithCancel(ctx)
	defer connCancel()

	var sendMu sync.Mutex
	send := func(env hub.Envelope) error {
		raw, err := json.Marshal(env)
		if err != nil {
			return err
		}
		sendMu.Lock()
		defer sendMu.Unlock()
		wCtx, wCancel := context.WithTimeout(connCtx, 15*time.Second)
		defer wCancel()
		if err := conn.Write(wCtx, websocket.MessageText, raw); err != nil {
			r.logger.Warn("agent ws write failed, resetting connection", "type", env.Type, "err", err)
			connCancel()
			_ = conn.CloseNow()
			return err
		}
		return nil
	}

	// WebSocket Ping keepalive to detect half-open connections through proxies/NAT quickly.
	go func() {
		pingTicker := time.NewTicker(25 * time.Second)
		defer pingTicker.Stop()
		for {
			select {
			case <-connCtx.Done():
				return
			case <-pingTicker.C:
				pCtx, pCancel := context.WithTimeout(connCtx, 10*time.Second)
				err := conn.Ping(pCtx)
				pCancel()
				if err != nil {
					r.logger.Warn("agent ws ping failed, reconnecting", "err", err)
					connCancel()
					_ = conn.CloseNow()
					return
				}
			}
		}
	}()

	// Heartbeat + 3-tier metrics loop (starts with immediate heartbeat & initial metrics sample).
	go func() {
		r.sendHeartbeat(connCtx, send)
		r.sendMetrics(connCtx, send)
		hbTicker := time.NewTicker(15 * time.Second)
		mTicker := time.NewTicker(5 * time.Second)
		defer hbTicker.Stop()
		defer mTicker.Stop()
		for {
			select {
			case <-connCtx.Done():
				return
			case <-hbTicker.C:
				r.sendHeartbeat(connCtx, send)
			case <-mTicker.C:
				r.sendMetrics(connCtx, send)
			}
		}
	}()

	// Real-time Docker Events watcher forwarding anomalies (OOM / die / unhealthy)
	go func() {
		for connCtx.Err() == nil {
			_ = r.exec.Client().WatchContainerEvents(connCtx, func(evt docker.ContainerEvent) {
				raw, _ := json.Marshal(evt)
				_ = send(hub.Envelope{Type: hub.MsgContainerEvent, Payload: raw})
			})
			select {
			case <-connCtx.Done():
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

	var logStreams sync.Map // request ID -> context.CancelFunc
	for {
		_, data, err := conn.Read(connCtx)
		if err != nil {
			return err
		}
		var env hub.Envelope
		if err := json.Unmarshal(data, &env); err != nil {
			continue
		}
		// Register before spawning a reader so a fast tab close cannot race
		// with stream startup. Dropping the connection cancels every reader.
		switch env.Type {
		case hub.MsgFollowLogs:
			streamCtx, stop := context.WithCancel(connCtx)
			logStreams.Store(env.RequestID, stop)
			go func() {
				defer logStreams.Delete(env.RequestID)
				defer stop()
				r.followLogs(streamCtx, env, send)
			}()
		case hub.MsgStopLogs:
			if cancel, ok := logStreams.LoadAndDelete(env.RequestID); ok {
				cancel.(context.CancelFunc)()
			}
		default:
			go r.handleCommand(connCtx, env, send)
		}
	}
}

func (r *Runner) sendHeartbeat(ctx context.Context, send func(hub.Envelope) error) {
	hbCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	info, ip, dockerAvail := r.collector.CollectSystemInfo(hbCtx)
	if r.edgeForwarder != nil {
		r.edgeForwarder.SetSelfIPs(ip, info.PublicIP, info.PrivateIP)
	}
	raw, _ := json.Marshal(hub.HeartbeatPayload{
		AgentVersion:    r.version,
		HostIP:          ip,
		ServerURL:       r.cfg.ServerURL,
		DockerAvailable: dockerAvail,
		SystemInfo:      info,
		Capabilities:    hub.AgentCapabilities(),
	})
	_ = send(hub.Envelope{Type: hub.MsgHeartbeat, Payload: raw})
}

func (r *Runner) sendMetrics(ctx context.Context, send func(hub.Envelope) error) {
	mCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	hm := r.collector.CollectHost(mCtx, "")
	cms := r.collector.CollectContainers(mCtx, "")
	batch := hub.MetricsBatchPayload{
		Host:       &hm,
		Containers: cms,
	}
	if r.proxy != nil {
		am, smp := r.proxy.DrainMetrics("")
		batch.Apps = am
		batch.Samples = smp
		batch.DomainTLS = r.proxy.AllCertificateStatuses()
	}
	raw, _ := json.Marshal(batch)
	_ = send(hub.Envelope{Type: hub.MsgMetricsBatch, Payload: raw})
}

func (r *Runner) applyRouteSyncPayload(ctx context.Context, p hub.SyncRoutesPayload) {
	if r.proxy == nil {
		return
	}
	acmeChanged := false
	if p.ACME != nil {
		acmeChanged = r.proxy.ConfigureACMEWithConfig(proxy.ACMEProviderConfig{
			Email:                 p.ACME.Email,
			Provider:              p.ACME.DNS01Provider,
			CFToken:               p.ACME.CFAPIToken,
			AliyunAccessKeyID:     p.ACME.AliyunAccessKeyID,
			AliyunAccessKeySecret: p.ACME.AliyunAccessKeySecret,
			TencentSecretID:       p.ACME.TencentSecretID,
			TencentSecretKey:      p.ACME.TencentSecretKey,
		})
	}
	for i := range p.Routes {
		if p.Routes[i].UpstreamURL == "" && p.Routes[i].Service != nil {
			if up, err := r.exec.ResolveServiceUpstream(ctx, p.Routes[i].Service, p.Routes[i].TargetService, p.Routes[i].TargetPort); err == nil {
				p.Routes[i].UpstreamURL = up
			} else if p.Routes[i].PeerNodeURL != "" {
				p.Routes[i].UpstreamURL = p.Routes[i].PeerNodeURL
			}
		}
	}
	r.proxy.UpdateRoutes(p.Routes)
	switch {
	case acmeChanged:
		r.proxy.RetryCertificateManagement()
	case len(p.RetryHosts) > 0:
		r.proxy.RetryHostCertificates(p.RetryHosts)
	case p.RetryPending:
		r.proxy.RetryPendingCertificates()
	}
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
	case hub.MsgPing:
		reply(hub.CommandResultPayload{OK: true})

	case hub.MsgSyncEdgeIngress:
		var p hub.EdgeIngressPayload
		if err := json.Unmarshal(env.Payload, &p); err != nil || r.edgeForwarder == nil {
			return
		}
		r.edgeForwarder.SetUpstreamsWithPorts(p.Upstreams, p.HTTPPort, p.HTTPSPort)

	case hub.MsgSyncRoutes:
		var p hub.SyncRoutesPayload
		if err := json.Unmarshal(env.Payload, &p); err != nil || r.proxy == nil {
			return
		}
		r.applyRouteSyncPayload(ctx, p)

	case hub.MsgRetryTLS:
		var p hub.SyncRoutesPayload
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		if !r.cfg.EnableProxy || r.proxy == nil {
			reply(hub.CommandResultPayload{
				OK:    false,
				Error: "远程节点未启用内置反向代理 (TINYPASS_ENABLE_PROXY=false)，无法签发 HTTPS 证书",
			})
			return
		}
		r.applyRouteSyncPayload(ctx, p)
		httpErr, httpsErr := r.proxy.ListenErrors()
		out := hub.RetryTLSResult{
			ProxyEnabled:     true,
			HTTPListenError:  httpErr,
			HTTPSListenError: httpsErr,
			AgentVersion:     r.version,
			Statuses:         r.proxy.AllCertificateStatuses(),
		}
		data, _ := json.Marshal(out)
		reply(hub.CommandResultPayload{OK: true, Data: data})

	case hub.MsgDeployService, hub.MsgDeployServiceWithBuildSecrets, hub.MsgDeployComposeRollback, hub.MsgDeployStorageVerified:
		var p hub.DeployServicePayload
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		opts := docker.DeployOptions{
			RegistryAuth:      p.RegistryAuth,
			ComposeRegistries: p.ComposeRegistries,
			OverrideImageTag:  p.OverrideImageTag,
			ComposeRollbackID: p.ComposeRollbackID,
			ConfigMounts:      p.ConfigMounts,
			StorageProof:      p.StorageProof,
			OnPhase: func(phase string) {
				raw, _ := json.Marshal(hub.DeployLogPayload{DeploymentID: p.DeploymentID, Phase: phase})
				_ = send(hub.Envelope{Type: hub.MsgDeployLog, Payload: raw})
			},
		}
		cid, tag, sha, err := r.exec.Deploy(ctx, &p.Service, p.DeploymentID, opts, func(line string) {
			raw, _ := json.Marshal(hub.DeployLogPayload{DeploymentID: p.DeploymentID, Line: line})
			_ = send(hub.Envelope{Type: hub.MsgDeployLog, Payload: raw})
		})
		if err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error(), ContainerID: cid, ImageTag: tag, CommitSHA: sha})
			return
		}
		reply(hub.CommandResultPayload{OK: true, ContainerID: cid, ImageTag: tag, CommitSHA: sha})

	case hub.MsgServiceAction, hub.MsgServiceActionStorageVerified:
		var p hub.ServiceActionPayload
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		if err := r.exec.ServiceActionWithAuth(docker.WithStorageProof(ctx, p.StorageProof), &p.Service, p.Action, p.RegistryAuth); err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		reply(hub.CommandResultPayload{OK: true})

	case hub.MsgStorageRequirements:
		var p hub.ServiceActionPayload
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		req, err := r.exec.Client().StorageRequirementForService(ctx, docker.ContainerNameForService(&p.Service))
		if err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		data, err := json.Marshal(req)
		if err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		reply(hub.CommandResultPayload{OK: true, Data: data})

	case hub.MsgStorageStatus:
		var p hub.ServiceActionPayload
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		expectStateful := p.Service.Type == "database" || len(p.Service.Volumes) > 0
		st, err := r.exec.Client().InspectStatefulStorageStatus(ctx, docker.ContainerNameForService(&p.Service), expectStateful, p.Service.ContainerID != "")
		if err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		data, err := json.Marshal(st)
		if err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		reply(hub.CommandResultPayload{OK: true, Data: data})

	case hub.MsgPinStorageNode:
		var p hub.PinStorageNodePayload
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		ownerInfo, err := r.exec.Client().PinSwarmServiceStorageNode(ctx, docker.ContainerNameForService(&p.Service), p.StorageNodeID, p.AllowRunningSwitch)
		if err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		data, err := json.Marshal(ownerInfo)
		if err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		reply(hub.CommandResultPayload{OK: true, Data: data})

	case hub.MsgVerifyStorage:
		var req docker.StorageRequirement
		if err := json.Unmarshal(env.Payload, &req); err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		if err := r.exec.Client().VerifyStorageRequirement(ctx, req); err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		reply(hub.CommandResultPayload{OK: true})

	case hub.MsgVerifyDeployment:
		var p hub.VerifyDeploymentPayload
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		if err := r.exec.VerifyDeploymentReadiness(ctx, &p.Service, p.DeploymentID); err != nil {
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
			if p.JobID != "" {
				raw, _ := json.Marshal(hub.DeployLogPayload{DeploymentID: p.JobID, Line: line})
				_ = send(hub.Envelope{Type: hub.MsgDeployLog, Payload: raw})
			}
		}
		if err := r.updateSelf(ctx, p.Image, logf); err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error(), Lines: lines})
			return
		}
		reply(hub.CommandResultPayload{OK: true, Lines: lines, ImageTag: p.Image})

	case hub.MsgDiscoverApps:
		scanCtx, cancel := context.WithTimeout(ctx, 50*time.Second)
		defer cancel()
		apps, err := r.exec.DiscoverHostApps(scanCtx)
		if err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		data, _ := json.Marshal(apps)
		reply(hub.CommandResultPayload{OK: true, Data: data})

	case hub.MsgStopAppSource, hub.MsgRemoveAppSource:
		var p hub.AppSourcePayload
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
		stopCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		if err := r.exec.StopDiscoveredApp(stopCtx, app, env.Type == hub.MsgRemoveAppSource); err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		reply(hub.CommandResultPayload{OK: true})

	case hub.MsgNetworkDiagnostics:
		var req docker.DiagnosticRequest
		if err := json.Unmarshal(env.Payload, &req); err != nil {
			reply(hub.CommandResultPayload{Error: err.Error()})
			return
		}
		checkCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		result, err := r.exec.Client().NetworkDiagnostics(checkCtx, req)
		if err != nil {
			reply(hub.CommandResultPayload{Error: err.Error()})
			return
		}
		data, _ := json.Marshal(result)
		reply(hub.CommandResultPayload{OK: true, Data: data})

	case hub.MsgSwarmInspect:
		sCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		info, err := r.exec.Client().InspectSwarmCluster(sCtx)
		if err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		data, _ := json.Marshal(info)
		reply(hub.CommandResultPayload{OK: true, Data: data})

	case hub.MsgSwarmAction:
		var req docker.SwarmActionRequest
		if err := json.Unmarshal(env.Payload, &req); err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		aCtx, cancel := context.WithTimeout(ctx, 35*time.Second)
		defer cancel()
		if strings.EqualFold(strings.TrimSpace(req.Action), "rejoin") && r.cfg.SwarmMember {
			if err := r.rejoinSwarmViaHelper(aCtx, req); err != nil {
				reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
				return
			}
			reply(hub.CommandResultPayload{OK: true})
			return
		}
		if err := r.exec.ExecuteSwarmAction(aCtx, req); err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		reply(hub.CommandResultPayload{OK: true})

	case hub.MsgWireGuardMesh:
		var req docker.WireGuardSetupRequest
		if err := json.Unmarshal(env.Payload, &req); err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		wCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()
		client := r.exec.Client()
		var (
			st  *docker.WireGuardNodeStatus
			err error
		)
		switch strings.ToLower(strings.TrimSpace(req.Action)) {
		case "up":
			st, err = client.ApplyWireGuardMesh(wCtx, r.cfg.AgentImage, req)
		case "down":
			if derr := client.TeardownWireGuardMesh(wCtx, r.cfg.AgentImage, req.InterfaceName); derr != nil {
				err = derr
			} else {
				iface, _ := docker.NormalizeWireGuardInterface(req.InterfaceName)
				st = &docker.WireGuardNodeStatus{InterfaceName: iface, Active: false}
			}
		case "status", "":
			st, err = client.InspectWireGuardStatus(wCtx, req.InterfaceName, req.VerifyPeers)
		default:
			err = fmt.Errorf("unsupported wireguard action %q", req.Action)
		}
		if err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		data, _ := json.Marshal(st)
		reply(hub.CommandResultPayload{OK: true, Data: data})

	case hub.MsgEnsureSwarmAgent:
		var req hub.EnsureSwarmAgentPayload
		if err := json.Unmarshal(env.Payload, &req); err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		aCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		if req.Remove {
			if err := r.exec.Client().RemoveSwarmNodeAgentService(aCtx, req.Spec.ServiceName); err != nil {
				reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
				return
			}
			reply(hub.CommandResultPayload{OK: true})
			return
		}
		if strings.TrimSpace(req.Spec.ServerURL) == "" {
			req.Spec.ServerURL = r.cfg.ServerURL
		}
		changed, err := r.exec.Client().EnsureSwarmNodeAgentService(aCtx, req.Spec)
		if err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		data, _ := json.Marshal(map[string]any{"changed": changed})
		reply(hub.CommandResultPayload{OK: true, Data: data})

	case hub.MsgPruneNode:
		var opts docker.PruneOptions
		if err := json.Unmarshal(env.Payload, &opts); err != nil || (!opts.PruneContainers && !opts.PruneImages && !opts.PruneBuildCache) {
			opts = docker.PruneOptions{PruneContainers: true, PruneImages: true}
		}
		res, err := r.exec.Client().SystemPruneWithOptions(ctx, opts)
		if err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		data, _ := json.Marshal(res)
		reply(hub.CommandResultPayload{OK: true, Data: data})

	case hub.MsgBackupVolumes:
		var p hub.BackupVolumesPayload
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: "invalid backup_volumes payload"})
			return
		}
		helperImg := strings.TrimSpace(p.HelperImage)
		if helperImg == "" {
			helperImg = r.cfg.AgentImage
		}
		bCtx, bCancel := context.WithTimeout(ctx, 10*time.Minute)
		defer bCancel()
		var buf bytes.Buffer
		manifest, err := r.exec.BackupServiceVolumes(bCtx, &p.Service, helperImg, &buf)
		if err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		if buf.Len() > 42*1024*1024 {
			reply(hub.CommandResultPayload{OK: false, Error: fmt.Sprintf("数据卷压缩包体积过大 (%d MB)，超过远端 Agent 单次传输上限 (42 MB)", buf.Len()/(1024*1024))})
			return
		}
		data, _ := json.Marshal(hub.BackupVolumesResult{
			ArchiveBase64: base64.StdEncoding.EncodeToString(buf.Bytes()),
			SizeBytes:     int64(buf.Len()),
			Manifest:      manifest,
		})
		reply(hub.CommandResultPayload{OK: true, Data: data})

	case hub.MsgRestoreVolumes:
		var p hub.RestoreVolumesPayload
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: "invalid restore_volumes payload"})
			return
		}
		raw, err := base64.StdEncoding.DecodeString(p.ArchiveBase64)
		if err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: "invalid archive_base64: " + err.Error()})
			return
		}
		tmpFile, err := os.CreateTemp("", "tp-vol-restore-*.tar.gz")
		if err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		tmpPath := tmpFile.Name()
		defer os.Remove(tmpPath)
		if _, err := tmpFile.Write(raw); err != nil {
			_ = tmpFile.Close()
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		_ = tmpFile.Close()
		helperImg := strings.TrimSpace(p.HelperImage)
		if helperImg == "" {
			helperImg = r.cfg.AgentImage
		}
		rCtx, rCancel := context.WithTimeout(ctx, 10*time.Minute)
		defer rCancel()
		if err := r.exec.RestoreServiceVolumes(rCtx, &p.Service, helperImg, tmpPath); err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		reply(hub.CommandResultPayload{OK: true})

	case hub.MsgBackupDatabase, hub.MsgBackupMongoScoped:
		var p hub.BackupDatabasePayload
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: "invalid backup_database payload"})
			return
		}
		bCtx, bCancel := context.WithTimeout(ctx, 10*time.Minute)
		defer bCancel()
		var buf bytes.Buffer
		if err := r.exec.BackupDatabase(bCtx, &p.Service, &buf); err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		if buf.Len() > 42*1024*1024 {
			reply(hub.CommandResultPayload{OK: false, Error: fmt.Sprintf("数据库备份压缩体积 (%d MB) 超过远端 Agent 单次传输上限 (42 MB)", buf.Len()/(1024*1024))})
			return
		}
		data, _ := json.Marshal(hub.BackupDatabaseResult{
			ArchiveBase64: base64.StdEncoding.EncodeToString(buf.Bytes()),
			SizeBytes:     int64(buf.Len()),
		})
		reply(hub.CommandResultPayload{OK: true, Data: data})

	case hub.MsgRestoreDatabase, hub.MsgRestoreDatabaseToEmpty, hub.MsgRestoreMongoScoped:
		var p hub.RestoreDatabasePayload
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: "invalid restore_database payload"})
			return
		}
		raw, err := base64.StdEncoding.DecodeString(p.ArchiveBase64)
		if err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: "invalid archive_base64: " + err.Error()})
			return
		}
		tmpFile, err := os.CreateTemp("", "tp-db-restore-*.gz")
		if err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		tmpPath := tmpFile.Name()
		defer os.Remove(tmpPath)
		if _, err := tmpFile.Write(raw); err != nil {
			_ = tmpFile.Close()
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		_ = tmpFile.Close()
		rCtx, rCancel := context.WithTimeout(ctx, 10*time.Minute)
		defer rCancel()
		if env.Type == hub.MsgRestoreDatabaseToEmpty {
			err = r.exec.RestoreDatabaseToEmpty(rCtx, &p.Service, tmpPath, p.SourceDatabase)
		} else {
			err = r.exec.RestoreDatabase(rCtx, &p.Service, tmpPath)
		}
		if err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		reply(hub.CommandResultPayload{OK: true})

	case hub.MsgRunCronJob:
		var p hub.RunCronJobPayload
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: "invalid run_cron_job payload"})
			return
		}
		timeout := p.Request.TimeoutSec
		if timeout <= 0 {
			timeout = 300
		}
		cCtx, cCancel := context.WithTimeout(ctx, time.Duration(timeout+30)*time.Second)
		defer cCancel()
		res, err := r.exec.RunCronJob(cCtx, p.Request)
		if err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		data, _ := json.Marshal(res)
		reply(hub.CommandResultPayload{OK: true, Data: data})

	case hub.MsgDockerResources:
		dCtx, dCancel := context.WithTimeout(ctx, 20*time.Second)
		defer dCancel()
		snap, err := r.exec.Client().ListDockerResources(dCtx)
		if err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		data, _ := json.Marshal(snap)
		reply(hub.CommandResultPayload{OK: true, Data: data})

	case hub.MsgDockerRemoveRes:
		var p hub.DockerRemoveResourcePayload
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: "invalid docker_remove_resource payload"})
			return
		}
		dCtx, dCancel := context.WithTimeout(ctx, 30*time.Second)
		defer dCancel()
		if err := r.exec.Client().RemoveDockerResource(dCtx, p.Kind, p.ID, p.Force); err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: err.Error()})
			return
		}
		reply(hub.CommandResultPayload{OK: true})

	case hub.MsgServiceFiles:
		var p hub.ServiceFilesPayload
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			reply(hub.CommandResultPayload{OK: false, Error: "invalid service_files payload"})
			return
		}
		fCtx, fCancel := context.WithTimeout(ctx, 30*time.Second)
		defer fCancel()
		res, err := r.exec.ManageServiceFiles(fCtx, &p.Service, p.Request)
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

	default:
		if env.RequestID != "" {
			reply(hub.CommandResultPayload{
				OK:    false,
				Error: fmt.Sprintf("agent v%s does not support command %q; please update the agent", r.version, env.Type),
			})
		}
	}
}
