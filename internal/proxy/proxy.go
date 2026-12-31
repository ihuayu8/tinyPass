package proxy

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/caddyserver/certmagic"

	"github.com/tinypass/tinypass/internal/hub"
	"github.com/tinypass/tinypass/internal/store"
)

// UpstreamResolver dynamically resolves the current routable upstream URL for a route
// (used when a service container starts after route sync or changes IP on Swarm restart).
type UpstreamResolver func(ctx context.Context, spec hub.ProxyRouteSpec) (string, error)

type compiledRoute struct {
	spec       hub.ProxyRouteSpec
	pathPrefix string
	ipAllow    *ipFilter
	ipDeny     *ipFilter
	limiter    *perIPRateLimiter

	mu          sync.RWMutex
	targetURL   *url.URL
	proxy       *httputil.ReverseProxy
	lastRefresh time.Time
}

func (c *compiledRoute) getTarget() *url.URL {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.targetURL
}

func (c *compiledRoute) getProxy() *httputil.ReverseProxy {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.proxy
}

func (c *compiledRoute) setTarget(u *url.URL, getResolver func() UpstreamResolver) {
	if u == nil {
		return
	}
	rp := newReverseProxy(c, u, c.spec.CustomHeaders, getResolver)
	c.mu.Lock()
	c.targetURL = u
	c.proxy = rp
	c.mu.Unlock()
}

func (c *compiledRoute) refreshUpstream(ctx context.Context, resolver UpstreamResolver, force bool) (*url.URL, bool) {
	if resolver == nil || c.spec.Service == nil {
		return nil, false
	}
	now := time.Now()
	c.mu.Lock()
	if !force && !c.lastRefresh.IsZero() && now.Sub(c.lastRefresh) < 3*time.Second {
		c.mu.Unlock()
		return nil, false
	}
	c.lastRefresh = now
	c.mu.Unlock()

	rCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	raw, err := resolver(rCtx, c.spec)
	if err != nil || strings.TrimSpace(raw) == "" {
		return nil, false
	}
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" {
		return nil, false
	}
	c.mu.Lock()
	c.targetURL = parsed
	if c.proxy == nil {
		c.proxy = newReverseProxy(c, parsed, c.spec.CustomHeaders, func() UpstreamResolver { return resolver })
	}
	c.mu.Unlock()
	return parsed, true
}

type routeTable struct {
	byHost      map[string][]*compiledRoute
	hosts       []string
	customCerts map[string]*tls.Certificate
}

type domainStats struct {
	mu          sync.Mutex
	serviceID   string
	domainID    string
	host        string
	reqCount    int64
	s2xx        int64
	s3xx        int64
	s4xx        int64
	s5xx        int64
	bytesIn     int64
	bytesOut    int64
	latenciesMs []float64
	activeConns atomic.Int64
	windowStart time.Time
}

type certHostState struct {
	lastErr   string
	updatedAt time.Time
}

type certHostJob struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// Engine is tinyPass's built-in Go reverse proxy with zero-downtime route swaps,
// automatic HTTPS via CertMagic (Let's Encrypt), and native L7 application telemetry.
type Engine struct {
	httpAddr    string
	httpsAddr   string
	acmeEmail   string
	acmeStaging bool
	certDir     string
	logger      *slog.Logger

	table  atomic.Pointer[routeTable]
	magic  *certmagic.Config
	issuer *certmagic.ACMEIssuer

	// issuerMu guards issuer/magic.Issuers so runtime ACME settings changes are safe-ish.
	issuerMu sync.RWMutex
	// manageMu guards managed (hosts handed to certmagic) and per-host cancelable
	// jobs so a stuck backoff retry can be canceled, awaited for lock release, and
	// re-issued immediately without disrupting other hosts.
	manageMu sync.Mutex
	managed  map[string]struct{}
	hostJobs map[string]*certHostJob
	// certMu guards certStates, the last known issuance outcome per host.
	certMu     sync.Mutex
	certStates map[string]certHostState
	// listenMu guards latest HTTP/HTTPS listener bind errors so port conflicts surface in the UI.
	listenMu       sync.RWMutex
	httpListenErr  string
	httpsListenErr string
	// acmeSig tracks the last applied ACME settings to avoid resetting issuers unnecessarily.
	acmeSig string

	statsMu    sync.Mutex
	stats      map[string]*domainStats // domainID -> accumulator
	sampleMu   sync.Mutex
	samples    []store.RequestSample
	resolverMu sync.RWMutex
	resolver   UpstreamResolver
	httpSrv    *http.Server
	httpsSrv   *http.Server
}

// SetUpstreamResolver registers a dynamic upstream lookup callback so the reverse proxy
// can self-heal when a container starts late, restarts with a new IP, or attaches to an overlay network.
func (e *Engine) SetUpstreamResolver(fn UpstreamResolver) {
	e.resolverMu.Lock()
	e.resolver = fn
	e.resolverMu.Unlock()
}

func (e *Engine) currentResolver() UpstreamResolver {
	e.resolverMu.RLock()
	defer e.resolverMu.RUnlock()
	return e.resolver
}

func NewEngine(httpAddr, httpsAddr, acmeEmail string, acmeStaging bool, dataDir string, logger *slog.Logger) *Engine {
	certDir := filepath.Join(dataDir, "certs")

	certmagic.Default.Storage = &certmagic.FileStorage{Path: certDir}
	certmagic.DefaultACME.Agreed = true
	if certmagic.DefaultACME.CertObtainTimeout == 0 {
		certmagic.DefaultACME.CertObtainTimeout = 45 * time.Second
	}
	if acmeEmail != "" {
		certmagic.DefaultACME.Email = acmeEmail
	}
	if acmeStaging {
		certmagic.DefaultACME.CA = certmagic.LetsEncryptStagingCA
	}
	magic := certmagic.NewDefault()
	template := certmagic.DefaultACME
	template.CertObtainTimeout = 45 * time.Second
	issuer := certmagic.NewACMEIssuer(magic, template)
	// Keep a single issuer instance: certmagic reads cfg.Issuers while the HTTP-01
	// challenge handler and runtime settings updates use e.issuer. If they are
	// different instances, settings such as the DNS-01 solver never take effect.
	magic.Issuers = []certmagic.Issuer{issuer}

	e := &Engine{
		httpAddr:    httpAddr,
		httpsAddr:   httpsAddr,
		acmeEmail:   acmeEmail,
		acmeStaging: acmeStaging,
		certDir:     certDir,
		logger:      logger,
		magic:       magic,
		issuer:      issuer,
		managed:     make(map[string]struct{}),
		hostJobs:    make(map[string]*certHostJob),
		certStates:  make(map[string]certHostState),
		stats:       make(map[string]*domainStats),
	}
	magic.OnEvent = e.handleCertEvent
	e.table.Store(&routeTable{byHost: map[string][]*compiledRoute{}})
	return e
}

// handleCertEvent records certificate issuance outcomes so the UI can show an
// accurate status (pending / active / expiring / error) without waiting for a
// slow external TLS probe.
func (e *Engine) handleCertEvent(_ context.Context, event string, data map[string]any) error {
	host, _ := data["identifier"].(string)
	host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if host == "" {
		return nil
	}
	switch event {
	case "cert_obtaining":
		e.logger.Info("requesting TLS certificate", "host", host)
	case "cert_obtained":
		e.setCertState(host, "")
		e.logger.Info("TLS certificate obtained", "host", host)
	case "cert_failed":
		msg := "certificate issuance failed"
		if err, ok := data["error"].(error); ok && err != nil {
			msg = err.Error()
		} else if s, ok := data["error"].(string); ok && s != "" {
			msg = s
		}
		e.setCertState(host, msg)
		e.logger.Warn("TLS certificate issuance failed", "host", host, "err", msg)
	}
	return nil
}

func (e *Engine) setCertState(host, lastErr string) {
	e.certMu.Lock()
	e.certStates[host] = certHostState{lastErr: lastErr, updatedAt: time.Now()}
	e.certMu.Unlock()
}

// RecordCertError marks a host as failed (used when automatic HTTPS cannot work,
// e.g. for IP/localhost hosts that ACME cannot issue for).
func (e *Engine) RecordCertError(host, reason string) {
	e.setCertState(strings.ToLower(strings.TrimSpace(host)), reason)
}

// ListenErrors returns the latest HTTP (:80) and HTTPS (:443) listener bind errors, if any.
func (e *Engine) ListenErrors() (httpErr, httpsErr string) {
	e.listenMu.RLock()
	defer e.listenMu.RUnlock()
	return e.httpListenErr, e.httpsListenErr
}

func (e *Engine) setListenErr(https bool, msg string) {
	e.listenMu.Lock()
	if https {
		e.httpsListenErr = msg
	} else {
		e.httpListenErr = msg
	}
	e.listenMu.Unlock()
}

// CertificateStatus reports the managed certificate state for host.
// Status is one of: active, expiring, error, pending.
func (e *Engine) CertificateStatus(host string) (status string, expiresAt int64, lastErr string) {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return "pending", 0, ""
	}
	if rt := e.table.Load(); rt != nil {
		if custom := matchCustomCert(rt.customCerts, host); custom != nil && custom.Leaf != nil {
			exp := custom.Leaf.NotAfter.Unix()
			if time.Until(custom.Leaf.NotAfter) < 7*24*time.Hour {
				return "expiring", exp, ""
			}
			return "active", exp, ""
		}
	}
	if e.magic != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		cert, err := e.magic.CacheManagedCertificate(ctx, host)
		cancel()
		if err == nil && cert.Leaf != nil {
			exp := cert.Leaf.NotAfter.Unix()
			if time.Until(cert.Leaf.NotAfter) < 7*24*time.Hour {
				return "expiring", exp, ""
			}
			return "active", exp, ""
		}
	}
	e.certMu.Lock()
	st := e.certStates[host]
	e.certMu.Unlock()
	if st.lastErr != "" {
		return "error", 0, st.lastErr
	}
	httpErr, httpsErr := e.ListenErrors()
	if httpsErr != "" {
		return "error", 0, fmt.Sprintf("HTTPS 反代端口 %s 监听失败: %s", e.httpsAddr, httpsErr)
	}
	if httpErr != "" {
		return "pending", 0, fmt.Sprintf("HTTP 反代端口 %s 监听失败: %s", e.httpAddr, httpErr)
	}
	return "pending", 0, ""
}

func (e *Engine) currentIssuer() *certmagic.ACMEIssuer {
	e.issuerMu.RLock()
	defer e.issuerMu.RUnlock()
	return e.issuer
}

// UpdateRoutes atomically swaps the live routing table and asynchronously provisions HTTPS certificates.
func (e *Engine) UpdateRoutes(specs []hub.ProxyRouteSpec) {
	byHost := make(map[string][]*compiledRoute)
	customCerts := make(map[string]*tls.Certificate)
	httpsHosts := make([]string, 0)
	seenHTTPS := make(map[string]struct{})

	for _, sp := range specs {
		host := strings.ToLower(strings.TrimSpace(sp.Host))
		if host == "" {
			continue
		}
		prefix := sp.PathPrefix
		if prefix == "" {
			prefix = "/"
		}
		route := &compiledRoute{
			spec:       sp,
			pathPrefix: prefix,
			ipAllow:    parseIPList(sp.IPAllowlist),
			ipDeny:     parseIPList(sp.IPDenylist),
			limiter:    newPerIPRateLimiter(sp.RateLimitRPS),
		}
		if sp.UpstreamURL != "" {
			if u, err := url.Parse(sp.UpstreamURL); err == nil {
				route.setTarget(u, e.currentResolver)
			}
		}
		byHost[host] = append(byHost[host], route)
		if sp.CustomCertPEM != "" && sp.CustomKeyPEM != "" {
			if cert, err := parseCustomCertificate(sp.CustomCertPEM, sp.CustomKeyPEM); err == nil {
				customCerts[host] = cert
				e.setCertState(host, "")
				continue
			} else {
				e.RecordCertError(host, "自定义证书解析失败: "+err.Error())
				continue
			}
		}
		if sp.HTTPSEnabled {
			if isLocalOrIPHost(host) {
				// ACME cannot issue certificates for IP addresses or localhost.
				e.RecordCertError(host, "automatic HTTPS requires a public domain name (IP/localhost is not supported)")
			} else if _, ok := seenHTTPS[host]; !ok {
				seenHTTPS[host] = struct{}{}
				httpsHosts = append(httpsHosts, host)
			}
		}
	}

	// Longest path prefix wins
	for host := range byHost {
		sort.Slice(byHost[host], func(i, j int) bool {
			return len(byHost[host][i].pathPrefix) > len(byHost[host][j].pathPrefix)
		})
	}

	e.table.Store(&routeTable{byHost: byHost, hosts: httpsHosts, customCerts: customCerts})

	// Reconcile the set of hosts handed to certmagic. Hosts removed from the
	// routing table are canceled and forgotten so re-adding them triggers a fresh attempt.
	e.manageMu.Lock()
	for host := range e.managed {
		if _, ok := seenHTTPS[host]; !ok {
			delete(e.managed, host)
			if job, ok := e.hostJobs[host]; ok {
				job.cancel()
				delete(e.hostJobs, host)
			}
		}
	}
	toManage := make([]string, 0, len(httpsHosts))
	for _, host := range httpsHosts {
		if _, ok := e.managed[host]; !ok {
			e.managed[host] = struct{}{}
			toManage = append(toManage, host)
		}
	}
	e.manageMu.Unlock()

	e.submitCertManagement(toManage, false)
}

// submitCertManagement hands each host to certmagic with its own cancelable job.
// When replaceExisting is true, any prior in-flight backoff loop for that host is canceled
// and awaited briefly so CertMagic cleanly releases its storage issue lock before retrying.
func (e *Engine) submitCertManagement(hosts []string, replaceExisting bool) {
	if len(hosts) == 0 || e.magic == nil {
		return
	}
	for _, rawHost := range hosts {
		host := strings.ToLower(strings.TrimSpace(rawHost))
		if host == "" || isLocalOrIPHost(host) {
			continue
		}
		var prevJob *certHostJob
		e.manageMu.Lock()
		if replaceExisting {
			prevJob = e.hostJobs[host]
		} else if _, exists := e.hostJobs[host]; exists {
			e.manageMu.Unlock()
			continue
		}
		ctx, cancel := context.WithCancel(context.Background())
		job := &certHostJob{
			cancel: cancel,
			done:   make(chan struct{}),
		}
		e.hostJobs[host] = job
		e.managed[host] = struct{}{}
		e.manageMu.Unlock()

		if replaceExisting {
			e.setCertState(host, "")
		}

		go func(h string, c context.Context, cur *certHostJob, old *certHostJob) {
			defer close(cur.done)
			if old != nil {
				old.cancel()
				// Wait for the previous goroutine to unwind and release CertMagic's file lock.
				select {
				case <-c.Done():
					return
				case <-old.done:
				case <-time.After(2 * time.Second):
				}
			}
			e.manageHostWithErrorCapture(c, h)
		}(host, ctx, job, prevJob)
	}
}

// manageHostWithErrorCapture ensures every certificate management error (including pre-issuance
// errors such as storage checks, lock acquisition, wildcard without DNS-01, or cache load errors
// that CertMagic's ManageAsync would otherwise silently log) is surfaced in certStates.
func (e *Engine) manageHostWithErrorCapture(ctx context.Context, host string) {
	if ctx.Err() != nil || e.magic == nil {
		return
	}
	if _, err := e.magic.CacheManagedCertificate(ctx, host); err == nil {
		e.setCertState(host, "")
		// Delegate ongoing background renewal maintenance to CertMagic.
		if err := e.magic.ManageAsync(ctx, []string{host}); err != nil && ctx.Err() == nil {
			e.logger.Warn("certmagic renewal manage failed", "host", host, "err", err)
		}
		return
	} else if !errors.Is(err, fs.ErrNotExist) {
		if ctx.Err() == nil {
			e.setCertState(host, err.Error())
			e.logger.Warn("certmagic cache load failed", "host", host, "err", err)
		}
		return
	}

	if strings.HasPrefix(host, "*.") {
		if iss := e.currentIssuer(); iss == nil || iss.DNS01Solver == nil {
			msg := "通配符域名需要配置 DNS-01 凭证（支持 Cloudflare / 阿里云 DNS / 腾讯云 DNSPod，请在系统设置中配置）"
			e.setCertState(host, msg)
			e.logger.Warn("wildcard TLS requires DNS-01 solver", "host", host)
			return
		}
	}

	if err := e.magic.ObtainCertAsync(ctx, host); err != nil {
		if ctx.Err() != nil || errors.Is(err, context.Canceled) {
			return
		}
		e.setCertState(host, err.Error())
		e.logger.Warn("certmagic obtain failed", "host", host, "err", err)
		return
	}

	if _, err := e.magic.CacheManagedCertificate(ctx, host); err != nil {
		if ctx.Err() == nil {
			e.setCertState(host, err.Error())
			e.logger.Warn("certmagic cache after obtain failed", "host", host, "err", err)
		}
		return
	}
	e.setCertState(host, "")
}

// RetryHostCertificates cancels any sleeping CertMagic retry backoff for the specified hosts
// and immediately starts fresh certificate acquisition attempts.
func (e *Engine) RetryHostCertificates(hosts []string) {
	if e.magic == nil || len(hosts) == 0 {
		return
	}
	targets := make([]string, 0, len(hosts))
	for _, h := range hosts {
		h = strings.ToLower(strings.TrimSpace(h))
		if h == "" || isLocalOrIPHost(h) {
			continue
		}
		targets = append(targets, h)
	}
	if len(targets) == 0 {
		return
	}
	e.submitCertManagement(targets, true)
}

// RetryPendingCertificates cancels sleeping backoff loops for HTTPS hosts that are
// not yet active (e.g. after DNS propagation or a Swarm member edge forwarder comes online)
// and immediately retries them without disrupting already-active certificates.
func (e *Engine) RetryPendingCertificates() {
	rt := e.table.Load()
	if rt == nil || e.magic == nil || len(rt.hosts) == 0 {
		return
	}
	pending := make([]string, 0, len(rt.hosts))
	for _, h := range rt.hosts {
		status, _, _ := e.CertificateStatus(h)
		if status != "active" {
			pending = append(pending, h)
		}
	}
	if len(pending) == 0 {
		return
	}
	e.submitCertManagement(pending, true)
}

// RetryCertificateManagement re-arms certificate acquisition for every HTTPS
// host in the current routing table (e.g. after ACME/DNS-01 settings changed).
func (e *Engine) RetryCertificateManagement() {
	rt := e.table.Load()
	if rt == nil || e.magic == nil {
		return
	}
	hosts := append([]string(nil), rt.hosts...)
	e.submitCertManagement(hosts, true)
}

// AllCertificateStatuses returns the current TLS status (including any error message)
// for every HTTPS host in the live routing table.
func (e *Engine) AllCertificateStatuses() []hub.DomainTLSReport {
	rt := e.table.Load()
	if rt == nil || len(rt.hosts) == 0 {
		return nil
	}
	out := make([]hub.DomainTLSReport, 0, len(rt.hosts))
	for _, h := range rt.hosts {
		status, exp, lastErr := e.CertificateStatus(h)
		out = append(out, hub.DomainTLSReport{
			Host:      h,
			Status:    status,
			ExpiresAt: exp,
			Error:     lastErr,
		})
	}
	return out
}

type retryingTransport struct {
	base        *http.Transport
	route       *compiledRoute
	getResolver func() UpstreamResolver
}

func (rt *retryingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if cur := rt.route.getTarget(); cur != nil && cur.Host != "" {
		req.URL.Scheme = cur.Scheme
		req.URL.Host = cur.Host
	}
	resp, err := rt.base.RoundTrip(req)
	if err == nil || req.Context().Err() != nil {
		return resp, err
	}
	if rt.getResolver == nil {
		return nil, err
	}
	resolver := rt.getResolver()
	if resolver == nil {
		return nil, err
	}
	if req.Body != nil && req.Body != http.NoBody && req.GetBody == nil {
		return nil, err
	}
	freshURL, refreshed := rt.route.refreshUpstream(req.Context(), resolver, false)
	if !refreshed || freshURL == nil {
		return nil, err
	}
	retryReq := req.Clone(req.Context())
	if req.GetBody != nil {
		bodyCopy, berr := req.GetBody()
		if berr != nil {
			return nil, err
		}
		retryReq.Body = bodyCopy
	}
	retryReq.URL.Scheme = freshURL.Scheme
	retryReq.URL.Host = freshURL.Host
	return rt.base.RoundTrip(retryReq)
}

func newReverseProxy(route *compiledRoute, target *url.URL, customHeaders map[string]string, getResolver func() UpstreamResolver) *httputil.ReverseProxy {
	rp := httputil.NewSingleHostReverseProxy(target)
	rp.FlushInterval = -1 // immediate flush for SSE / streaming responses
	baseTransport := &http.Transport{
		DialContext: (&net.Dialer{
			Timeout:   5 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		MaxIdleConns:          128,
		IdleConnTimeout:       90 * time.Second,
		ResponseHeaderTimeout: 60 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	rp.Transport = &retryingTransport{
		base:        baseTransport,
		route:       route,
		getResolver: getResolver,
	}
	origDirector := rp.Director
	rp.Director = func(req *http.Request) {
		origHost := req.Host
		origDirector(req)
		if cur := route.getTarget(); cur != nil && cur.Host != "" {
			req.URL.Scheme = cur.Scheme
			req.URL.Host = cur.Host
		}
		req.Host = origHost
		if clientIP, _, err := net.SplitHostPort(req.RemoteAddr); err == nil {
			req.Header.Set("X-Real-IP", clientIP)
		}
		if req.TLS != nil {
			req.Header.Set("X-Forwarded-Proto", "https")
		} else if req.Header.Get("X-Forwarded-Proto") == "" {
			req.Header.Set("X-Forwarded-Proto", "http")
		}
		req.Header.Set("X-Forwarded-Host", origHost)
		for k, v := range customHeaders {
			req.Header.Set(k, v)
		}
	}
	rp.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = fmt.Fprintf(w, `{"error":"upstream unavailable","detail":%q}`, err.Error())
	}
	return rp
}

// Start launches both HTTP (with ACME HTTP-01 challenge handler) and HTTPS listeners.
func (e *Engine) Start(ctx context.Context) error {
	baseHandler := http.HandlerFunc(e.serveHTTP)
	httpHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if iss := e.currentIssuer(); iss != nil && iss.HandleHTTPChallenge(w, r) {
			return
		}
		if strings.HasPrefix(r.URL.Path, "/.well-known/acme-challenge/") && e.forwardPeerACMEChallenge(w, r) {
			return
		}
		baseHandler.ServeHTTP(w, r)
	})

	e.httpSrv = &http.Server{
		Addr:              e.httpAddr,
		Handler:           httpHandler,
		ReadHeaderTimeout: 15 * time.Second,
	}

	tlsCfg := e.magic.TLSConfig()
	tlsCfg.MinVersion = tls.VersionTLS12
	tlsCfg.NextProtos = append([]string{"h2", "http/1.1"}, tlsCfg.NextProtos...)
	origGetCert := tlsCfg.GetCertificate
	tlsCfg.GetCertificate = func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
		if rt := e.table.Load(); rt != nil && hello != nil {
			if custom := matchCustomCert(rt.customCerts, hello.ServerName); custom != nil {
				return custom, nil
			}
		}
		return origGetCert(hello)
	}

	e.httpsSrv = &http.Server{
		Addr:              e.httpsAddr,
		Handler:           baseHandler,
		TLSConfig:         tlsCfg,
		ReadHeaderTimeout: 15 * time.Second,
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		var logged bool
		for ctx.Err() == nil {
			ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", e.httpAddr)
			if err != nil {
				e.setListenErr(false, err.Error())
				if !logged {
					e.logger.Warn("reverse proxy HTTP failed to bind port, will retry", "addr", e.httpAddr, "err", err)
					logged = true
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(15 * time.Second):
					continue
				}
			}
			logged = false
			e.setListenErr(false, "")
			e.logger.Info("reverse proxy HTTP listening", "addr", e.httpAddr)
			err = e.httpSrv.Serve(ln)
			if ctx.Err() != nil || errors.Is(err, http.ErrServerClosed) {
				return
			}
			if err != nil {
				e.setListenErr(false, err.Error())
				e.logger.Warn("reverse proxy HTTP listener interrupted, retrying", "addr", e.httpAddr, "err", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(3 * time.Second):
			}
		}
	}()
	go func() {
		defer wg.Done()
		var logged bool
		for ctx.Err() == nil {
			rawLn, err := (&net.ListenConfig{}).Listen(ctx, "tcp", e.httpsAddr)
			if err != nil {
				e.setListenErr(true, err.Error())
				if !logged {
					e.logger.Warn("reverse proxy HTTPS failed to bind port, will retry", "addr", e.httpsAddr, "err", err)
					logged = true
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(15 * time.Second):
					continue
				}
			}
			logged = false
			e.setListenErr(true, "")
			e.logger.Info("reverse proxy HTTPS listening", "addr", e.httpsAddr)
			err = e.httpsSrv.Serve(tls.NewListener(rawLn, tlsCfg))
			if ctx.Err() != nil || errors.Is(err, http.ErrServerClosed) {
				return
			}
			if err != nil {
				e.setListenErr(true, err.Error())
				e.logger.Warn("reverse proxy HTTPS listener interrupted, retrying", "addr", e.httpsAddr, "err", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(3 * time.Second):
			}
		}
	}()

	<-ctx.Done()
	shCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = e.httpSrv.Shutdown(shCtx)
	_ = e.httpsSrv.Shutdown(shCtx)
	wg.Wait()
	return nil
}

func (e *Engine) forwardPeerACMEChallenge(w http.ResponseWriter, r *http.Request) bool {
	if r.Header.Get("X-Tinypass-ACME-Forwarded") == "1" {
		return false
	}
	host := strings.ToLower(r.Host)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	rt := e.table.Load()
	if rt == nil {
		return false
	}
	var peerRaw string
	for _, c := range rt.byHost[host] {
		if c.spec.PeerNodeURL != "" {
			peerRaw = c.spec.PeerNodeURL
			break
		}
	}
	if peerRaw == "" {
		return false
	}
	target, err := url.Parse(peerRaw)
	if err != nil || target.Host == "" {
		return false
	}
	rp := httputil.NewSingleHostReverseProxy(target)
	origDirector := rp.Director
	rp.Director = func(req *http.Request) {
		origHost := req.Host
		origDirector(req)
		req.Host = origHost
		req.Header.Set("X-Tinypass-ACME-Forwarded", "1")
	}
	rp.ServeHTTP(w, r)
	return true
}

func (e *Engine) serveHTTP(w http.ResponseWriter, r *http.Request) {
	host := strings.ToLower(r.Host)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}

	rt := e.table.Load()
	candidates := rt.byHost[host]
	var matched *compiledRoute
	for _, c := range candidates {
		if c.pathPrefix == "/" || strings.HasPrefix(r.URL.Path, c.pathPrefix) {
			matched = c
			break
		}
	}

	if matched == nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		_, _ = fmt.Fprintf(w, "<!doctype html><title>tinyPass</title><body style='background:#09090b;color:#a1a1aa;font-family:system-ui;display:grid;place-items:center;height:100vh;margin:0'><div><h2 style='color:#fafafa;margin:0 0 8px'>404 — Route Not Configured</h2><p style='margin:0'>No tinyPass service is bound to <code>%s</code>.</p></div></body>", host)
		return
	}

	// Enforce HTTPS redirect on port 80 when configured
	if r.TLS == nil && matched.spec.HTTPSEnabled && matched.spec.ForceHTTPS && (e.httpsAddr == ":443" || strings.HasSuffix(e.httpsAddr, ":443")) {
		target := "https://" + host + r.URL.RequestURI()
		http.Redirect(w, r, target, http.StatusMovedPermanently)
		return
	}

	// Enforce per-domain IP filter, rate limiting, Basic Auth, and 301/302 redirect rules
	if matched.enforceSecurityAndRedirect(w, r) {
		return
	}

	rp := matched.getProxy()
	if rp == nil {
		if resolver := e.currentResolver(); resolver != nil {
			matched.refreshUpstream(r.Context(), resolver, false)
			rp = matched.getProxy()
		}
	}
	if rp == nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":"service container is not running"}`))
		return
	}

	acc := e.getOrCreateStats(matched.spec)
	acc.activeConns.Add(1)
	defer acc.activeConns.Add(-1)

	rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
	start := time.Now()
	rp.ServeHTTP(rec, r)
	latMs := float64(time.Since(start).Microseconds()) / 1000.0

	reqBytes := r.ContentLength
	if reqBytes < 0 {
		reqBytes = 0
	}
	e.recordRequest(acc, r.Method, r.URL.Path, rec.status, latMs, reqBytes, rec.bytesOut)
}

func (e *Engine) getOrCreateStats(sp hub.ProxyRouteSpec) *domainStats {
	e.statsMu.Lock()
	defer e.statsMu.Unlock()
	ds, ok := e.stats[sp.DomainID]
	if !ok {
		ds = &domainStats{
			serviceID:   sp.ServiceID,
			domainID:    sp.DomainID,
			host:        sp.Host,
			windowStart: time.Now(),
		}
		e.stats[sp.DomainID] = ds
	}
	return ds
}

func (e *Engine) recordRequest(ds *domainStats, method, path string, status int, latMs float64, bytesIn, bytesOut int64) {
	ds.mu.Lock()
	ds.reqCount++
	switch {
	case status >= 500:
		ds.s5xx++
	case status >= 400:
		ds.s4xx++
	case status >= 300:
		ds.s3xx++
	default:
		ds.s2xx++
	}
	ds.bytesIn += bytesIn
	ds.bytesOut += bytesOut
	if len(ds.latenciesMs) < 4096 {
		ds.latenciesMs = append(ds.latenciesMs, latMs)
	}
	ds.mu.Unlock()

	// Sample 5xx errors or slow requests (> 500ms) into a bounded ring buffer
	if status >= 500 || latMs >= 500 {
		e.sampleMu.Lock()
		e.samples = append(e.samples, store.RequestSample{
			ServiceID: ds.serviceID,
			DomainID:  ds.domainID,
			Host:      ds.host,
			Method:    method,
			Path:      path,
			Status:    status,
			LatencyMs: round2(latMs),
			BytesOut:  bytesOut,
			Timestamp: time.Now().Unix(),
		})
		if len(e.samples) > 100 {
			e.samples = e.samples[len(e.samples)-100:]
		}
		e.sampleMu.Unlock()
	}
}

// DrainMetrics computes RPS and P50/P95/P99 latencies for the elapsed interval and resets accumulators.
func (e *Engine) DrainMetrics(nodeID string) ([]store.AppMetric, []store.RequestSample) {
	now := time.Now()
	e.statsMu.Lock()
	list := make([]*domainStats, 0, len(e.stats))
	for _, ds := range e.stats {
		list = append(list, ds)
	}
	e.statsMu.Unlock()

	out := make([]store.AppMetric, 0, len(list))
	for _, ds := range list {
		ds.mu.Lock()
		elapsed := now.Sub(ds.windowStart).Seconds()
		if elapsed <= 0 {
			elapsed = 5
		}
		lats := ds.latenciesMs
		am := store.AppMetric{
			ServiceID:   ds.serviceID,
			DomainID:    ds.domainID,
			NodeID:      nodeID,
			Host:        ds.host,
			Timestamp:   now.Unix(),
			Granularity: "5s",
			ReqCount:    ds.reqCount,
			RPS:         round2(float64(ds.reqCount) / elapsed),
			Status2xx:   ds.s2xx,
			Status3xx:   ds.s3xx,
			Status4xx:   ds.s4xx,
			Status5xx:   ds.s5xx,
			BytesIn:     ds.bytesIn,
			BytesOut:    ds.bytesOut,
			ActiveConns: ds.activeConns.Load(),
		}
		ds.reqCount, ds.s2xx, ds.s3xx, ds.s4xx, ds.s5xx, ds.bytesIn, ds.bytesOut = 0, 0, 0, 0, 0, 0, 0
		ds.latenciesMs = nil
		ds.windowStart = now
		ds.mu.Unlock()

		if len(lats) > 0 {
			sort.Float64s(lats)
			var sum float64
			for _, v := range lats {
				sum += v
			}
			am.LatencyAvgMs = round2(sum / float64(len(lats)))
			am.LatencyP50Ms = round2(percentile(lats, 0.50))
			am.LatencyP95Ms = round2(percentile(lats, 0.95))
			am.LatencyP99Ms = round2(percentile(lats, 0.99))
		}
		out = append(out, am)
	}

	e.sampleMu.Lock()
	samples := e.samples
	e.samples = nil
	e.sampleMu.Unlock()

	return out, samples
}

func percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(float64(len(sorted)-1) * p)
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

type statusRecorder struct {
	http.ResponseWriter
	status   int
	bytesOut int64
}

func (sr *statusRecorder) WriteHeader(code int) {
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

func (sr *statusRecorder) Write(p []byte) (int, error) {
	n, err := sr.ResponseWriter.Write(p)
	sr.bytesOut += int64(n)
	return n, err
}

func (sr *statusRecorder) Flush() {
	if f, ok := sr.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func isLocalOrIPHost(host string) bool {
	if host == "localhost" || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".localhost") {
		return true
	}
	return net.ParseIP(host) != nil
}

func round2(v float64) float64 {
	return float64(int64(v*100+0.5)) / 100
}
