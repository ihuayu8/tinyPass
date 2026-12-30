package netutil

import "testing"

func TestPublicIP(t *testing.T) {
	for _, raw := range []string{
		"", "example.test", "0.0.0.0", "127.0.0.1", "10.0.0.1", "172.18.0.2", "192.168.1.3",
		"100.64.0.1", "169.254.1.2", "198.18.1.1", "224.0.0.1", "255.255.255.255",
		"::", "::1", "::ffff:10.0.1.2", "fd00::1", "fe80::2", "2001:db8::1%eth0",
	} {
		if ip := PublicIP(raw); ip != "" {
			t.Errorf("PublicIP(%q) = %q, expected no public address", raw, ip)
		}
	}
	for raw, want := range map[string]string{
		" 203.0.113.1\n":     "203.0.113.1",
		"::ffff:203.0.113.1": "203.0.113.1",
		"2001:db8:0:0::1":    "2001:db8::1",
	} {
		if ip := PublicIP(raw); ip != want {
			t.Errorf("PublicIP(%q) = %q, expected %q", raw, ip, want)
		}
	}
}

func TestPreferPublicIPv4(t *testing.T) {
	if got := PreferPublicIPv4("2406:da1c:130e:3e00::1", "13.239.97.149"); got != "13.239.97.149" {
		t.Fatalf("expected IPv4 over IPv6, got %q", got)
	}
	if got := PreferPublicIPv4("172.26.5.22", "2406:da1c:130e:3e00::1"); got != "2406:da1c:130e:3e00::1" {
		t.Fatalf("expected IPv6 fallback when no public IPv4 exists, got %q", got)
	}
	if got := PreferPublicIPv4("127.0.0.1", "172.26.5.22"); got != "" {
		t.Fatalf("expected empty for non-public IPs, got %q", got)
	}
}
