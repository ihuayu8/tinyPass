package proxy

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/tinypass/tinypass/internal/hub"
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
