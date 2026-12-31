package proxy

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mholt/acmez/v3/acme"

	"github.com/tinypass/tinypass/internal/hub"
)

func generateTestCertPEM(t *testing.T, dnsName string, validFor time.Duration) (certPEM, keyPEM string) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: dnsName},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(validFor),
		DNSNames:     []string{dnsName},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	certPEM = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	keyPEM = string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}))
	return certPEM, keyPEM
}

func TestProxySecurityMiddlewaresAndCustomCert(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Seen-Custom", r.Header.Get("X-Proxy-Tag"))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("hello-upstream"))
	}))
	defer upstream.Close()

	eng := NewEngine(":0", ":0", "", true, t.TempDir(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	certPEM, keyPEM := generateTestCertPEM(t, "secure.example.com", 30*24*time.Hour)

	eng.UpdateRoutes([]hub.ProxyRouteSpec{
		{
			DomainID:      "dom-secure",
			ServiceID:     "svc-1",
			Host:          "secure.example.com",
			PathPrefix:    "/",
			UpstreamURL:   upstream.URL,
			HTTPSEnabled:  true,
			CustomCertPEM: certPEM,
			CustomKeyPEM:  keyPEM,
			BasicAuthUser: "alice",
			BasicAuthPass: "secret123",
			IPAllowlist:   "10.0.0.0/8, 192.168.1.5",
			IPDenylist:    "10.0.0.99",
			RateLimitRPS:  1,
			CustomHeaders: map[string]string{"X-Proxy-Tag": "tinypass-v2"},
		},
		{
			DomainID:     "dom-redir",
			ServiceID:    "svc-2",
			Host:         "old.example.com",
			PathPrefix:   "/",
			UpstreamURL:  upstream.URL,
			RedirectURL:  "https://new.example.com",
			RedirectCode: 301,
		},
	})

	// 1. Custom certificate status check
	st, exp, lastErr := eng.CertificateStatus("secure.example.com")
	if st != "active" || exp <= time.Now().Unix() || lastErr != "" {
		t.Fatalf("expected active custom cert, got status=%q exp=%d err=%q", st, exp, lastErr)
	}

	// 2. IP allowlist blocks unauthorized IP
	req := httptest.NewRequest(http.MethodGet, "http://secure.example.com/", nil)
	req.RemoteAddr = "203.0.113.10:12345"
	rec := httptest.NewRecorder()
	eng.serveHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-allowlisted IP, got %d", rec.Code)
	}

	// 3. IP denylist blocks denied IP even inside allowlisted CIDR
	req = httptest.NewRequest(http.MethodGet, "http://secure.example.com/", nil)
	req.RemoteAddr = "10.0.0.99:12345"
	rec = httptest.NewRecorder()
	eng.serveHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for denylisted IP, got %d", rec.Code)
	}

	// 4. Missing Basic Auth returns 401
	req = httptest.NewRequest(http.MethodGet, "http://secure.example.com/", nil)
	req.RemoteAddr = "192.168.1.5:12345"
	rec = httptest.NewRecorder()
	eng.serveHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Header().Get("WWW-Authenticate"), "Basic") {
		t.Fatalf("expected 401 Basic Auth challenge, got %d", rec.Code)
	}

	// 5. Valid IP + Basic Auth succeeds and injects custom header
	req = httptest.NewRequest(http.MethodGet, "http://secure.example.com/", nil)
	req.RemoteAddr = "192.168.1.5:12345"
	req.SetBasicAuth("alice", "secret123")
	rec = httptest.NewRecorder()
	eng.serveHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("X-Seen-Custom") != "tinypass-v2" {
		t.Fatalf("expected 200 with custom header, got %d header=%q", rec.Code, rec.Header().Get("X-Seen-Custom"))
	}

	// 6. Burst exceeding rate limit (RPS=1, burst=2 already consumed 2 tokens on 192.168.1.5) returns 429
	req = httptest.NewRequest(http.MethodGet, "http://secure.example.com/", nil)
	req.RemoteAddr = "192.168.1.5:12345"
	req.SetBasicAuth("alice", "secret123")
	rec = httptest.NewRecorder()
	eng.serveHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 rate limit exceeded, got %d", rec.Code)
	}

	// 7. Redirect rule returns 301 preserving path & query
	req = httptest.NewRequest(http.MethodGet, "http://old.example.com/docs?q=1", nil)
	req.RemoteAddr = "1.2.3.4:5555"
	rec = httptest.NewRecorder()
	eng.serveHTTP(rec, req)
	if rec.Code != http.StatusMovedPermanently || rec.Header().Get("Location") != "https://new.example.com/docs?q=1" {
		t.Fatalf("expected 301 redirect preserving URI, got %d -> %q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestAliyunAndTencentDNS01Solvers(t *testing.T) {
	sig1 := SignAliyunRPC("GET", map[string]string{"Action": "DescribeDomains", "Version": "2015-01-09"}, "test-secret")
	if sig1 == "" {
		t.Fatal("expected non-empty Aliyun RPC signature")
	}
	tcAuth := SignTencentTC3("AKIDtest", "SKtest", "dnspod", "dnspod.tencentcloudapi.com", []byte(`{"Domain":"example.com"}`), 1700000000)
	if !strings.HasPrefix(tcAuth, "TC3-HMAC-SHA256 Credential=AKIDtest/") || !strings.Contains(tcAuth, "Signature=") {
		t.Fatalf("unexpected Tencent TC3 Authorization header: %q", tcAuth)
	}

	// Mock Aliyun RPC server
	aliSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("Action") {
		case "DescribeDomains":
			_, _ = w.Write([]byte(`{"Domains":{"Domain":[{"DomainName":"example.com"}]}}`))
		case "AddDomainRecord":
			_, _ = w.Write([]byte(`{"RecordId":"rec-ali-1"}`))
		case "DeleteDomainRecord":
			_, _ = w.Write([]byte(`{"RecordId":"rec-ali-1"}`))
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer aliSrv.Close()

	ali := NewAliyunDNS01Solver("AK", "SK")
	ali.endpoint = aliSrv.URL + "/"
	ch := acme.Challenge{
		Token:            "tok-1",
		KeyAuthorization: "key-auth-val",
		Identifier:       acme.Identifier{Type: "dns", Value: "app.example.com"},
	}
	if err := ali.Present(context.Background(), ch); err != nil {
		t.Fatalf("Aliyun Present failed: %v", err)
	}
	if err := ali.CleanUp(context.Background(), ch); err != nil {
		t.Fatalf("Aliyun CleanUp failed: %v", err)
	}

	// Mock Tencent DNSPod server
	txSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("X-TC-Action") {
		case "DescribeDomainList":
			_, _ = w.Write([]byte(`{"Response":{"DomainList":[{"Name":"example.com"}]}}`))
		case "CreateRecord":
			_, _ = w.Write([]byte(`{"Response":{"RecordId":12345}}`))
		case "DeleteRecord":
			_, _ = w.Write([]byte(`{"Response":{"RequestId":"req-1"}}`))
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer txSrv.Close()

	tx := NewTencentDNSPodSolver("SID", "SKEY")
	tx.endpoint = txSrv.URL + "/"
	if err := tx.Present(context.Background(), ch); err != nil {
		t.Fatalf("Tencent Present failed: %v", err)
	}
	if err := tx.CleanUp(context.Background(), ch); err != nil {
		t.Fatalf("Tencent CleanUp failed: %v", err)
	}
}
