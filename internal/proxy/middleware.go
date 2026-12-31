package proxy

import (
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

type ipFilter struct {
	ips  []net.IP
	nets []*net.IPNet
}

func parseIPList(raw string) *ipFilter {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	f := &ipFilter{}
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '\n' || r == '\r' || r == ';' || r == ' ' || r == '\t'
	})
	for _, entry := range fields {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if strings.Contains(entry, "/") {
			if _, ipNet, err := net.ParseCIDR(entry); err == nil && ipNet != nil {
				f.nets = append(f.nets, ipNet)
			}
			continue
		}
		if ip := net.ParseIP(entry); ip != nil {
			f.ips = append(f.ips, ip)
		}
	}
	if len(f.ips) == 0 && len(f.nets) == 0 {
		return nil
	}
	return f
}

func (f *ipFilter) contains(ip net.IP) bool {
	if f == nil || ip == nil {
		return false
	}
	for _, item := range f.ips {
		if item.Equal(ip) {
			return true
		}
	}
	for _, n := range f.nets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

type ipTokenBucket struct {
	tokens   float64
	lastSeen time.Time
}

type perIPRateLimiter struct {
	rps   float64
	burst float64

	mu      sync.Mutex
	buckets map[string]*ipTokenBucket
	lastGC  time.Time
}

func newPerIPRateLimiter(rps int) *perIPRateLimiter {
	if rps <= 0 {
		return nil
	}
	burst := float64(rps * 2)
	if burst < 2 {
		burst = 2
	}
	return &perIPRateLimiter{
		rps:     float64(rps),
		burst:   burst,
		buckets: make(map[string]*ipTokenBucket),
		lastGC:  time.Now(),
	}
}

func (l *perIPRateLimiter) allow(ip string) bool {
	if l == nil {
		return true
	}
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()

	if len(l.buckets) > 4096 && now.Sub(l.lastGC) > 30*time.Second {
		for k, b := range l.buckets {
			if now.Sub(b.lastSeen) > 2*time.Minute {
				delete(l.buckets, k)
			}
		}
		l.lastGC = now
	}

	b, ok := l.buckets[ip]
	if !ok {
		l.buckets[ip] = &ipTokenBucket{tokens: l.burst - 1, lastSeen: now}
		return true
	}
	elapsed := now.Sub(b.lastSeen).Seconds()
	b.lastSeen = now
	b.tokens += elapsed * l.rps
	if b.tokens > l.burst {
		b.tokens = l.burst
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens -= 1
	return true
}

func extractClientIP(r *http.Request) (string, net.IP) {
	host := strings.TrimSpace(r.RemoteAddr)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return host, net.ParseIP(host)
}

func parseCustomCertificate(certPEM, keyPEM string) (*tls.Certificate, error) {
	cert, err := tls.X509KeyPair([]byte(certPEM), []byte(keyPEM))
	if err != nil {
		return nil, err
	}
	if len(cert.Certificate) > 0 {
		if leaf, perr := x509.ParseCertificate(cert.Certificate[0]); perr == nil {
			cert.Leaf = leaf
		}
	}
	return &cert, nil
}

func matchCustomCert(certs map[string]*tls.Certificate, serverName string) *tls.Certificate {
	if len(certs) == 0 {
		return nil
	}
	name := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(serverName), "."))
	if name == "" {
		return nil
	}
	if c, ok := certs[name]; ok {
		return c
	}
	if dot := strings.IndexByte(name, '.'); dot > 0 {
		wild := "*" + name[dot:]
		if c, ok := certs[wild]; ok {
			return c
		}
	}
	return nil
}

func (c *compiledRoute) enforceSecurityAndRedirect(w http.ResponseWriter, r *http.Request) bool {
	ipStr, ip := extractClientIP(r)

	// 1. IP Allowlist / Denylist
	if c.ipAllow != nil && !c.ipAllow.contains(ip) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"access denied by IP allowlist"}`))
		return true
	}
	if c.ipDeny != nil && c.ipDeny.contains(ip) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"access denied by IP denylist"}`))
		return true
	}

	// 2. Per-IP Rate Limiting
	if c.limiter != nil && !c.limiter.allow(ipStr) {
		w.Header().Set("Retry-After", "1")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":"rate limit exceeded"}`))
		return true
	}

	// 3. HTTP Basic Authentication
	if c.spec.BasicAuthUser != "" && c.spec.BasicAuthPass != "" {
		u, p, ok := r.BasicAuth()
		userOK := subtle.ConstantTimeCompare([]byte(u), []byte(c.spec.BasicAuthUser)) == 1
		passOK := subtle.ConstantTimeCompare([]byte(p), []byte(c.spec.BasicAuthPass)) == 1
		if !ok || !userOK || !passOK {
			w.Header().Set("WWW-Authenticate", `Basic realm="tinyPass Protected"`)
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("Unauthorized"))
			return true
		}
	}

	// 4. URL Redirect (301 / 302)
	if redir := strings.TrimSpace(c.spec.RedirectURL); redir != "" {
		code := c.spec.RedirectCode
		if code != http.StatusFound && code != http.StatusTemporaryRedirect && code != http.StatusPermanentRedirect {
			code = http.StatusMovedPermanently
		}
		target := redir
		if parsed, err := url.Parse(redir); err == nil && (parsed.Path == "" || parsed.Path == "/") && parsed.RawQuery == "" {
			target = strings.TrimRight(redir, "/") + r.URL.RequestURI()
		}
		http.Redirect(w, r, target, code)
		return true
	}
	return false
}
