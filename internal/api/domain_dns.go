package api

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"golang.org/x/net/idna"

	"github.com/tinypass/tinypass/internal/auth"
	"github.com/tinypass/tinypass/internal/netutil"
	"github.com/tinypass/tinypass/internal/store"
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
	Host        string   `json:"host"`
	ExpectedIP  string   `json:"expected_ip"`
	ExpectedIPs []string `json:"expected_ips,omitempty"`
	MatchedIP   string   `json:"matched_ip,omitempty"`
	Addresses   []string `json:"addresses"`
	Status      string   `json:"status"`
}

func (s *Server) checkDomainDNS(ctx context.Context, host, expectedIP string) domainDNSCheck {
	var expected []string
	if ip := strings.TrimSpace(expectedIP); ip != "" {
		expected = []string{ip}
	}
	return s.checkDomainDNSAgainstIPs(ctx, host, expected)
}

func (s *Server) checkDomainDNSAgainstIPs(ctx context.Context, host string, expectedIPs []string) domainDNSCheck {
	cleanExpected := make([]string, 0, len(expectedIPs))
	seen := make(map[string]bool, len(expectedIPs))
	for _, raw := range expectedIPs {
		ip := strings.TrimSpace(raw)
		if ip == "" || seen[ip] {
			continue
		}
		seen[ip] = true
		cleanExpected = append(cleanExpected, ip)
	}
	primaryExpected := ""
	if len(cleanExpected) > 0 {
		primaryExpected = cleanExpected[0]
	}

	result := domainDNSCheck{
		Host:        host,
		ExpectedIP:  primaryExpected,
		ExpectedIPs: cleanExpected,
		Addresses:   []string{},
	}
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

	matchedIP := ""
	for _, exp := range cleanExpected {
		if slices.Contains(result.Addresses, exp) {
			matchedIP = exp
			break
		}
	}

	var dnsErr *net.DNSError
	switch {
	case err != nil && !(errors.As(err, &dnsErr) && dnsErr.IsNotFound):
		result.Status = "lookup_failed"
	case len(result.Addresses) == 0:
		result.Status = "unresolved"
	case len(cleanExpected) == 0:
		result.Status = "no_public_ip"
	case matchedIP != "":
		result.Status = "matched"
		result.MatchedIP = matchedIP
	default:
		result.Status = "mismatch"
	}
	return result
}

// resolveClusterPublicIPs collects the public IPs of the target node and all other nodes
// in the cluster (Swarm member nodes + all visible cluster nodes), with node.PublicIP() first.
func (s *Server) resolveClusterPublicIPs(ctx context.Context, node *store.Node) []string {
	var ips []string
	seen := map[string]bool{}
	addIP := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		if host, _, err := net.SplitHostPort(raw); err == nil {
			raw = host
		}
		if pub := netutil.PublicIP(raw); pub != "" && !seen[pub] {
			seen[pub] = true
			ips = append(ips, pub)
		}
	}

	if node != nil {
		addIP(node.PublicIP())
		addIP(node.HostIP)
		addIP(node.SystemInfo.PublicIP)
	}

	// Ensure Swarm topology cache is populated for online nodes if not cached yet.
	if node != nil && s.topology != nil && s.getCachedSwarmInfo(node.ID) == nil &&
		node.Status == "online" && node.DockerAvailable && s.hub != nil && s.hub.IsNodeOnline(node.ID) {
		iCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		if info, err := s.hub.InspectNodeSwarm(iCtx, node.ID); err == nil && info != nil {
			enrichSwarmClusterInfo(info, node)
			s.cacheSwarmClusterInfo(node.ID, info)
		}
		cancel()
	}

	allNodes, _ := s.store.ListNodes(ctx)
	visibleNodes := store.FilterVisibleNodes(allNodes)

	// Collect public IPs from Swarm members belonging to the target node's cluster first.
	if node != nil && s.topology != nil {
		var snap = s.monitor.Snapshot()
		agg := s.buildClusterAggregation(*node, visibleNodes, snap)
		for _, ms := range agg.MemberServers {
			addIP(ms.PublicIP)
			addIP(ms.HostIP)
			addIP(ms.SystemInfo.PublicIP)
		}
		if sw := s.getCachedSwarmInfo(node.ID); sw != nil {
			addIP(sw.PublicAdvertiseAddr)
			addIP(sw.AdvertiseAddr)
			for _, sn := range sw.SwarmNodes {
				addIP(sn.Addr)
				addIP(sn.ManagerAddr)
			}
		}
	}

	// Collect public IPs from all connected Swarm member agents.
	if s.hub != nil {
		for _, m := range s.hub.ListSwarmMembers("") {
			addIP(m.PublicIP)
			addIP(m.HostIP)
			addIP(m.SystemInfo.PublicIP)
		}
	}

	// Collect public IPs from all visible nodes in the cluster (and their cached Swarm members).
	for _, n := range visibleNodes {
		addIP(n.PublicIP())
		addIP(n.HostIP)
		addIP(n.SystemInfo.PublicIP)
		if s.topology != nil {
			if sw := s.getCachedSwarmInfo(n.ID); sw != nil {
				addIP(sw.PublicAdvertiseAddr)
				addIP(sw.AdvertiseAddr)
				for _, sn := range sw.SwarmNodes {
					addIP(sn.Addr)
					addIP(sn.ManagerAddr)
				}
			}
		}
	}

	return ips
}

// validateDomainBinding runs before any service, route or certificate is created.
// Explicit overrides allow proxied domains whose public records point to a CDN.
func (s *Server) validateDomainBinding(w http.ResponseWriter, r *http.Request, nodeID, raw string, skipDNS bool) string {
	host, _ := s.validateDomainBindingDetailed(w, r, nodeID, raw, skipDNS)
	return host
}

func (s *Server) validateDomainBindingDetailed(w http.ResponseWriter, r *http.Request, nodeID, raw string, skipDNS bool) (string, *domainDNSCheck) {
	host := normalizeDomainHost(raw)
	if host == "" {
		writeErr(w, http.StatusBadRequest, "请输入有效的域名，不含协议、端口或路径")
		return "", nil
	}
	node, err := s.store.GetNodeByID(r.Context(), nodeID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "node not found")
		return "", nil
	}
	if !skipDNS {
		expectedIPs := s.resolveClusterPublicIPs(r.Context(), node)
		check := s.checkDomainDNSAgainstIPs(r.Context(), host, expectedIPs)
		if check.Status != "matched" {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
				"error":     "域名解析尚未确认指向集群节点公网 IP",
				"code":      "dns_check_failed",
				"dns_check": check,
			})
			return "", &check
		}
		return host, &check
	}
	return host, nil
}

// Existing bindings can outlive a node move or a DNS change. Recheck them
// against the cluster's current nodes without modifying the route.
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
	if svc.NodeID != "" && domain.NodeID != svc.NodeID {
		_ = s.store.UpdateDomainNode(r.Context(), domain.ID, svc.NodeID)
		domain.NodeID = svc.NodeID
	}
	w.Header().Set("Cache-Control", "no-store")
	if host, check := s.validateDomainBindingDetailed(w, r, svc.NodeID, domain.Host, false); host != "" {
		if domain.HTTPSEnabled && domain.TLSStatus != "active" {
			if s.hub != nil {
				go func(nodeID, domainHost string) {
					rCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					defer cancel()
					_ = s.hub.SyncNodeRoutesWithTLSRetry(rCtx, nodeID, []string{domainHost}, false)
				}(domain.NodeID, domain.Host)
			}
			if s.monitor != nil {
				go func() {
					for _, delay := range []time.Duration{5 * time.Second, 14 * time.Second} {
						time.Sleep(delay)
						cCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
						s.monitor.RefreshDomainCertificates(cCtx)
						cancel()
					}
				}()
			}
		}
		resp := map[string]any{"status": "matched", "host": host}
		if check != nil {
			if check.MatchedIP != "" {
				resp["matched_ip"] = check.MatchedIP
			}
			if len(check.ExpectedIPs) > 0 {
				resp["expected_ips"] = check.ExpectedIPs
			}
		}
		writeJSON(w, http.StatusOK, resp)
	}
}

// handleRetryDomainTLS cancels any sleeping ACME backoff for the domain on its owning node
// (and peer cluster nodes) and immediately starts a fresh certificate issuance attempt
// with synchronous diagnostics (node online, proxy enabled, :80/:443 bind state, legacy agent check).
func (s *Server) handleRetryDomainTLS(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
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
	if !s.auth.CanWriteProject(r.Context(), u, svc.ProjectID) {
		writeErr(w, http.StatusForbidden, "write permission required")
		return
	}
	res, status, rerr := s.executeDomainTLSRetry(r.Context(), domain, svc)
	if rerr != nil {
		writeErr(w, status, rerr.Error())
		return
	}
	s.audit(r, "domain.tls.retry", "domain", domain.ID, map[string]any{
		"host":         domain.Host,
		"service_id":   svc.ID,
		"node_id":      domain.NodeID,
		"legacy_agent": res.LegacyAgent,
	})
	resp := map[string]any{"status": res.Status, "host": res.Host}
	if res.Warning != "" {
		resp["warning"] = res.Warning
	}
	if res.LegacyAgent {
		resp["legacy_agent"] = true
		resp["agent_version"] = res.AgentVersion
	}
	writeJSON(w, http.StatusAccepted, resp)
}

type domainTLSRetryOutput struct {
	Host             string
	Status           string
	Warning          string
	HTTPListenError  string
	HTTPSListenError string
	LegacyAgent      bool
	AgentVersion     string
}

func (s *Server) executeDomainTLSRetry(ctx context.Context, domain *store.Domain, svc *store.Service) (*domainTLSRetryOutput, int, error) {
	if !domain.HTTPSEnabled {
		return nil, http.StatusBadRequest, errors.New("该域名未启用自动 HTTPS")
	}

	targetNodeID := domain.NodeID
	if svc != nil && svc.NodeID != "" && domain.NodeID != svc.NodeID {
		targetNodeID = svc.NodeID
		_ = s.store.UpdateDomainNode(ctx, domain.ID, targetNodeID)
		domain.NodeID = targetNodeID
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(domain.Host)), "*.") {
		settings := s.store.GetAllSettings(ctx)
		if settings["dns01_provider"] != "cloudflare" || strings.TrimSpace(settings["cf_api_token"]) == "" {
			msg := "通配符域名需要配置 Cloudflare DNS-01 凭证（请在系统设置中配置 DNS-01）"
			_ = s.store.UpdateDomainTLSWithError(ctx, domain.ID, "error", 0, msg)
			return nil, http.StatusBadRequest, errors.New(msg)
		}
	}

	out := &domainTLSRetryOutput{
		Host:   domain.Host,
		Status: "retrying",
	}
	if s.hub != nil {
		retryCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		res, rerr := s.hub.RetryDomainTLS(retryCtx, targetNodeID, domain.Host)
		cancel()
		if rerr != nil {
			_ = s.store.UpdateDomainTLSWithError(ctx, domain.ID, "error", 0, rerr.Error())
			status := http.StatusBadGateway
			if res != nil && !res.ProxyEnabled {
				status = http.StatusBadRequest
			}
			return nil, status, rerr
		}
		if res != nil {
			out.HTTPListenError = res.HTTPListenError
			out.HTTPSListenError = res.HTTPSListenError
			out.AgentVersion = res.AgentVersion
			if res.HTTPSListenError != "" {
				msg := fmt.Sprintf("目标节点 HTTPS 443 端口监听失败: %s", res.HTTPSListenError)
				if res.HTTPListenError != "" {
					msg += fmt.Sprintf("；HTTP 80 端口监听失败: %s", res.HTTPListenError)
				}
				_ = s.store.UpdateDomainTLSWithError(ctx, domain.ID, "error", 0, msg)
				return out, http.StatusBadGateway, errors.New(msg)
			}
			if res.HTTPListenError != "" {
				out.Warning = fmt.Sprintf("目标节点 HTTP 80 端口监听失败 (%s)，已尝试通过 443 端口 TLS-ALPN-01 签发", res.HTTPListenError)
			}
			if res.LegacyAgent {
				out.LegacyAgent = true
				verLabel := ""
				if res.AgentVersion != "" {
					verLabel = " (v" + res.AgentVersion + ")"
				}
				out.Warning = fmt.Sprintf("已下发路由同步，但目标节点 Agent%s 版本较旧，不支持即时重试与证书状态回传；请先在「服务器集群」一键更新节点 Agent", verLabel)
			}
		}
	}

	_ = s.store.UpdateDomainTLSWithError(ctx, domain.ID, "pending", 0, out.Warning)
	if s.monitor != nil {
		go func() {
			for _, delay := range []time.Duration{4 * time.Second, 10 * time.Second, 20 * time.Second, 35 * time.Second} {
				time.Sleep(delay)
				cCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				s.monitor.RefreshDomainCertificates(cCtx)
				cancel()
			}
		}()
	}
	return out, http.StatusAccepted, nil
}
