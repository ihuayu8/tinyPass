package monitor

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/hub"
	"github.com/tinypass/tinypass/internal/store"
)

const (
	maxLivePoints = 720 // 1 hour of 5-second live points in RAM
	maxSamples    = 200 // recent 5xx / slow requests kept in memory
)

// ProxyTelemetrySource drains L7 metrics and slow/error request samples from the local Go reverse proxy.
type ProxyTelemetrySource interface {
	DrainMetrics(nodeID string) ([]store.AppMetric, []store.RequestSample)
}

// CertificateStatusSource is optionally implemented by the local reverse proxy so
// TLS status can be read straight from certmagic instead of dialing the public host.
type CertificateStatusSource interface {
	CertificateStatus(host string) (status string, expiresAt int64, lastErr string)
}

// LiveSnapshot is pushed over SSE and returned by the overview/monitoring APIs.
type LiveSnapshot struct {
	Timestamp    int64                       `json:"ts_sec"`
	Hosts        map[string]store.HostMetric `json:"hosts"`
	Containers   []store.ContainerMetric     `json:"containers"`
	Apps         []store.AppMetric           `json:"apps"`
	Samples      []store.RequestSample       `json:"samples"`
	ControlPlane *ControlPlaneMetric         `json:"control_plane,omitempty"`
}

// NotificationDispatcher abstracts global notification channel delivery (implemented by notify.Service).
type NotificationDispatcher interface {
	DispatchEvent(ctx context.Context, eventType, title, body, severity string)
	DispatchEventExcluding(ctx context.Context, eventType, excludeChannelID, title, body, severity string)
	DispatchByChannelID(ctx context.Context, channelID, title, body, severity string) error
}

// Service coordinates 3-tier monitoring (Host + Container + Application),
// real-time SSE broadcasting, 1-minute downsampling persistence, uptime probing, and alerting.
type Service struct {
	store        *store.Store
	localNodeID  string
	collector    *NodeCollector
	proxySrc     ProxyTelemetrySource
	notify       NotificationDispatcher
	controlPlane *ControlPlaneCollector
	version      string
	logger       *slog.Logger

	mu             sync.RWMutex
	hostRing       map[string][]store.HostMetric
	latestHost     map[string]store.HostMetric
	latestCont     map[string][]store.ContainerMetric        // nodeID -> latest containers
	contRing       map[string][]store.ContainerMetric        // containerID -> recent points
	appRing        map[string][]store.AppMetric              // domainID -> recent points
	latestApp      map[string]store.AppMetric                // domainID -> latest point
	latestTLS      map[string]map[string]hub.DomainTLSReport // nodeID -> host -> latest cert status
	certAlerted    map[string]int64                          // domainID -> last cert_expiring notification unix sec
	requestSamples []store.RequestSample
	trafficPrev    map[string]nodeTrafficCursor
	pendingTraffic map[string]map[int64]*store.HostTrafficBucket // nodeID -> hourTS -> unflushed delta

	subMu       sync.RWMutex
	subscribers map[chan LiveSnapshot]struct{}

	svcIndexMu      sync.RWMutex
	svcIndexUpdated time.Time
	svcIndex        []serviceMatchEntry

	onServiceHealed func(ctx context.Context, nodeID string)
}

type nodeTrafficCursor struct {
	ts      int64
	rxBytes uint64
	txBytes uint64
	hasRaw  bool
}

type serviceMatchEntry struct {
	serviceID   string
	nodeID      string
	containerID string
	swarmName   string
	composeProj string
}

func NewService(st *store.Store, localNodeID string, collector *NodeCollector, proxySrc ProxyTelemetrySource, version string, logger *slog.Logger) *Service {
	return &Service{
		store:        st,
		localNodeID:  localNodeID,
		collector:    collector,
		proxySrc:     proxySrc,
		controlPlane: NewControlPlaneCollector(version),
		version:      version,
		logger:       logger,
		hostRing:     make(map[string][]store.HostMetric),
		latestHost:   make(map[string]store.HostMetric),
		latestCont:   make(map[string][]store.ContainerMetric),
		contRing:     make(map[string][]store.ContainerMetric),
		appRing:      make(map[string][]store.AppMetric),
		latestApp:    make(map[string]store.AppMetric),
		latestTLS:      make(map[string]map[string]hub.DomainTLSReport),
		certAlerted:    make(map[string]int64),
		trafficPrev:    make(map[string]nodeTrafficCursor),
		pendingTraffic: make(map[string]map[int64]*store.HostTrafficBucket),
		subscribers:    make(map[chan LiveSnapshot]struct{}),
	}
}

// SetNotifyService registers the global notification dispatcher for alert rules and cert expiry events.
func (s *Service) SetNotifyService(n NotificationDispatcher) {
	s.mu.Lock()
	s.notify = n
	s.mu.Unlock()
}

// SetServiceHealedHook registers an optional callback invoked when live container telemetry
// reconciles a stale service status (e.g. "error") back to "running".
func (s *Service) SetServiceHealedHook(fn func(ctx context.Context, nodeID string)) {
	s.mu.Lock()
	s.onServiceHealed = fn
	s.mu.Unlock()
}

// ReconcileServiceStatuses heals services whose DB status is stale (e.g. "error" after a
// deployment readiness timeout) when live container telemetry confirms at least one container
// for that service is actively running on any cluster node.
func (s *Service) ReconcileServiceStatuses(ctx context.Context) int {
	if s.store == nil {
		return 0
	}
	s.mu.RLock()
	runningBySvc := make(map[string]bool)
	for _, list := range s.latestCont {
		for _, c := range list {
			if c.ServiceID != "" && strings.EqualFold(strings.TrimSpace(c.Status), "running") {
				runningBySvc[c.ServiceID] = true
			}
		}
	}
	healedHook := s.onServiceHealed
	s.mu.RUnlock()

	if len(runningBySvc) == 0 {
		return 0
	}
	svcs, err := s.store.ListAllServices(ctx, "")
	if err != nil {
		return 0
	}
	now := time.Now().Unix()
	healedNodes := make(map[string]bool)
	healedCount := 0
	for _, sv := range svcs {
		if !runningBySvc[sv.ID] {
			continue
		}
		// Never override active deployments or already-running services.
		if sv.Status == "running" || sv.Status == "deploying" || sv.Status == "pending_cleanup" || sv.Status == "reconciling" || sv.Status == "route_error" {
			continue
		}
		if sv.CurrentDeploymentID != "" {
			if dep, err := s.store.GetDeploymentByID(ctx, sv.CurrentDeploymentID); err == nil && dep.Status != "success" {
				continue
			}
		}
		// Respect a brief grace window after explicit manual stop while containers drain.
		if sv.Status == "stopped" && sv.UpdatedAt > 0 && now-sv.UpdatedAt < 20 {
			continue
		}
		if err := s.store.UpdateServiceRuntime(ctx, sv.ID, "running", sv.ContainerID, ""); err == nil {
			healedCount++
			healedNodes[sv.NodeID] = true
			if s.logger != nil {
				s.logger.Info("reconciled service status to running from live container telemetry",
					"service_id", sv.ID, "service", sv.Name, "previous_status", sv.Status, "node_id", sv.NodeID)
			}
		}
	}
	if healedHook != nil {
		for nodeID := range healedNodes {
			hCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
			healedHook(hCtx, nodeID)
			cancel()
		}
	}
	return healedCount
}

// ControlPlane returns the control-plane self-performance collector.
func (s *Service) ControlPlane() *ControlPlaneCollector {
	return s.controlPlane
}

// SubscriberCount returns the number of active SSE monitoring stream subscribers.
func (s *Service) SubscriberCount() int {
	s.subMu.RLock()
	defer s.subMu.RUnlock()
	return len(s.subscribers)
}

// Start launches 5s collection, 1m/5m/1h downsampling rollups, Docker events watcher, uptime & TLS probing, and pruning.
func (s *Service) Start(ctx context.Context) {
	s.collectLocal(ctx)

	sampleTicker := time.NewTicker(5 * time.Second)
	reconcileTicker := time.NewTicker(10 * time.Second)
	persistTicker := time.NewTicker(60 * time.Second)
	rollup5mTicker := time.NewTicker(5 * time.Minute)
	rollup1hTicker := time.NewTicker(1 * time.Hour)
	uptimeTicker := time.NewTicker(30 * time.Second)
	tlsTicker := time.NewTicker(30 * time.Second)

	// Real-time local Docker Events watcher for instant OOM / crash / unhealthy alerting
	if s.collector != nil && s.collector.docker != nil {
		go func() {
			for ctx.Err() == nil {
				_ = s.collector.docker.WatchContainerEvents(ctx, func(evt docker.ContainerEvent) {
					s.HandleContainerEvent(s.localNodeID, evt)
				})
				select {
				case <-ctx.Done():
					return
				case <-time.After(8 * time.Second):
				}
			}
		}()
	}

	go func() {
		defer sampleTicker.Stop()
		defer reconcileTicker.Stop()
		defer persistTicker.Stop()
		defer rollup5mTicker.Stop()
		defer rollup1hTicker.Stop()
		defer uptimeTicker.Stop()
		defer tlsTicker.Stop()

		for {
			select {
			case <-ctx.Done():
				fCtx, fCancel := context.WithTimeout(context.Background(), 3*time.Second)
				s.FlushPendingTraffic(fCtx)
				fCancel()
				return
			case <-sampleTicker.C:
				s.collectLocal(ctx)
			case <-reconcileTicker.C:
				rCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
				s.ReconcileServiceStatuses(rCtx)
				cancel()
			case <-persistTicker.C:
				s.persistRollup(ctx)
				s.evaluateAlerts(ctx)
			case <-rollup5mTicker.C:
				s.store.RollupMetrics(ctx, "1m", "5m", 300, 6*60)
			case <-rollup1hTicker.C:
				s.store.RollupMetrics(ctx, "5m", "1h", 3600, 65*60)
				retDays := 7
				if raw := s.store.GetSetting(ctx, "metrics_retention_days"); raw != "" {
					if v, err := strconv.Atoi(raw); err == nil && v >= 1 && v <= 90 {
						retDays = v
					}
				}
				s.store.PruneOldMetrics(ctx, retDays)
				if auditRetDays := s.store.GetAuditRetentionDays(ctx); auditRetDays > 0 {
					_, _ = s.store.PruneOldAuditLogs(ctx, auditRetDays)
				}
			case <-uptimeTicker.C:
				s.runUptimeProbes(ctx)
			case <-tlsTicker.C:
				s.checkDomainCertificates(ctx)
			}
		}
	}()
}

// HandleContainerEvent processes real-time Docker OOM / unexpected exit / unhealthy events immediately.
func (s *Service) HandleContainerEvent(nodeID string, evt docker.ContainerEvent) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var msg string
	switch evt.Action {
	case "oom":
		msg = fmt.Sprintf("Container %s on node %s was killed by OOM (Out Of Memory)", evt.ContainerName, nodeID)
	case "die":
		msg = fmt.Sprintf("Container %s on node %s exited unexpectedly (exit code %s)", evt.ContainerName, nodeID, evt.ExitCode)
	case "health_status":
		msg = fmt.Sprintf("Container %s on node %s became unhealthy", evt.ContainerName, nodeID)
	default:
		return
	}

	now := time.Now().Unix()
	alertEvt := &store.AlertEvent{
		RuleID:    "docker-event-" + evt.Action,
		RuleName:  "Docker Runtime Anomaly (" + evt.Action + ")",
		Scope:     "container",
		TargetID:  evt.ContainerName,
		Severity:  "critical",
		State:     "firing",
		Message:   msg,
		Value:     1,
		CreatedAt: now,
	}
	_ = s.store.RecordAlertEvent(ctx, alertEvt)

	// Dispatch to any enabled container_down / oom alert rules
	rules, err := s.store.ListAlertRules(ctx)
	if err != nil {
		return
	}
	notifiedAny := false
	for _, rule := range rules {
		if !rule.Enabled || rule.Scope != "container" || (rule.ChannelID == "" && rule.WebhookURL == "") {
			continue
		}
		if rule.MetricType != "container_down" && rule.MetricType != "restart_count" {
			continue
		}
		if rule.TargetID != "*" && rule.TargetID != evt.ServiceID && rule.TargetID != evt.ContainerID {
			continue
		}
		if rule.LastFiredAt > 0 && now-rule.LastFiredAt < int64(rule.CooldownSec) {
			continue
		}
		_ = s.store.MarkAlertRuleFired(ctx, rule.ID, now)
		notifiedAny = true
		s.dispatchRuleNotification(rule, *alertEvt)
	}
	if !notifiedAny && s.notify != nil {
		s.notify.DispatchEvent(ctx, "alert_fired", alertEvt.RuleName, alertEvt.Message, alertEvt.Severity)
	}
}

func (s *Service) dispatchRuleNotification(rule store.AlertRule, evt store.AlertEvent) {
	s.mu.RLock()
	notifier := s.notify
	s.mu.RUnlock()

	if rule.ChannelID != "" && notifier != nil {
		go func() {
			nCtx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			_ = notifier.DispatchByChannelID(nCtx, rule.ChannelID, evt.RuleName, evt.Message, evt.Severity)
		}()
		notifier.DispatchEventExcluding(context.Background(), "alert_fired", rule.ChannelID, evt.RuleName, evt.Message, evt.Severity)
		return
	}
	if rule.WebhookURL != "" {
		go dispatchAlertWebhook(rule, evt)
	}
	if notifier != nil {
		notifier.DispatchEvent(context.Background(), "alert_fired", evt.RuleName, evt.Message, evt.Severity)
	}
}

func (s *Service) maybeNotifyCertExpiring(ctx context.Context, d store.Domain, status string, exp int64) {
	if status != "expiring" || exp <= 0 {
		return
	}
	now := time.Now().Unix()
	s.mu.Lock()
	notifier := s.notify
	if last, ok := s.certAlerted[d.ID]; ok && now-last < 24*3600 {
		s.mu.Unlock()
		return
	}
	s.certAlerted[d.ID] = now
	s.mu.Unlock()
	if notifier == nil {
		return
	}
	daysLeft := int((exp - now) / 86400)
	if daysLeft < 0 {
		daysLeft = 0
	}
	notifier.DispatchEvent(
		ctx,
		"cert_expiring",
		fmt.Sprintf("域名证书即将过期：%s", d.Host),
		fmt.Sprintf("域名 %s 的 TLS 证书将于 %s 过期（剩余约 %d 天），请检查自动续签或更新自定义证书。",
			d.Host, time.Unix(exp, 0).Format("2006-01-02 15:04"), daysLeft),
		"warning",
	)
}

// RefreshDomainCertificates immediately refreshes TLS certificate statuses for all HTTPS domains.
func (s *Service) RefreshDomainCertificates(ctx context.Context) {
	s.checkDomainCertificates(ctx)
}

func (s *Service) reportedDomainTLS(nodeID, host string) (hub.DomainTLSReport, bool) {
	host = strings.ToLower(strings.TrimSpace(host))
	s.mu.RLock()
	defer s.mu.RUnlock()
	if byHost, ok := s.latestTLS[nodeID]; ok {
		if rep, exists := byHost[host]; exists {
			return rep, true
		}
	}
	// If another peer node in the cluster holds an active/expiring cert for this host, prefer it.
	for nid, byHost := range s.latestTLS {
		if nid == nodeID {
			continue
		}
		if rep, exists := byHost[host]; exists && (rep.Status == "active" || rep.Status == "expiring") {
			return rep, true
		}
	}
	return hub.DomainTLSReport{}, false
}

func (s *Service) checkDomainCertificates(ctx context.Context) {
	domains, err := s.store.ListDomainsByNode(ctx, "")
	if err != nil {
		return
	}
	certSrc, _ := s.proxySrc.(CertificateStatusSource)

	persistIfChanged := func(d store.Domain, status string, exp int64, errMsg string) {
		if status == "" {
			status = "pending"
		}
		if status == "active" || status == "expiring" {
			errMsg = ""
		}
		if status == "expiring" {
			s.maybeNotifyCertExpiring(ctx, d, status, exp)
		}
		if status != d.TLSStatus || exp != d.TLSExpiresAt || errMsg != d.TLSLastError {
			_ = s.store.UpdateDomainTLSWithError(ctx, d.ID, status, exp, errMsg)
		}
	}

	now := time.Now().Unix()
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for _, d := range domains {
		if !d.HTTPSEnabled {
			continue
		}

		// Local domains: read certmagic state directly first.
		if d.NodeID == s.localNodeID {
			if certSrc != nil {
				status, exp, lastErr := certSrc.CertificateStatus(d.Host)
				if status == "active" || status == "expiring" {
					persistIfChanged(d, status, exp, "")
					continue
				}
				// Check if a peer cluster node already reports an active cert for this host.
				if rep, ok := s.reportedDomainTLS(d.NodeID, d.Host); ok && (rep.Status == "active" || rep.Status == "expiring") {
					persistIfChanged(d, rep.Status, rep.ExpiresAt, "")
					continue
				}
				wg.Add(1)
				sem <- struct{}{}
				go func(d store.Domain, fallbackStatus, fallbackErr string) {
					defer wg.Done()
					defer func() { <-sem }()
					if pStatus, pExp, probeErr, ok := probeDomainTLS(d.Host); ok {
						persistIfChanged(d, pStatus, pExp, "")
						return
					} else if fallbackErr == "" && d.UpdatedAt > 0 && now-d.UpdatedAt >= 45 {
						fallbackErr = probeErr
					}
					persistIfChanged(d, fallbackStatus, 0, fallbackErr)
				}(d, status, lastErr)
				continue
			}
			// Control-plane-only mode (TINYPASS_ENABLE_PROXY=false) with domain bound to local node.
			if rep, ok := s.reportedDomainTLS(d.NodeID, d.Host); ok && (rep.Status == "active" || rep.Status == "expiring") {
				persistIfChanged(d, rep.Status, rep.ExpiresAt, "")
				continue
			}
			wg.Add(1)
			sem <- struct{}{}
			go func(d store.Domain) {
				defer wg.Done()
				defer func() { <-sem }()
				if pStatus, pExp, _, ok := probeDomainTLS(d.Host); ok {
					persistIfChanged(d, pStatus, pExp, "")
					return
				}
				persistIfChanged(d, "error", 0, "当前控制面未启用内置反向代理 (TINYPASS_ENABLE_PROXY=false)，无法签发 HTTPS 证书")
			}(d)
			continue
		}

		// Remote node: prefer live CertMagic status reported by the remote node agent (instant active/error + reason),
		// falling back to probing the public TLS endpoint when not yet active.
		if rep, ok := s.reportedDomainTLS(d.NodeID, d.Host); ok {
			if rep.Status == "active" || rep.Status == "expiring" {
				persistIfChanged(d, rep.Status, rep.ExpiresAt, "")
				continue
			}
			wg.Add(1)
			sem <- struct{}{}
			go func(d store.Domain, r hub.DomainTLSReport) {
				defer wg.Done()
				defer func() { <-sem }()
				if pStatus, pExp, probeErr, ok := probeDomainTLS(d.Host); ok {
					persistIfChanged(d, pStatus, pExp, "")
					return
				} else if r.Error == "" && d.UpdatedAt > 0 && now-d.UpdatedAt >= 45 {
					r.Error = probeErr
				}
				persistIfChanged(d, r.Status, r.ExpiresAt, r.Error)
			}(d, rep)
			continue
		}

		// Legacy remote node without DomainTLS reporting (or agent proxy disabled): probe the public TLS endpoint.
		wg.Add(1)
		sem <- struct{}{}
		go func(d store.Domain) {
			defer wg.Done()
			defer func() { <-sem }()
			if status, exp, probeErr, ok := probeDomainTLS(d.Host); ok {
				persistIfChanged(d, status, exp, "")
				return
			} else if d.UpdatedAt > 0 && now-d.UpdatedAt >= 45 {
				msg := probeErr
				if msg != "" {
					msg += "（目标节点未上报证书状态，请确认节点 Agent 已更新至最新版本且 80/443 端口正常监听）"
				} else {
					msg = "目标节点未上报证书状态，请确认节点 Agent 已更新至最新版本且 80/443 端口正常监听"
				}
				persistIfChanged(d, "error", 0, msg)
			}
		}(d)
	}
	wg.Wait()
}

func probeDomainTLS(host string) (string, int64, string, bool) {
	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 4 * time.Second}, "tcp", net.JoinHostPort(host, "443"), &tls.Config{ServerName: host})
	if err != nil {
		return "", 0, summarizeTLSProbeError(err), false
	}
	certs := conn.ConnectionState().PeerCertificates
	_ = conn.Close()
	if len(certs) == 0 {
		return "", 0, "443 端口未返回有效 TLS 证书", false
	}
	exp := certs[0].NotAfter.Unix()
	if time.Until(certs[0].NotAfter) < 7*24*time.Hour {
		return "expiring", exp, "", true
	}
	return "active", exp, "", true
}

func summarizeTLSProbeError(err error) string {
	if err == nil {
		return ""
	}
	raw := strings.TrimSpace(err.Error())
	low := strings.ToLower(raw)
	switch {
	case strings.Contains(low, "connection refused"):
		return "443 端口连接被拒绝 (connection refused)，请检查节点反代或边缘转发器及防火墙/安全组"
	case strings.Contains(low, "i/o timeout") || strings.Contains(low, "deadline exceeded"):
		return "443 端口连接超时，请检查服务器安全组/防火墙是否放行 80 与 443 端口"
	case strings.Contains(low, "no such host"):
		return "域名 DNS 解析未生效 (no such host)"
	case strings.Contains(low, "tls: internal error") || strings.Contains(low, "unrecognized name"):
		return "节点已监听 443 但尚未签发该域名证书 (" + raw + ")"
	default:
		return "HTTPS 探测失败: " + raw
	}
}

func (s *Service) evictNodeTelemetry(nodeID string) {
	s.mu.Lock()
	_, hadHost := s.latestHost[nodeID]
	_, hadRing := s.hostRing[nodeID]
	_, hadCont := s.latestCont[nodeID]
	if hadHost {
		delete(s.latestHost, nodeID)
	}
	if hadRing {
		delete(s.hostRing, nodeID)
	}
	if hadCont {
		delete(s.latestCont, nodeID)
	}
	s.mu.Unlock()
	if hadHost || hadRing || hadCont {
		s.broadcast(s.Snapshot())
	}
}

func (s *Service) collectLocal(ctx context.Context) {
	cCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	// Always sample tinyPass control-plane self-performance (even in control-plane-only mode).
	if s.controlPlane != nil {
		s.controlPlane.Collect(time.Now())
	}

	// Keep local node metadata fresh
	info, ip, dockerAvail := s.collector.CollectSystemInfo(cCtx)
	_ = s.store.UpdateNodeHeartbeat(cCtx, s.localNodeID, "online", ip, s.version, info, dockerAvail)

	// When running in control-plane-only mode (no usable local Docker engine),
	// hide local host metrics from cluster snapshots so overview/monitoring focus on worker nodes.
	if !dockerAvail {
		s.evictNodeTelemetry(s.localNodeID)
		s.broadcast(s.Snapshot())
		return
	}

	hostMetric := s.collector.CollectHost(cCtx, s.localNodeID)
	containers := s.collector.CollectContainers(cCtx, s.localNodeID)

	var apps []store.AppMetric
	var samples []store.RequestSample
	if s.proxySrc != nil {
		apps, samples = s.proxySrc.DrainMetrics(s.localNodeID)
	}

	s.IngestNodeBatch(s.localNodeID, hub.MetricsBatchPayload{
		Host:       &hostMetric,
		Containers: containers,
		Apps:       apps,
		Samples:    samples,
	})
}

// resolveContainerServiceID recovers the owning tinyPass service ID for containers
// whose Docker labels did not include tinypass.service_id (e.g. legacy/existing Compose stacks
// or workloads reported by older remote Agents).
func (s *Service) resolveContainerServiceID(nodeID, containerID, containerName string) string {
	if s.store == nil {
		return ""
	}
	entries := s.cachedServiceIndex()
	if len(entries) == 0 {
		return ""
	}
	cleanName := strings.TrimPrefix(strings.TrimSpace(containerName), "/")

	match := func(sameNodeOnly bool) string {
		for _, e := range entries {
			if sameNodeOnly && e.nodeID != nodeID {
				continue
			}
			if containerID != "" && e.containerID != "" && containerID == e.containerID {
				return e.serviceID
			}
			if cleanName == "" {
				continue
			}
			if e.swarmName != "" && (cleanName == e.swarmName || strings.HasPrefix(cleanName, e.swarmName+".")) {
				return e.serviceID
			}
			if e.composeProj != "" && (strings.HasPrefix(cleanName, e.composeProj+"-") || strings.HasPrefix(cleanName, e.composeProj+"_")) {
				return e.serviceID
			}
		}
		return ""
	}
	if id := match(true); id != "" {
		return id
	}
	return match(false)
}

func (s *Service) cachedServiceIndex() []serviceMatchEntry {
	now := time.Now()
	s.svcIndexMu.RLock()
	if !s.svcIndexUpdated.IsZero() && now.Sub(s.svcIndexUpdated) < 8*time.Second {
		entries := s.svcIndex
		s.svcIndexMu.RUnlock()
		return entries
	}
	s.svcIndexMu.RUnlock()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	svcs, err := s.store.ListAllServices(ctx, "")
	if err != nil {
		s.svcIndexMu.RLock()
		entries := s.svcIndex
		s.svcIndexMu.RUnlock()
		return entries
	}
	next := make([]serviceMatchEntry, 0, len(svcs))
	for i := range svcs {
		sv := &svcs[i]
		next = append(next, serviceMatchEntry{
			serviceID:   sv.ID,
			nodeID:      sv.NodeID,
			containerID: sv.ContainerID,
			swarmName:   docker.ContainerNameForService(sv),
			composeProj: docker.ComposeProjectName(sv),
		})
	}
	s.svcIndexMu.Lock()
	s.svcIndex = next
	s.svcIndexUpdated = now
	s.svcIndexMu.Unlock()
	return next
}

// IngestNodeBatch stores telemetry from either the local node or any remote Agent.
func (s *Service) IngestNodeBatch(nodeID string, batch hub.MetricsBatchPayload) {
	// Resolve missing ServiceIDs before taking the metrics lock so DB lookups never block readers.
	if len(batch.Containers) > 0 {
		resolved := make([]store.ContainerMetric, len(batch.Containers))
		copy(resolved, batch.Containers)
		for i := range resolved {
			if resolved[i].ServiceID == "" {
				resolved[i].ServiceID = s.resolveContainerServiceID(nodeID, resolved[i].ContainerID, resolved[i].ContainerName)
			}
		}
		batch.Containers = resolved
	}

	s.mu.Lock()
	if batch.Host != nil {
		h := *batch.Host
		h.NodeID = nodeID
		if h.Timestamp <= 0 {
			h.Timestamp = time.Now().Unix()
		}
		s.latestHost[nodeID] = h
		ring := append(s.hostRing[nodeID], h)
		if len(ring) > maxLivePoints {
			ring = ring[len(ring)-maxLivePoints:]
		}
		s.hostRing[nodeID] = ring
		s.recordHostTrafficLocked(nodeID, h)
	}

	if batch.Containers != nil {
		list := make([]store.ContainerMetric, len(batch.Containers))
		for i, c := range batch.Containers {
			c.NodeID = nodeID
			list[i] = c
			ring := append(s.contRing[c.ContainerID], c)
			if len(ring) > maxLivePoints {
				ring = ring[len(ring)-maxLivePoints:]
			}
			s.contRing[c.ContainerID] = ring
		}
		s.latestCont[nodeID] = list
	}

	for _, a := range batch.Apps {
		a.NodeID = nodeID
		s.latestApp[a.DomainID] = a
		ring := append(s.appRing[a.DomainID], a)
		if len(ring) > maxLivePoints {
			ring = ring[len(ring)-maxLivePoints:]
		}
		s.appRing[a.DomainID] = ring
	}

	if len(batch.Samples) > 0 {
		s.requestSamples = append(s.requestSamples, batch.Samples...)
		if len(s.requestSamples) > maxSamples {
			s.requestSamples = s.requestSamples[len(s.requestSamples)-maxSamples:]
		}
	}
	if len(batch.DomainTLS) > 0 {
		byHost := make(map[string]hub.DomainTLSReport, len(batch.DomainTLS))
		for _, rep := range batch.DomainTLS {
			h := strings.ToLower(strings.TrimSpace(rep.Host))
			if h != "" {
				rep.Host = h
				byHost[h] = rep
			}
		}
		s.latestTLS[nodeID] = byHost
	}
	s.mu.Unlock()

	s.broadcast(s.Snapshot())
}

// ContainerStartTime also works for recently stopped tasks while their samples
// are still available. Stopped containers have no new inspect data.
func (s *Service) ContainerStartTime(containerID string) string {
	if containerID == "" {
		return ""
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	points := s.contRing[containerID]
	for i := len(points) - 1; i >= 0; i-- {
		if points[i].StartedAt != "" {
			return points[i].StartedAt
		}
	}
	return ""
}

// Snapshot returns the current live state across all nodes, containers, and applications.
func (s *Service) Snapshot() LiveSnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()

	hosts := make(map[string]store.HostMetric, len(s.latestHost))
	for k, v := range s.latestHost {
		hosts[k] = v
	}
	var containers []store.ContainerMetric
	for _, list := range s.latestCont {
		containers = append(containers, list...)
	}
	sort.Slice(containers, func(i, j int) bool {
		if containers[i].CPUPct != containers[j].CPUPct {
			return containers[i].CPUPct > containers[j].CPUPct
		}
		return containers[i].MemBytes > containers[j].MemBytes
	})
	apps := make([]store.AppMetric, 0, len(s.latestApp))
	for _, a := range s.latestApp {
		apps = append(apps, a)
	}
	samples := make([]store.RequestSample, len(s.requestSamples))
	copy(samples, s.requestSamples)
	// Newest first
	for i, j := 0, len(samples)-1; i < j; i, j = i+1, j-1 {
		samples[i], samples[j] = samples[j], samples[i]
	}

	var cpMetric *ControlPlaneMetric
	if s.controlPlane != nil {
		cpMetric = s.controlPlane.Latest()
	}

	return LiveSnapshot{
		Timestamp:    time.Now().Unix(),
		Hosts:        hosts,
		Containers:   containers,
		Apps:         apps,
		Samples:      samples,
		ControlPlane: cpMetric,
	}
}

// LiveHostSeries returns recent 5s host points from memory for a node.
func (s *Service) LiveHostSeries(nodeID string, sinceSec int64) []store.HostMetric {
	s.mu.RLock()
	defer s.mu.RUnlock()
	src := s.hostRing[nodeID]
	out := make([]store.HostMetric, 0, len(src))
	for _, p := range src {
		if p.Timestamp >= sinceSec {
			out = append(out, p)
		}
	}
	return out
}

// LiveContainerSeries returns recent 5s container points for a service or container ID.
// When querying by serviceID, concurrent replica containers at the same timestamp are aggregated
// and stopped/exited historical task containers are excluded whenever running containers exist.
func (s *Service) LiveContainerSeries(serviceID, containerID string, sinceSec int64) []store.ContainerMetric {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []store.ContainerMetric
	if containerID != "" {
		for _, p := range s.contRing[containerID] {
			if p.Timestamp >= sinceSec {
				out = append(out, p)
			}
		}
		return out
	}
	for _, ring := range s.contRing {
		for _, p := range ring {
			if p.ServiceID == serviceID && p.Timestamp >= sinceSec {
				out = append(out, p)
			}
		}
	}
	return AggregateServiceContainerSeries(out)
}

// AggregateServiceContainerSeries merges per-container samples of a single service by timestamp,
// preferring running containers over exited/shutdown task containers at each bucket.
func AggregateServiceContainerSeries(points []store.ContainerMetric) []store.ContainerMetric {
	if len(points) == 0 {
		return nil
	}
	byTS := make(map[int64][]store.ContainerMetric, len(points))
	timestamps := make([]int64, 0, len(points))
	for _, p := range points {
		if _, ok := byTS[p.Timestamp]; !ok {
			timestamps = append(timestamps, p.Timestamp)
		}
		byTS[p.Timestamp] = append(byTS[p.Timestamp], p)
	}
	sort.Slice(timestamps, func(i, j int) bool { return timestamps[i] < timestamps[j] })

	out := make([]store.ContainerMetric, 0, len(timestamps))
	for _, ts := range timestamps {
		group := byTS[ts]
		var running []store.ContainerMetric
		for _, g := range group {
			if g.Status == "running" {
				running = append(running, g)
			}
		}
		chosen := running
		if len(chosen) == 0 {
			chosen = group
		}
		if len(chosen) == 1 {
			out = append(out, chosen[0])
			continue
		}
		agg := chosen[0]
		agg.CPUPct = 0
		agg.MemBytes = 0
		agg.MemLimitBytes = 0
		agg.NetRxBps = 0
		agg.NetTxBps = 0
		agg.BlockReadBps = 0
		agg.BlockWriteBps = 0
		agg.PIDs = 0
		agg.RestartCount = 0
		for _, c := range chosen {
			agg.CPUPct += c.CPUPct
			agg.MemBytes += c.MemBytes
			agg.MemLimitBytes += c.MemLimitBytes
			agg.NetRxBps += c.NetRxBps
			agg.NetTxBps += c.NetTxBps
			agg.BlockReadBps += c.BlockReadBps
			agg.BlockWriteBps += c.BlockWriteBps
			agg.PIDs += c.PIDs
			agg.RestartCount += c.RestartCount
		}
		agg.CPUPct = round2(agg.CPUPct)
		agg.NetRxBps = round2(agg.NetRxBps)
		agg.NetTxBps = round2(agg.NetTxBps)
		agg.BlockReadBps = round2(agg.BlockReadBps)
		agg.BlockWriteBps = round2(agg.BlockWriteBps)
		if agg.MemLimitBytes > 0 {
			agg.MemPct = round2(float64(agg.MemBytes) / float64(agg.MemLimitBytes) * 100.0)
		}
		out = append(out, agg)
	}
	return out
}

// LiveAppSeries returns recent 5s L7 app metrics filtered by optional serviceID.
func (s *Service) LiveAppSeries(serviceID string, sinceSec int64) []store.AppMetric {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []store.AppMetric
	for _, ring := range s.appRing {
		for _, p := range ring {
			if p.Timestamp < sinceSec {
				continue
			}
			if serviceID != "" && p.ServiceID != serviceID {
				continue
			}
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Timestamp < out[j].Timestamp })
	return out
}

// RecentSamples returns recent slow/5xx samples filtered by optional serviceID.
func (s *Service) RecentSamples(serviceID string, limit int) []store.RequestSample {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if limit <= 0 {
		limit = 50
	}
	out := make([]store.RequestSample, 0, limit)
	for i := len(s.requestSamples) - 1; i >= 0 && len(out) < limit; i-- {
		smp := s.requestSamples[i]
		if serviceID != "" && smp.ServiceID != serviceID {
			continue
		}
		out = append(out, smp)
	}
	return out
}

// Subscribe registers a live telemetry channel for SSE clients.
func (s *Service) Subscribe() (chan LiveSnapshot, func()) {
	ch := make(chan LiveSnapshot, 4)
	s.subMu.Lock()
	s.subscribers[ch] = struct{}{}
	s.subMu.Unlock()
	return ch, func() {
		s.subMu.Lock()
		delete(s.subscribers, ch)
		s.subMu.Unlock()
	}
}

func (s *Service) broadcast(snap LiveSnapshot) {
	s.subMu.RLock()
	defer s.subMu.RUnlock()
	for ch := range s.subscribers {
		select {
		case ch <- snap:
		default:
		}
	}
}

// persistRollup writes 1-minute downsampled host, container, and app metrics to SQLite/PostgreSQL.
func (s *Service) persistRollup(ctx context.Context) {
	nowBucket := (time.Now().Unix() / 60) * 60
	snap := s.Snapshot()

	for _, hm := range snap.Hosts {
		hm.Timestamp = nowBucket
		hm.Granularity = "1m"
		_ = s.store.InsertHostMetric(ctx, hm)
	}
	for _, cm := range snap.Containers {
		cm.Timestamp = nowBucket
		cm.Granularity = "1m"
		_ = s.store.InsertContainerMetric(ctx, cm)
	}
	for _, am := range snap.Apps {
		am.Timestamp = nowBucket
		am.Granularity = "1m"
		_ = s.store.InsertAppMetric(ctx, am)
	}
	s.FlushPendingTraffic(ctx)
}

func (s *Service) recordHostTrafficLocked(nodeID string, h store.HostMetric) {
	ts := h.Timestamp
	if ts <= 0 {
		ts = time.Now().Unix()
	}
	hasRaw := h.NetRxBytes > 0 || h.NetTxBytes > 0
	var deltaRx, deltaTx uint64

	if prev, ok := s.trafficPrev[nodeID]; ok {
		dt := ts - prev.ts
		if dt < 0 {
			dt = 0
		}
		if hasRaw && prev.hasRaw {
			if h.NetRxBytes >= prev.rxBytes {
				deltaRx = h.NetRxBytes - prev.rxBytes
			} else if h.NetRxBytes < 50*1024*1024*1024 {
				// Counter reset after reboot/NIC restart.
				deltaRx = h.NetRxBytes
			}
			if h.NetTxBytes >= prev.txBytes {
				deltaTx = h.NetTxBytes - prev.txBytes
			} else if h.NetTxBytes < 50*1024*1024*1024 {
				deltaTx = h.NetTxBytes
			}
		} else if dt > 0 && dt <= 120 {
			// Legacy agent without cumulative byte counters: integrate live rate over sample interval.
			if h.NetRxBps > 0 {
				deltaRx = uint64(h.NetRxBps * float64(dt))
			}
			if h.NetTxBps > 0 {
				deltaTx = uint64(h.NetTxBps * float64(dt))
			}
		}
	}
	s.trafficPrev[nodeID] = nodeTrafficCursor{
		ts:      ts,
		rxBytes: h.NetRxBytes,
		txBytes: h.NetTxBytes,
		hasRaw:  hasRaw,
	}

	if deltaRx == 0 && deltaTx == 0 && h.NetRxBps <= 0 && h.NetTxBps <= 0 {
		return
	}
	hourTS := (ts / 3600) * 3600
	byHour := s.pendingTraffic[nodeID]
	if byHour == nil {
		byHour = make(map[int64]*store.HostTrafficBucket)
		s.pendingTraffic[nodeID] = byHour
	}
	b := byHour[hourTS]
	if b == nil {
		b = &store.HostTrafficBucket{NodeID: nodeID, HourTS: hourTS}
		byHour[hourTS] = b
	}
	b.RxBytes += deltaRx
	b.TxBytes += deltaTx
	if h.NetRxBps > b.PeakRxBps {
		b.PeakRxBps = h.NetRxBps
	}
	if h.NetTxBps > b.PeakTxBps {
		b.PeakTxBps = h.NetTxBps
	}
}

// FlushPendingTraffic writes accumulated in-memory hourly traffic deltas to persistent storage.
func (s *Service) FlushPendingTraffic(ctx context.Context) {
	if s.store == nil {
		return
	}
	s.mu.Lock()
	if len(s.pendingTraffic) == 0 {
		s.mu.Unlock()
		return
	}
	batch := make([]store.HostTrafficBucket, 0)
	for _, byHour := range s.pendingTraffic {
		for _, b := range byHour {
			batch = append(batch, *b)
		}
	}
	s.pendingTraffic = make(map[string]map[int64]*store.HostTrafficBucket)
	s.mu.Unlock()

	for _, b := range batch {
		if err := s.store.AddHostTrafficHourly(ctx, b); err != nil {
			// Restore failed bucket into memory so deltas are not lost.
			s.mu.Lock()
			byHour := s.pendingTraffic[b.NodeID]
			if byHour == nil {
				byHour = make(map[int64]*store.HostTrafficBucket)
				s.pendingTraffic[b.NodeID] = byHour
			}
			cur := byHour[b.HourTS]
			if cur == nil {
				cp := b
				byHour[b.HourTS] = &cp
			} else {
				cur.RxBytes += b.RxBytes
				cur.TxBytes += b.TxBytes
				if b.PeakRxBps > cur.PeakRxBps {
					cur.PeakRxBps = b.PeakRxBps
				}
				if b.PeakTxBps > cur.PeakTxBps {
					cur.PeakTxBps = b.PeakTxBps
				}
			}
			s.mu.Unlock()
		}
	}
}

// PendingTrafficBuckets returns a copy of unflushed hourly traffic deltas for a single node.
func (s *Service) PendingTrafficBuckets(nodeID string) []store.HostTrafficBucket {
	s.mu.RLock()
	defer s.mu.RUnlock()
	byHour := s.pendingTraffic[nodeID]
	if len(byHour) == 0 {
		return nil
	}
	out := make([]store.HostTrafficBucket, 0, len(byHour))
	for _, b := range byHour {
		out = append(out, *b)
	}
	return out
}

// runUptimeProbes actively checks configured domains for HTTP availability & latency.
func (s *Service) runUptimeProbes(ctx context.Context) {
	domains, err := s.store.ListDomainsByNode(ctx, "")
	if err != nil || len(domains) == 0 {
		return
	}
	client := &http.Client{
		Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	ts := time.Now().Unix()
	for _, d := range domains {
		scheme := "http"
		if d.HTTPSEnabled {
			scheme = "https"
		}
		targetURL := fmt.Sprintf("%s://%s%s", scheme, d.Host, d.PathPrefix)
		start := time.Now()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		if err != nil {
			continue
		}
		resp, err := client.Do(req)
		latency := float64(time.Since(start).Microseconds()) / 1000.0
		chk := store.UptimeCheck{
			ServiceID: d.ServiceID,
			DomainID:  d.ID,
			Host:      d.Host,
			Timestamp: ts,
			LatencyMs: round2(latency),
		}
		if err != nil {
			chk.OK = false
			chk.ErrorMsg = err.Error()
		} else {
			_ = resp.Body.Close()
			chk.StatusCode = resp.StatusCode
			chk.OK = resp.StatusCode < 500
		}
		_ = s.store.InsertUptimeCheck(ctx, chk)
	}
}

// evaluateAlerts checks enabled Node / Container / Application alert rules and dispatches webhooks.
func (s *Service) evaluateAlerts(ctx context.Context) {
	rules, err := s.store.ListAlertRules(ctx)
	if err != nil || len(rules) == 0 {
		return
	}
	now := time.Now().Unix()
	snap := s.Snapshot()
	nodes, _ := s.store.ListNodes(ctx)
	nodes = store.FilterVisibleNodes(nodes)

	for _, rule := range rules {
		if !rule.Enabled {
			continue
		}
		if rule.LastFiredAt > 0 && now-rule.LastFiredAt < int64(rule.CooldownSec) {
			continue
		}

		var triggered bool
		var observed float64
		var msg string

		switch rule.Scope {
		case "node":
			if rule.MetricType == "node_offline" {
				for _, n := range nodes {
					if rule.TargetID != "*" && rule.TargetID != n.ID {
						continue
					}
					if n.Status != "online" {
						triggered = true
						observed = 1
						msg = fmt.Sprintf("Node %s is offline", n.Name)
						if ip := n.PublicIP(); ip != "" {
							msg = fmt.Sprintf("Node %s (%s) is offline", n.Name, ip)
						}
						break
					}
				}
			} else {
				for nodeID, hm := range snap.Hosts {
					if rule.TargetID != "*" && rule.TargetID != nodeID {
						continue
					}
					val := extractHostMetric(hm, rule.MetricType)
					if compareValue(val, rule.Operator, rule.Threshold) {
						triggered = true
						observed = val
						msg = fmt.Sprintf("Node %s %s reached %.1f%% (threshold %.1f%%)", nodeID, rule.MetricType, val, rule.Threshold)
						break
					}
				}
			}
		case "container":
			for _, cm := range snap.Containers {
				if rule.TargetID != "*" && rule.TargetID != cm.ServiceID && rule.TargetID != cm.ContainerID {
					continue
				}
				val := extractContainerMetric(cm, rule.MetricType)
				if compareValue(val, rule.Operator, rule.Threshold) {
					triggered = true
					observed = val
					msg = fmt.Sprintf("Container %s %s reached %.1f (threshold %.1f)", cm.ContainerName, rule.MetricType, val, rule.Threshold)
					break
				}
			}
		case "app":
			for _, am := range snap.Apps {
				if rule.TargetID != "*" && rule.TargetID != am.ServiceID && rule.TargetID != am.DomainID {
					continue
				}
				val := extractAppMetric(am, rule.MetricType)
				if compareValue(val, rule.Operator, rule.Threshold) {
					triggered = true
					observed = val
					msg = fmt.Sprintf("App %s %s reached %.2f (threshold %.2f)", am.Host, rule.MetricType, val, rule.Threshold)
					break
				}
			}
		}

		if triggered {
			_ = s.store.MarkAlertRuleFired(ctx, rule.ID, now)
			evt := &store.AlertEvent{
				RuleID:    rule.ID,
				RuleName:  rule.Name,
				Scope:     rule.Scope,
				TargetID:  rule.TargetID,
				Severity:  "critical",
				State:     "firing",
				Message:   msg,
				Value:     observed,
				CreatedAt: now,
			}
			_ = s.store.RecordAlertEvent(ctx, evt)
			s.dispatchRuleNotification(rule, *evt)
		}
	}
}

func extractHostMetric(hm store.HostMetric, metric string) float64 {
	switch metric {
	case "cpu_pct":
		return hm.CPUPct
	case "mem_pct":
		return hm.MemPct
	case "disk_pct":
		return hm.DiskPct
	case "load1":
		return hm.Load1
	case "latency_ct_ms":
		if hm.LatencyCTMs > 0 {
			return hm.LatencyCTMs
		}
		return 0
	case "latency_cu_ms":
		if hm.LatencyCUMs > 0 {
			return hm.LatencyCUMs
		}
		return 0
	case "latency_cm_ms":
		if hm.LatencyCMMs > 0 {
			return hm.LatencyCMMs
		}
		return 0
	case "latency_bgp_ms":
		if hm.LatencyBGPMs > 0 {
			return hm.LatencyBGPMs
		}
		return 0
	default:
		return 0
	}
}

func extractContainerMetric(cm store.ContainerMetric, metric string) float64 {
	switch metric {
	case "cpu_pct":
		return cm.CPUPct
	case "mem_pct":
		return cm.MemPct
	case "restart_count":
		return float64(cm.RestartCount)
	default:
		return 0
	}
}

func extractAppMetric(am store.AppMetric, metric string) float64 {
	switch metric {
	case "p99_ms":
		return am.LatencyP99Ms
	case "err_5xx_rate":
		if am.ReqCount == 0 {
			return 0
		}
		return float64(am.Status5xx) / float64(am.ReqCount) * 100.0
	case "rps":
		return am.RPS
	default:
		return 0
	}
}

func compareValue(val float64, op string, threshold float64) bool {
	switch op {
	case "gte":
		return val >= threshold
	case "lt":
		return val < threshold
	case "lte":
		return val <= threshold
	case "eq":
		return val == threshold
	default:
		return val > threshold
	}
}

func dispatchAlertWebhook(rule store.AlertRule, evt store.AlertEvent) {
	var body map[string]any
	switch rule.ChannelType {
	case "feishu":
		body = map[string]any{
			"msg_type": "text",
			"content":  map[string]string{"text": "[tinyPass Alert] " + evt.RuleName + ": " + evt.Message},
		}
	case "dingtalk":
		body = map[string]any{
			"msgtype": "text",
			"text":    map[string]string{"content": "[tinyPass Alert] " + evt.RuleName + ": " + evt.Message},
		}
	case "wecom":
		body = map[string]any{
			"msgtype":  "markdown",
			"markdown": map[string]string{"content": fmt.Sprintf("**[tinyPass Alert] %s**\n%s", evt.RuleName, evt.Message)},
		}
	case "slack":
		body = map[string]any{
			"text": fmt.Sprintf("*[tinyPass Alert] %s*\n%s", evt.RuleName, evt.Message),
		}
	case "discord":
		body = map[string]any{
			"content": fmt.Sprintf("**[tinyPass Alert]** `%s`: %s", evt.RuleName, evt.Message),
		}
	default:
		body = map[string]any{
			"source":  "tinypass",
			"rule":    evt.RuleName,
			"scope":   evt.Scope,
			"state":   evt.State,
			"message": evt.Message,
			"value":   evt.Value,
			"ts_sec":  evt.CreatedAt,
		}
	}
	raw, _ := json.Marshal(body)
	client := &http.Client{Timeout: 8 * time.Second}
	resp, err := client.Post(rule.WebhookURL, "application/json", bytes.NewReader(raw))
	if err == nil {
		_ = resp.Body.Close()
	}
}
