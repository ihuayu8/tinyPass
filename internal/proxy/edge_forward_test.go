package proxy

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tinypass/tinypass/internal/hub"
)

func TestEdgeForwarder_ForwardsTCPAndFiltersSelfIP(t *testing.T) {
	// Start an upstream TCP echo server simulating the Swarm Manager's HTTP/HTTPS listener.
	upstreamLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen upstream: %v", err)
	}
	defer upstreamLn.Close()
	upstreamPort := upstreamLn.Addr().(*net.TCPAddr).Port

	go func() {
		for {
			c, err := upstreamLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()

	// Allocate free ports for the EdgeForwarder to listen on.
	tmpHTTP, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	httpListenAddr := tmpHTTP.Addr().String()
	_ = tmpHTTP.Close()

	tmpHTTPS, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	httpsListenAddr := tmpHTTPS.Addr().String()
	_ = tmpHTTPS.Close()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ef := NewEdgeForwarder(httpListenAddr, httpsListenAddr, nil, logger)

	// Verify loopback & self public IPs are stripped by SetUpstreams / SetSelfIPs.
	ef.SetSelfIPs("13.239.97.149")
	ef.SetUpstreams([]string{"127.0.0.1", "13.239.97.149", "172.31.10.5", "3.106.114.51", "172.31.10.5"})
	targets := ef.candidateTargets(true)
	if len(targets) != 2 || targets[0] != net.JoinHostPort("172.31.10.5", strconv.Itoa(ef.httpsPort)) || targets[1] != net.JoinHostPort("3.106.114.51", strconv.Itoa(ef.httpsPort)) {
		t.Fatalf("unexpected filtered targets: %v", targets)
	}

	// Point directly to local echo upstream by bypassing self-IP filter for unit test.
	ef.mu.Lock()
	ef.upstreams = []string{"127.0.0.1"}
	ef.preferred = ""
	ef.httpPort = upstreamPort
	ef.httpsPort = upstreamPort
	ef.mu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go ef.Start(ctx)

	// Wait until listener accepts connections.
	var conn net.Conn
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		conn, err = net.DialTimeout("tcp", httpsListenAddr, 200*time.Millisecond)
		if err == nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("failed to connect to edge forwarder at %s: %v", httpsListenAddr, err)
	}
	defer conn.Close()

	payload := "GET /.well-known/acme-challenge/tok123 HTTP/1.1\r\nHost: supercoding.me\r\n\r\n"
	if _, err := conn.Write([]byte(payload)); err != nil {
		t.Fatalf("write payload: %v", err)
	}
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.CloseWrite()
	}
	got, err := io.ReadAll(conn)
	if err != nil {
		t.Fatalf("read echoed payload: %v", err)
	}
	if string(got) != payload {
		t.Fatalf("echo mismatch: got %q, want %q", string(got), payload)
	}
}

func TestForwardPeerACMEChallenge(t *testing.T) {
	var seenHost, seenPath, seenFwd string
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenHost = r.Host
		seenPath = r.URL.Path
		seenFwd = r.Header.Get("X-Tinypass-ACME-Forwarded")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("acme-key-auth-ok"))
	}))
	defer peer.Close()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	eng := NewEngine(":0", ":0", "", true, t.TempDir(), logger)
	eng.UpdateRoutes([]hub.ProxyRouteSpec{
		{
			DomainID:    "dom-1",
			ServiceID:   "svc-1",
			Host:        "supercoding.me",
			PathPrefix:  "/",
			PeerNodeURL: peer.URL,
		},
	})

	req := httptest.NewRequest(http.MethodGet, "http://supercoding.me/.well-known/acme-challenge/abc123", nil)
	rec := httptest.NewRecorder()
	if handled := eng.forwardPeerACMEChallenge(rec, req); !handled {
		t.Fatalf("expected peer ACME challenge to be forwarded")
	}
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "acme-key-auth-ok" {
		t.Fatalf("unexpected peer ACME response: code=%d body=%q", rec.Code, rec.Body.String())
	}
	if seenHost != "supercoding.me" || seenPath != "/.well-known/acme-challenge/abc123" || seenFwd != "1" {
		t.Fatalf("unexpected forwarded request: host=%q path=%q fwd=%q", seenHost, seenPath, seenFwd)
	}

	// Loop guard: already-forwarded ACME challenge must NOT be forwarded again.
	loopReq := httptest.NewRequest(http.MethodGet, "http://supercoding.me/.well-known/acme-challenge/abc123", nil)
	loopReq.Header.Set("X-Tinypass-ACME-Forwarded", "1")
	if handled := eng.forwardPeerACMEChallenge(httptest.NewRecorder(), loopReq); handled {
		t.Fatalf("expected loop guard to stop re-forwarding ACME challenge")
	}
}
