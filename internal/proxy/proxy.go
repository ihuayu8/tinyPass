package proxy

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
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

type compiledRoute struct {
	spec       hub.ProxyRouteSpec
	targetURL  *url.URL
	proxy      *httputil.ReverseProxy
	pathPrefix string
}

type routeTable struct {
	byHost map[string][]*compiledRoute
	hosts  []string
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

	statsMu    sync.Mutex
	stats      map[string]*domainStats // domainID -> accumulator
	sampleMu   sync.Mutex
	samples    []store.RequestSample
	httpSrv    *http.Server
	httpsSrv   *http.Server
}

func NewEngine(httpAddr, httpsAddr, acmeEmail string, acmeStaging bool, dataDir string, logger *slog.Logger) *Engine {
	certDir := filepath.Join(dataDir, "certs")

	certmagic.Default.Storage = &certmagic.FileStorage{Path: certDir}
	certmagic.DefaultACME.Agreed = true
	if acmeEmail != "" {
		certmagic.DefaultACME.Email = acmeEmail
	}
	if acmeStaging {
		certmagic.DefaultACME.CA = certmagic.LetsEncryptStagingCA
	}
	magic := certmagic.NewDefault()
	issuer := certmagic.NewACMEIssuer(magic, certmagic.DefaultACME)

	e := &Engine{
		httpAddr:    httpAddr,
		httpsAddr:   httpsAddr,
		acmeEmail:   acmeEmail,
		acmeStaging: acmeStaging,
		certDir:     certDir,
		logger:      logger,
		magic:       magic,
		issuer:      issuer,
		stats:       make(map[string]*domainStats),
	}
	e.table.Store(&routeTable{byHost: map[string][]*compiledRoute{}})
	return e
}

// UpdateRoutes atomically swaps the live routing table and asynchronously provisions HTTPS certificates.
func (e *Engine) UpdateRoutes(specs []hub.ProxyRouteSpec) {
	byHost := make(map[string][]*compiledRoute)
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
		var targetURL *url.URL
		var rp *httputil.ReverseProxy
		if sp.UpstreamURL != "" {
			if u, err := url.Parse(sp.UpstreamURL); err == nil {
				targetURL = u
				rp = newReverseProxy(u, sp.CustomHeaders)
			}
		}
		byHost[host] = append(byHost[host], &compiledRoute{
			spec:       sp,
			targetURL:  targetURL,
			proxy:      rp,
			pathPrefix: prefix,
		})
		if sp.HTTPSEnabled && !isLocalOrIPHost(host) {
			if _, ok := seenHTTPS[host]; !ok {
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

	e.table.Store(&routeTable{byHost: byHost, hosts: httpsHosts})

	if len(httpsHosts) > 0 && e.magic != nil && (e.httpsAddr == ":443" || strings.HasSuffix(e.httpsAddr, ":443")) {
		go func(hosts []string) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			if err := e.magic.ManageAsync(ctx, hosts); err != nil {
				e.logger.Warn("certmagic manage async warning", "hosts", hosts, "err", err)
			}
		}(httpsHosts)
	}
}

func newReverseProxy(target *url.URL, customHeaders map[string]string) *httputil.ReverseProxy {
	rp := httputil.NewSingleHostReverseProxy(target)
	rp.FlushInterval = -1 // immediate flush for SSE / streaming responses
	rp.Transport = &http.Transport{
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		MaxIdleConns:          128,
		IdleConnTimeout:       90 * time.Second,
		ResponseHeaderTimeout: 60 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	origDirector := rp.Director
	rp.Director = func(req *http.Request) {
		origHost := req.Host
		origDirector(req)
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
	httpHandler := e.issuer.HTTPChallengeHandler(baseHandler)

	e.httpSrv = &http.Server{
		Addr:              e.httpAddr,
		Handler:           httpHandler,
		ReadHeaderTimeout: 15 * time.Second,
	}

	tlsCfg := e.magic.TLSConfig()
	tlsCfg.MinVersion = tls.VersionTLS12
	tlsCfg.NextProtos = append([]string{"h2", "http/1.1"}, tlsCfg.NextProtos...)

	e.httpsSrv = &http.Server{
		Addr:              e.httpsAddr,
		Handler:           baseHandler,
		TLSConfig:         tlsCfg,
		ReadHeaderTimeout: 15 * time.Second,
	}

	errCh := make(chan error, 2)
	go func() {
		e.logger.Info("reverse proxy HTTP listening", "addr", e.httpAddr)
		if err := e.httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- fmt.Errorf("http proxy (%s): %w", e.httpAddr, err)
		}
	}()
	go func() {
		e.logger.Info("reverse proxy HTTPS listening", "addr", e.httpsAddr)
		ln, err := tls.Listen("tcp", e.httpsAddr, tlsCfg)
		if err != nil {
			errCh <- fmt.Errorf("https proxy (%s): %w", e.httpsAddr, err)
			return
		}
		if err := e.httpsSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- fmt.Errorf("https proxy serve: %w", err)
		}
	}()

	select {
	case <-ctx.Done():
		shCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = e.httpSrv.Shutdown(shCtx)
		_ = e.httpsSrv.Shutdown(shCtx)
		return nil
	case err := <-errCh:
		return err
	}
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

	if matched.proxy == nil {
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
	matched.proxy.ServeHTTP(rec, r)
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
