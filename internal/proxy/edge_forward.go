package proxy

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tinypass/tinypass/internal/netutil"
)

// EdgeForwarder listens on HTTP (80) and HTTPS (443) on Swarm member nodes and
// transparently forwards raw TCP connections (including HTTP-01 and TLS-ALPN-01
// ACME challenges, HTTP/2, WebSocket, and SSE) to the Swarm Manager's reverse proxy.
type EdgeForwarder struct {
	httpAddr  string
	httpsAddr string
	httpPort  int
	httpsPort int
	logger    *slog.Logger

	mu        sync.RWMutex
	upstreams []string
	preferred string
	selfIPs   map[string]bool
	notifyCh  chan struct{}
}

// NewEdgeForwarder creates a resilient L4 TCP edge ingress forwarder.
func NewEdgeForwarder(httpAddr, httpsAddr string, upstreams []string, logger *slog.Logger) *EdgeForwarder {
	if strings.TrimSpace(httpAddr) == "" {
		httpAddr = ":80"
	}
	if strings.TrimSpace(httpsAddr) == "" {
		httpsAddr = ":443"
	}
	ef := &EdgeForwarder{
		httpAddr:  httpAddr,
		httpsAddr: httpsAddr,
		httpPort:  parseListenPort(httpAddr, 80),
		httpsPort: parseListenPort(httpsAddr, 443),
		logger:    logger,
		selfIPs:   detectLocalInterfaceIPs(),
		notifyCh:  make(chan struct{}, 1),
	}
	ef.SetUpstreams(upstreams)
	return ef
}

func parseListenPort(addr string, fallback int) int {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return fallback
	}
	if strings.HasPrefix(addr, ":") {
		if p, err := strconv.Atoi(strings.TrimPrefix(addr, ":")); err == nil && p > 0 && p <= 65535 {
			return p
		}
		return fallback
	}
	if _, portStr, err := net.SplitHostPort(addr); err == nil {
		if p, err := strconv.Atoi(portStr); err == nil && p > 0 && p <= 65535 {
			return p
		}
	}
	return fallback
}

func detectLocalInterfaceIPs() map[string]bool {
	ips := map[string]bool{}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return ips
	}
	for _, a := range addrs {
		var ip net.IP
		switch v := a.(type) {
		case *net.IPNet:
			ip = v.IP
		case *net.IPAddr:
			ip = v.IP
		}
		if ip != nil {
			ips[ip.String()] = true
		}
	}
	return ips
}

// SetSelfIPs registers additional host IPs (e.g. detected NAT public IP) so the forwarder
// never dials back into itself in a loop.
func (ef *EdgeForwarder) SetSelfIPs(ips ...string) {
	ef.mu.Lock()
	for _, raw := range ips {
		ip := normalizeHostIP(raw)
		if ip != "" {
			ef.selfIPs[ip] = true
		}
	}
	ef.upstreams = ef.filterUpstreamsLocked(ef.upstreams)
	if ef.preferred != "" && ef.isSelfLocked(ef.preferred) {
		ef.preferred = ""
	}
	ef.mu.Unlock()
}

// SetUpstreams dynamically updates the ordered candidate Manager host IPs and ports.
func (ef *EdgeForwarder) SetUpstreams(upstreams []string) {
	ef.SetUpstreamsWithPorts(upstreams, 0, 0)
}

// SetUpstreamsWithPorts updates candidate upstream hosts and optional target HTTP/HTTPS ports.
func (ef *EdgeForwarder) SetUpstreamsWithPorts(upstreams []string, httpPort, httpsPort int) {
	ef.mu.Lock()
	if httpPort > 0 && httpPort <= 65535 {
		ef.httpPort = httpPort
	}
	if httpsPort > 0 && httpsPort <= 65535 {
		ef.httpsPort = httpsPort
	}
	ef.upstreams = ef.filterUpstreamsLocked(upstreams)
	// Keep preferred only if still present in the updated list.
	stillValid := false
	for _, u := range ef.upstreams {
		if u == ef.preferred {
			stillValid = true
			break
		}
	}
	if !stillValid {
		ef.preferred = ""
	}
	hasTargets := len(ef.upstreams) > 0
	ef.mu.Unlock()

	if hasTargets {
		select {
		case ef.notifyCh <- struct{}{}:
		default:
		}
	}
}

func normalizeHostIP(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(s); err == nil {
		s = host
	}
	s = strings.Trim(s, "[]")
	if ip := net.ParseIP(s); ip != nil {
		return ip.String()
	}
	return s
}

func (ef *EdgeForwarder) isSelfLocked(host string) bool {
	if netutil.IsLoopbackOrUnspecified(host) {
		return true
	}
	return ef.selfIPs[host]
}

func (ef *EdgeForwarder) filterUpstreamsLocked(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, raw := range in {
		h := normalizeHostIP(raw)
		if h == "" || seen[h] || ef.isSelfLocked(h) {
			continue
		}
		seen[h] = true
		out = append(out, h)
	}
	return out
}

func (ef *EdgeForwarder) candidateTargets(https bool) []string {
	ef.mu.RLock()
	defer ef.mu.RUnlock()
	if len(ef.upstreams) == 0 {
		return nil
	}
	port := ef.httpPort
	if https {
		port = ef.httpsPort
	}
	if port <= 0 {
		if https {
			port = 443
		} else {
			port = 80
		}
	}
	portStr := strconv.Itoa(port)
	out := make([]string, 0, len(ef.upstreams))
	if ef.preferred != "" {
		out = append(out, net.JoinHostPort(ef.preferred, portStr))
	}
	for _, h := range ef.upstreams {
		if h == ef.preferred {
			continue
		}
		out = append(out, net.JoinHostPort(h, portStr))
	}
	return out
}

func (ef *EdgeForwarder) markPreferred(addr string) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil || host == "" {
		return
	}
	ef.mu.Lock()
	ef.preferred = host
	ef.mu.Unlock()
}

// Start runs the HTTP and HTTPS TCP forwarding loops until ctx is canceled.
// Port bind conflicts are logged and retried periodically without failing the agent.
func (ef *EdgeForwarder) Start(ctx context.Context) {
	// Wait until at least one upstream target is configured before binding 80/443.
	for {
		ef.mu.RLock()
		ready := len(ef.upstreams) > 0
		ef.mu.RUnlock()
		if ready {
			break
		}
		select {
		case <-ctx.Done():
			return
		case <-ef.notifyCh:
		case <-time.After(5 * time.Second):
		}
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		ef.servePort(ctx, ef.httpAddr, false)
	}()
	go func() {
		defer wg.Done()
		ef.servePort(ctx, ef.httpsAddr, true)
	}()
	wg.Wait()
}

func (ef *EdgeForwarder) servePort(ctx context.Context, listenAddr string, https bool) {
	label := "http"
	if https {
		label = "https"
	}
	var loggedErr bool
	for ctx.Err() == nil {
		ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", listenAddr)
		if err != nil {
			if !loggedErr && ef.logger != nil {
				ef.logger.Warn("edge ingress listener could not bind port, will retry", "proto", label, "addr", listenAddr, "err", err)
				loggedErr = true
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(15 * time.Second):
				continue
			}
		}
		loggedErr = false
		if ef.logger != nil {
			ef.logger.Info("swarm edge ingress forwarder listening", "proto", label, "addr", listenAddr, "targets", ef.candidateTargets(https))
		}

		go func() {
			<-ctx.Done()
			_ = ln.Close()
		}()

		for {
			conn, err := ln.Accept()
			if err != nil {
				if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
					return
				}
				if ne, ok := err.(net.Error); ok && ne.Timeout() {
					continue
				}
				_ = ln.Close()
				break
			}
			go ef.handleConn(ctx, conn, https)
		}
	}
}

func (ef *EdgeForwarder) handleConn(ctx context.Context, client net.Conn, https bool) {
	defer client.Close()
	if tc, ok := client.(*net.TCPConn); ok {
		_ = tc.SetKeepAlive(true)
		_ = tc.SetKeepAlivePeriod(30 * time.Second)
	}

	targets := ef.candidateTargets(https)
	if len(targets) == 0 {
		return
	}

	var (
		upstream net.Conn
		err      error
	)
	dialer := &net.Dialer{
		Timeout:   4 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	for _, target := range targets {
		dCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		upstream, err = dialer.DialContext(dCtx, "tcp", target)
		cancel()
		if err == nil {
			ef.markPreferred(target)
			break
		}
	}
	if upstream == nil {
		if ef.logger != nil {
			ef.logger.Warn("edge ingress dial upstream failed", "https", https, "targets", targets, "err", err)
		}
		return
	}
	defer upstream.Close()
	if tc, ok := upstream.(*net.TCPConn); ok {
		_ = tc.SetKeepAlive(true)
		_ = tc.SetKeepAlivePeriod(30 * time.Second)
	}

	done := make(chan struct{}, 2)
	cp := func(dst, src net.Conn) {
		_, _ = io.Copy(dst, src)
		if tc, ok := dst.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
		done <- struct{}{}
	}
	go cp(upstream, client)
	go cp(client, upstream)

	select {
	case <-done:
		// Wait briefly for the reverse direction to flush after half-close.
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		case <-ctx.Done():
		}
	case <-ctx.Done():
	}
}
