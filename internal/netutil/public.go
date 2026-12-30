package netutil

import (
	"net"
	"net/netip"
	"strings"
)

var nonPublicRanges = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
}

// PublicIP returns a canonical address suitable for an Internet-facing link.
func PublicIP(raw string) string {
	ip, err := netip.ParseAddr(strings.TrimSpace(raw))
	if err != nil || ip.Zone() != "" {
		return ""
	}
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return ""
	}
	for _, prefix := range nonPublicRanges {
		if prefix.Contains(ip) {
			return ""
		}
	}
	return ip.String()
}

// PreferPublicIPv4 returns the first valid public IPv4 address from candidates,
// falling back to the first valid public IPv6 address if no IPv4 candidate exists.
func PreferPublicIPv4(candidates ...string) string {
	var v6Fallback string
	for _, raw := range candidates {
		pub := PublicIP(raw)
		if pub == "" {
			continue
		}
		if ip, err := netip.ParseAddr(pub); err == nil && ip.Is4() {
			return pub
		}
		if v6Fallback == "" {
			v6Fallback = pub
		}
	}
	return v6Fallback
}

// ReachableIP returns a canonical non-loopback, non-unspecified, non-link-local unicast IP
// (either public or private LAN/VPC). Returns "" for 127.x, ::1, 0.0.0.0, link-local, or invalid input.
func ReachableIP(raw string) string {
	ip, err := netip.ParseAddr(strings.TrimSpace(raw))
	if err != nil || ip.Zone() != "" {
		return ""
	}
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsLoopback() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() {
		return ""
	}
	return ip.String()
}

// PrivateIP returns a canonical private/LAN unicast IP (RFC1918 / CGNAT / IPv6 ULA).
func PrivateIP(raw string) string {
	s := ReachableIP(raw)
	if s == "" || PublicIP(s) != "" {
		return ""
	}
	return s
}

// IsLoopbackOrUnspecified reports whether a host or host:port string refers to a loopback or unspecified address.
func IsLoopbackOrUnspecified(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return true
	}
	if host, _, err := net.SplitHostPort(s); err == nil {
		s = host
	}
	s = strings.Trim(s, "[]")
	if strings.EqualFold(s, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(s)
	if err != nil {
		return false
	}
	ip = ip.Unmap()
	return ip.IsLoopback() || ip.IsUnspecified() || ip.IsLinkLocalUnicast()
}

// DetectLocalIP returns the host's best non-loopback IPv4 address (public or private LAN),
// avoiding loopback and Docker internal bridge interfaces where possible.
func DetectLocalIP() string {
	// Fast outbound route probe (does not transmit any packet).
	if conn, err := net.Dial("udp4", "1.1.1.1:80"); err == nil {
		addr, ok := conn.LocalAddr().(*net.UDPAddr)
		_ = conn.Close()
		if ok {
			if ip := ReachableIP(addr.IP.String()); ip != "" {
				return ip
			}
		}
	}

	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	var fallback string
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		name := strings.ToLower(iface.Name)
		isVirtual := strings.HasPrefix(name, "docker") || strings.HasPrefix(name, "br-") ||
			strings.HasPrefix(name, "veth") || strings.HasPrefix(name, "cni") ||
			strings.HasPrefix(name, "flannel") || strings.HasPrefix(name, "virbr")
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if ip == nil {
				continue
			}
			v4 := ip.To4()
			if v4 == nil {
				continue
			}
			cand := ReachableIP(v4.String())
			if cand == "" {
				continue
			}
			if !isVirtual {
				return cand
			}
			if fallback == "" {
				fallback = cand
			}
		}
	}
	return fallback
}
