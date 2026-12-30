package api

import (
	"context"
	"crypto/rand"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"golang.org/x/net/idna"

	"github.com/tinypass/tinypass/internal/auth"
)

type domainLookup func(context.Context, string, string) ([]netip.Addr, error)

var domainProfile = idna.New(idna.MapForLookup(), idna.BidiRule(), idna.VerifyDNSLength(true))

func normalizeDomainHost(raw string) string {
	raw = strings.TrimSuffix(strings.TrimSpace(raw), ".")
	name, wildcard := strings.CutPrefix(raw, "*.")
	host, err := domainProfile.ToASCII(name)
	if err != nil || host == "" || strings.HasSuffix(host, ".") || net.ParseIP(host) != nil {
		return ""
	}
	if wildcard {
		host = "*." + host
	}
	if len(host) > 253 {
		return ""
	}
	return strings.ToLower(host)
}

type domainDNSCheck struct {
	Host       string   `json:"host"`
	ExpectedIP string   `json:"expected_ip"`
	Addresses  []string `json:"addresses"`
	Status     string   `json:"status"`
}

func (s *Server) checkDomainDNS(ctx context.Context, host, expectedIP string) domainDNSCheck {
	result := domainDNSCheck{Host: host, ExpectedIP: expectedIP, Addresses: []string{}}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	// Query the absolute name so the server's DNS search suffix cannot match it.
	query := host
	if strings.HasPrefix(host, "*.") {
		// Verify wildcard records with a fresh label, not the literal asterisk.
		query = rand.Text()[:min(12, 254-len(host))] + host[1:]
	}
	addrs, err := s.lookupIP(ctx, "ip", query+".")
	for _, ip := range addrs {
		if ip.IsValid() {
			result.Addresses = append(result.Addresses, ip.Unmap().String())
		}
	}
	slices.Sort(result.Addresses)
	result.Addresses = slices.Compact(result.Addresses)
	var dnsErr *net.DNSError
	switch {
	case err != nil && !(errors.As(err, &dnsErr) && dnsErr.IsNotFound):
		result.Status = "lookup_failed"
	case len(result.Addresses) == 0:
		result.Status = "unresolved"
	case expectedIP == "":
		result.Status = "no_public_ip"
	case slices.Contains(result.Addresses, expectedIP):
		result.Status = "matched"
	default:
		result.Status = "mismatch"
	}
	return result
}

// validateDomainBinding runs before any service, route or certificate is created.
// Explicit overrides allow proxied domains whose public records point to a CDN.
func (s *Server) validateDomainBinding(w http.ResponseWriter, r *http.Request, nodeID, raw string, skipDNS bool) string {
	host := normalizeDomainHost(raw)
	if host == "" {
		writeErr(w, http.StatusBadRequest, "请输入有效的域名，不含协议、端口或路径")
		return ""
	}
	node, err := s.store.GetNodeByID(r.Context(), nodeID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "node not found")
		return ""
	}
	if !skipDNS {
		check := s.checkDomainDNS(r.Context(), host, node.PublicIP())
		if check.Status != "matched" {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
				"error":     "域名解析尚未确认指向节点公网 IP",
				"code":      "dns_check_failed",
				"dns_check": check,
			})
			return ""
		}
	}
	return host
}

// Existing bindings can outlive a node move or a DNS change. Recheck them
// against the service's current node without modifying the route.
func (s *Server) handleCheckDomainDNS(w http.ResponseWriter, r *http.Request) {
	domain, err := s.store.GetDomainByID(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "domain not found")
		return
	}
	svc, err := s.store.GetServiceByID(r.Context(), domain.ServiceID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "service not found")
		return
	}
	if !s.auth.CanReadProject(r.Context(), auth.UserFromContext(r.Context()), svc.ProjectID) {
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if host := s.validateDomainBinding(w, r, svc.NodeID, domain.Host, false); host != "" {
		writeJSON(w, http.StatusOK, map[string]string{"status": "matched", "host": host})
	}
}
