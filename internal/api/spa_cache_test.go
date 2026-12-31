package api

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestServeSPAGzipAndCacheHeaders(t *testing.T) {
	mockFS := fstest.MapFS{
		"index.html":          {Data: []byte("<!doctype html><html><body>tinyPass</body></html>")},
		"assets/app-abc12.js": {Data: []byte(strings.Repeat("console.log('tinypass');", 100))},
		"assets/logo.png":     {Data: []byte{0x89, 0x50, 0x4e, 0x47}},
	}
	s := &Server{webFS: mockFS}

	// 1. Hashed JS asset with gzip support should return gzip + immutable Cache-Control
	req := httptest.NewRequest(http.MethodGet, "/assets/app-abc12.js", nil)
	req.Header.Set("Accept-Encoding", "gzip, deflate")
	rec := httptest.NewRecorder()
	s.serveSPA(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); !strings.Contains(got, "immutable") {
		t.Fatalf("expected immutable Cache-Control for /assets/*, got %q", got)
	}
	if got := rec.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("expected gzip Content-Encoding, got %q", got)
	}
	gr, err := gzip.NewReader(rec.Body)
	if err != nil {
		t.Fatalf("invalid gzip body: %v", err)
	}
	decoded, err := io.ReadAll(gr)
	_ = gr.Close()
	if err != nil || string(decoded) != strings.Repeat("console.log('tinypass');", 100) {
		t.Fatalf("decoded gzip mismatch: err=%v len=%d", err, len(decoded))
	}

	// 2. Binary PNG asset should NOT be gzip-encoded, but should still be immutable
	pngReq := httptest.NewRequest(http.MethodGet, "/assets/logo.png", nil)
	pngReq.Header.Set("Accept-Encoding", "gzip")
	pngRec := httptest.NewRecorder()
	s.serveSPA(pngRec, pngReq)
	if pngRec.Code != http.StatusOK || pngRec.Header().Get("Content-Encoding") != "" {
		t.Fatalf("expected raw PNG without gzip, code=%d enc=%q", pngRec.Code, pngRec.Header().Get("Content-Encoding"))
	}
	if !strings.Contains(pngRec.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("expected immutable Cache-Control for PNG asset")
	}

	// 3. SPA route fallback returns index.html with no-cache
	spaReq := httptest.NewRequest(http.MethodGet, "/monitoring/servers/local", nil)
	spaReq.Header.Set("Accept-Encoding", "gzip")
	spaRec := httptest.NewRecorder()
	s.serveSPA(spaRec, spaReq)
	if spaRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for SPA fallback, got %d", spaRec.Code)
	}
	if got := spaRec.Header().Get("Cache-Control"); !strings.Contains(got, "no-cache") {
		t.Fatalf("expected no-cache for index.html fallback, got %q", got)
	}
}
