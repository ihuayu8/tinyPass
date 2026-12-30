package proxy

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tinypass/tinypass/internal/hub"
	"github.com/tinypass/tinypass/internal/store"
)

func TestReverseProxyRoutingAndL7Metrics(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fail" {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("boom"))
			return
		}
		w.Header().Set("X-Upstream-Header", r.Header.Get("X-Custom-Tag"))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("hello from upstream"))
	}))
	defer upstream.Close()

	eng := NewEngine(":0", ":0", "", true, t.TempDir(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	eng.UpdateRoutes([]hub.ProxyRouteSpec{
		{
			DomainID:      "dom-1",
			ServiceID:     "svc-1",
			Host:          "demo.local",
			PathPrefix:    "/",
			UpstreamURL:   upstream.URL,
			HTTPSEnabled:  false,
			CustomHeaders: map[string]string{"X-Custom-Tag": "tinypass-ok"},
		},
	})

	// 2xx request
	req1 := httptest.NewRequest(http.MethodGet, "http://demo.local/hello", nil)
	req1.Host = "demo.local"
	rec1 := httptest.NewRecorder()
	eng.serveHTTP(rec1, req1)

	if rec1.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec1.Code)
	}
	if rec1.Header().Get("X-Upstream-Header") != "tinypass-ok" {
		t.Fatalf("custom header not forwarded")
	}

	// 5xx request (should increment 5xx and record anomaly sample)
	req2 := httptest.NewRequest(http.MethodGet, "http://demo.local/fail", nil)
	req2.Host = "demo.local"
	rec2 := httptest.NewRecorder()
	eng.serveHTTP(rec2, req2)
	if rec2.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", rec2.Code)
	}

	// Drain native L7 metrics
	metrics, samples := eng.DrainMetrics("node-local")
	if len(metrics) != 1 {
		t.Fatalf("expected 1 domain metric, got %d", len(metrics))
	}
	m := metrics[0]
	if m.ReqCount != 2 || m.Status2xx != 1 || m.Status5xx != 1 {
		t.Fatalf("unexpected L7 counts: req=%d 2xx=%d 5xx=%d", m.ReqCount, m.Status2xx, m.Status5xx)
	}
	if len(samples) != 1 || samples[0].Path != "/fail" || samples[0].Status != 500 {
		t.Fatalf("expected 5xx sample to be captured, got %+v", samples)
	}
}

func TestCertificateStatusLifecycle(t *testing.T) {
	eng := NewEngine(":0", ":0", "", true, t.TempDir(), slog.New(slog.NewTextHandler(io.Discard, nil)))

	if status, exp, _ := eng.CertificateStatus("app.example.com"); status != "pending" || exp != 0 {
		t.Fatalf("expected pending with no expiry, got status=%q exp=%d", status, exp)
	}

	_ = eng.handleCertEvent(context.Background(), "cert_failed", map[string]any{
		"identifier": "app.example.com",
		"error":      errors.New("dns record not pointing to this server"),
	})
	status, _, lastErr := eng.CertificateStatus("app.example.com")
	if status != "error" || !strings.Contains(lastErr, "dns record") {
		t.Fatalf("expected error state with reason, got status=%q err=%q", status, lastErr)
	}

	_ = eng.handleCertEvent(context.Background(), "cert_obtained", map[string]any{"identifier": "app.example.com"})
	if status, _, _ := eng.CertificateStatus("app.example.com"); status == "error" {
		t.Fatalf("expected failure state to be cleared after cert_obtained, got %q", status)
	}

	eng.RecordCertError("192.168.1.10", "automatic HTTPS requires a public domain name")
	if status, _, _ := eng.CertificateStatus("192.168.1.10"); status != "error" {
		t.Fatalf("expected IP host to be marked as error, got %q", status)
	}

	// RetryHostCertificates must clear prior error state and cancel any old per-host retry job.
	canceledOld := false
	oldDone := make(chan struct{})
	oldJob := &certHostJob{
		cancel: func() {
			canceledOld = true
			// Hold the replacement here until it is canceled, before it can contact ACME.
			<-oldDone
		},
		done: oldDone,
	}
	eng.manageMu.Lock()
	eng.hostJobs["retry.example.com"] = oldJob
	eng.manageMu.Unlock()
	eng.RecordCertError("retry.example.com", "temporary dns failure")
	eng.RetryHostCertificates([]string{"retry.example.com"})
	eng.manageMu.Lock()
	job := eng.hostJobs["retry.example.com"]
	eng.manageMu.Unlock()
	if job == nil || job == oldJob {
		t.Fatal("expected a replacement certificate job")
	}
	job.cancel()
	close(oldDone)
	<-job.done
	if !canceledOld {
		t.Fatal("expected the previous certificate job to be canceled")
	}
	if status, _, lastErr := eng.CertificateStatus("retry.example.com"); status != "pending" || lastErr != "" {
		t.Fatalf("expected RetryHostCertificates to reset error to pending, got status=%q err=%q", status, lastErr)
	}

	// Listen error on HTTPS port must immediately surface via CertificateStatus.
	eng.setListenErr(true, "bind: address already in use")
	if status, _, lastErr := eng.CertificateStatus("blocked.example.com"); status != "error" || !strings.Contains(lastErr, "address already in use") {
		t.Fatalf("expected https listen error to surface, got status=%q err=%q", status, lastErr)
	}
	eng.setListenErr(true, "")
}

func TestReverseProxySelfHealsOnStaleOrLateUpstream(t *testing.T) {
	// Closed server simulates a dead/restarted container IP
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := dead.URL
	dead.Close()

	// Fresh live server simulates the newly resolved/routable container endpoint
	live := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("recovered-ok"))
	}))
	defer live.Close()

	eng := NewEngine(":0", ":0", "", true, t.TempDir(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	resolveCalls := 0
	eng.SetUpstreamResolver(func(ctx context.Context, spec hub.ProxyRouteSpec) (string, error) {
		resolveCalls++
		return live.URL, nil
	})

	svc := &store.Service{ID: "svc-heal", Name: "app"}
	eng.UpdateRoutes([]hub.ProxyRouteSpec{
		{
			DomainID:    "dom-stale",
			ServiceID:   svc.ID,
			Host:        "stale.local",
			PathPrefix:  "/",
			UpstreamURL: deadURL,
			Service:     svc,
		},
		{
			DomainID:    "dom-late",
			ServiceID:   svc.ID,
			Host:        "late.local",
			PathPrefix:  "/",
			UpstreamURL: "", // service was not up yet during initial SyncRoutes
			Service:     svc,
		},
	})

	// 1. Stale upstream automatically heals and succeeds with 200
	req1 := httptest.NewRequest(http.MethodGet, "http://stale.local/ping", nil)
	req1.Host = "stale.local"
	rec1 := httptest.NewRecorder()
	eng.serveHTTP(rec1, req1)
	if rec1.Code != http.StatusOK || rec1.Body.String() != "recovered-ok" {
		t.Fatalf("expected stale route to self-heal with 200, got %d %q", rec1.Code, rec1.Body.String())
	}

	// 2. Late-started service resolves lazily on first request
	req2 := httptest.NewRequest(http.MethodGet, "http://late.local/ping", nil)
	req2.Host = "late.local"
	rec2 := httptest.NewRecorder()
	eng.serveHTTP(rec2, req2)
	if rec2.Code != http.StatusOK || rec2.Body.String() != "recovered-ok" {
		t.Fatalf("expected late route to resolve with 200, got %d %q", rec2.Code, rec2.Body.String())
	}
	if resolveCalls != 2 {
		t.Fatalf("expected 2 resolver calls, got %d", resolveCalls)
	}
}
