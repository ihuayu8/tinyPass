package monitor

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/tinypass/tinypass/internal/netutil"
)

// Heartbeats run every few seconds. Refresh infrequently and keep the last
// successful address through transient lookup failures.
type publicIPCache struct {
	mu   sync.Mutex
	ip   string
	next time.Time
}

func (c *publicIPCache) get(ctx context.Context, probe func(context.Context) string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Now().Before(c.next) {
		return c.ip
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if ip := netutil.PublicIP(probe(ctx)); ip != "" {
		c.ip = ip
		c.next = time.Now().Add(15 * time.Minute)
	} else {
		c.next = time.Now().Add(time.Minute)
	}
	return c.ip
}

func fetchPublicIP(ctx context.Context, endpoint, dialNetwork string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return ""
	}
	dialer := &net.Dialer{Timeout: 2 * time.Second}
	tr := &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(dCtx context.Context, _, addr string) (net.Conn, error) {
			return dialer.DialContext(dCtx, dialNetwork, addr)
		},
	}
	// Go directly to the IP reflector, bypassing any outbound HTTP proxy.
	client := &http.Client{Transport: tr}
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64))
	if err != nil {
		return ""
	}
	return netutil.PublicIP(string(raw))
}

func detectPublicIP(ctx context.Context) string {
	if ip := netutil.PublicIP(os.Getenv("TINYPASS_PUBLIC_IP")); ip != "" {
		return ip
	}
	// A UDP route lookup works on hosts with a directly assigned address.
	// Inside Docker or behind NAT it usually only identifies a private interface.
	if conn, err := (&net.Dialer{}).DialContext(ctx, "udp4", "1.1.1.1:80"); err == nil {
		addr := conn.LocalAddr().(*net.UDPAddr)
		_ = conn.Close()
		if ip := netutil.PublicIP(addr.IP.String()); ip != "" {
			return ip
		}
	}
	// Prefer public IPv4 on dual-stack hosts (AWS Lightsail/EC2, etc.) because DNS A records
	// and cloud firewall rules commonly open IPv4 separately from IPv6.
	if ip := fetchPublicIP(ctx, "https://api.ipify.org", "tcp4"); ip != "" {
		return ip
	}
	return fetchPublicIP(ctx, "https://api64.ipify.org", "tcp")
}
