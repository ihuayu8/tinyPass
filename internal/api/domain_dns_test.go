package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/store"
)

func TestNormalizeDomainHost(t *testing.T) {
	for _, invalid := range []string{"", ".", ".app.test", "a..test", "a.test..", "http://app.test", "app.test:80", "app.test/docs", "127.0.0.1", strings.Repeat("x", 64) + ".test"} {
		if got := normalizeDomainHost(invalid); got != "" {
			t.Errorf("invalid domain %q normalized to %q", invalid, got)
		}
	}
	if got := normalizeDomainHost(" *.Bücher.Example. "); got != "*.xn--bcher-kva.example" {
		t.Fatalf("unexpected wildcard domain %q", got)
	}
	s := Server{lookupIP: func(_ context.Context, _, host string) ([]netip.Addr, error) {
		if !strings.HasSuffix(host, ".example.test.") || strings.Contains(host, "*") {
			t.Fatalf("unexpected wildcard lookup %q", host)
		}
		return []netip.Addr{netip.MustParseAddr("203.0.113.10")}, nil
	}}
	result := s.checkDomainDNS(t.Context(), "*.example.test", "203.0.113.10")
	if result.Status != "matched" || result.Host != "*.example.test" {
		t.Fatalf("unexpected wildcard check %+v", result)
	}
}

func TestCheckDomainDNS(t *testing.T) {
	const v4, v6 = "203.0.113.17", "2001:db8::1"
	answers := []netip.Addr{netip.MustParseAddr(v4), netip.MustParseAddr("::ffff:" + v4), netip.MustParseAddr(v6)}
	for _, tc := range []struct {
		expected string
		addrs    []netip.Addr
		err      error
		status   string
	}{
		{v4, answers, nil, "matched"},
		{v6, answers, nil, "matched"},
		{"203.0.113.2", answers, nil, "mismatch"},
		{"", answers, nil, "no_public_ip"},
		{v4, nil, nil, "unresolved"},
		{v4, nil, &net.DNSError{IsNotFound: true}, "unresolved"},
		{v4, nil, context.DeadlineExceeded, "lookup_failed"},
	} {
		t.Run(tc.status, func(t *testing.T) {
			s := Server{lookupIP: func(ctx context.Context, network, host string) ([]netip.Addr, error) {
				if _, ok := ctx.Deadline(); !ok || network != "ip" || host != "app.example.test." {
					t.Fatal("expected a bounded absolute A/AAAA query")
				}
				return tc.addrs, tc.err
			}}
			got := s.checkDomainDNS(t.Context(), "app.example.test", tc.expected)
			if got.Status != tc.status || got.ExpectedIP != tc.expected || got.Addresses == nil {
				t.Fatalf("check = %+v, want status %q for %s", got, tc.status, tc.expected)
			}
			if len(tc.addrs) != 0 && !slices.Equal(got.Addresses, []string{v6, v4}) {
				t.Fatalf("unexpected normalized addresses %v", got.Addresses)
			}
		})
	}
}

func TestDomainBindingChecksNodePublicIPBeforeWriting(t *testing.T) {
	s, st, _, nodeID, token := setupNodeVisibilityServer(t, true)
	ctx := t.Context()
	const publicIP = "203.0.113.11"
	info := store.NodeSystemInfo{PublicIP: publicIP}
	if err := st.UpdateNodeHeartbeat(ctx, nodeID, "online", "172.18.0.2", "v1", info, true); err != nil {
		t.Fatal(err)
	}
	project := &store.Project{Name: "DNS", Slug: "dns"}
	env, err := st.CreateProject(ctx, project)
	if err != nil {
		t.Fatal(err)
	}
	svc := &store.Service{ProjectID: project.ID, EnvironmentID: env.ID, NodeID: nodeID, Name: "demo", Image: "nginx"}
	if err := st.CreateService(ctx, svc); err != nil {
		t.Fatal(err)
	}
	resolved := "203.0.113.12"
	s.lookupIP = func(_ context.Context, _, host string) ([]netip.Addr, error) {
		if host != "app.example.test." {
			t.Fatalf("unexpected DNS lookup %q", host)
		}
		return []netip.Addr{netip.MustParseAddr(resolved)}, nil
	}
	router := s.Router()
	request := func(method, path, body string, want int) []byte {
		t.Helper()
		r := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s returned %d, want %d: %s", method, path, w.Code, want, w.Body.String())
		}
		return w.Body.Bytes()
	}
	var nodes []nodeWithMetrics
	if err := json.Unmarshal(request("GET", "/nodes", "", 200), &nodes); err != nil || len(nodes) != 1 || nodes[0].PublicIP != publicIP {
		t.Fatalf("unexpected nodes %+v, err %v", nodes, err)
	}
	path := "/services/" + svc.ID + "/domains"
	const body = `{"host":" App.Example.test. ","target_port":8080,"node_id":"other"}`
	var failed struct {
		Code  string         `json:"code"`
		Check domainDNSCheck `json:"dns_check"`
	}
	if err := json.Unmarshal(request("POST", path, body, 422), &failed); err != nil {
		t.Fatal(err)
	}
	if failed.Code != "dns_check_failed" || failed.Check.Status != "mismatch" || failed.Check.ExpectedIP != publicIP ||
		failed.Check.Host != "app.example.test" || !slices.Equal(failed.Check.Addresses, []string{resolved}) {
		t.Fatalf("unexpected DNS guidance %+v", failed)
	}
	template := fmt.Sprintf(`{"project_id":%q,"node_id":%q,"domain_host":"app.example.test","custom_template":{"id":"new","image":"nginx","service_type":"app"}}`, project.ID, nodeID)
	request("POST", "/templates/deploy", template, 422)
	if services, err := st.ListServicesByProject(ctx, project.ID); err != nil || len(services) != 1 {
		t.Fatalf("unexpected services after failed DNS check: %v, %v", services, err)
	}
	if domains, err := st.ListDomainsByNode(ctx, nodeID); err != nil || len(domains) != 0 {
		t.Fatalf("unexpected domains after failed DNS check: %v, %v", domains, err)
	}

	resolved = publicIP
	request("POST", path, body, 201)
	domains, err := st.ListDomainsByService(ctx, svc.ID)
	if err != nil || len(domains) != 1 || domains[0].Host != "app.example.test" || domains[0].NodeID != nodeID || domains[0].TargetPort != 8080 {
		t.Fatalf("unexpected binding after retry: %v, %v", domains, err)
	}
	recheck := "/domains/" + domains[0].ID + "/dns"
	request("GET", recheck, "", 200)
	resolved = "203.0.113.99"
	request("GET", recheck, "", 422)
	if updated, err := st.ListDomainsByService(ctx, svc.ID); err != nil || len(updated) != 1 || updated[0].ID != domains[0].ID {
		t.Fatalf("rechecking must not change bindings: %v, %v", updated, err)
	}
	request("POST", path, `{"host":"https://invalid.test/path","skip_dns_check":true}`, 400)
	request("POST", path, `{"host":"proxied.example.test","skip_dns_check":true}`, 201)
}

func TestDomainBindingAcceptsAnyClusterOrSwarmNodePublicIP(t *testing.T) {
	s, st, _, managerID, token := setupNodeVisibilityServer(t, true)
	ctx := t.Context()

	const (
		managerIP      = "3.106.114.51"
		peerClusterIP  = "13.239.97.149"
		swarmWorkerIP  = "54.252.88.10"
		unrelatedIP    = "198.51.100.77"
	)

	if err := st.UpdateNodeHeartbeat(ctx, managerID, "online", "", "v1", store.NodeSystemInfo{PublicIP: managerIP}, true); err != nil {
		t.Fatal(err)
	}
	// Register a second cluster node with its own public IP.
	peer := &store.Node{
		Name:            "worker-2",
		Mode:            "remote",
		HostIP:          peerClusterIP,
		Status:          "online",
		DockerAvailable: true,
		SystemInfo:      store.NodeSystemInfo{PublicIP: peerClusterIP},
	}
	if err := st.CreateNode(ctx, peer); err != nil {
		t.Fatal(err)
	}
	// Also cache a Swarm member node carrying another public IP.
	s.cacheSwarmClusterInfo(managerID, &docker.SwarmClusterInfo{
		LocalNodeState:   "active",
		ControlAvailable: true,
		NodeID:           "mgr-1",
		NodesCount:       2,
		SwarmNodes: []docker.SwarmNodeInfo{
			{ID: "mgr-1", Hostname: "mgr-1", Role: "manager", State: "ready", Addr: "172.31.1.10", IsSelf: true},
			{ID: "wrk-3", Hostname: "wrk-3", Role: "worker", State: "ready", Addr: swarmWorkerIP},
		},
	})

	project := &store.Project{Name: "ClusterDNS", Slug: "cluster-dns"}
	env, err := st.CreateProject(ctx, project)
	if err != nil {
		t.Fatal(err)
	}
	svc := &store.Service{ProjectID: project.ID, EnvironmentID: env.ID, NodeID: managerID, Name: "web", Image: "nginx"}
	if err := st.CreateService(ctx, svc); err != nil {
		t.Fatal(err)
	}

	resolved := peerClusterIP
	s.lookupIP = func(_ context.Context, _, host string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr(resolved)}, nil
	}

	router := s.Router()
	doReq := func(method, path, body string, want int) []byte {
		t.Helper()
		r := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s returned %d, want %d: %s", method, path, w.Code, want, w.Body.String())
		}
		return w.Body.Bytes()
	}

	// 1. Domain pointing to another registered cluster node IP (13.239.97.149) must succeed!
	raw := doReq("POST", "/services/"+svc.ID+"/domains", `{"host":"supercoding.me","target_port":80}`, 201)
	var created store.Domain
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatal(err)
	}

	// 2. Recheck DNS pointing to peer node IP returns matched + matched_ip.
	raw = doReq("GET", "/domains/"+created.ID+"/dns", "", 200)
	var okResp struct {
		Status      string   `json:"status"`
		MatchedIP   string   `json:"matched_ip"`
		ExpectedIPs []string `json:"expected_ips"`
	}
	if err := json.Unmarshal(raw, &okResp); err != nil {
		t.Fatal(err)
	}
	if okResp.Status != "matched" || okResp.MatchedIP != peerClusterIP {
		t.Fatalf("expected matched_ip=%s, got %+v", peerClusterIP, okResp)
	}

	// 3. Domain pointing to a Swarm member worker public IP must also succeed!
	resolved = swarmWorkerIP
	doReq("GET", "/domains/"+created.ID+"/dns", "", 200)

	// 4. Domain pointing to an unrelated external IP fails with 422 and lists all cluster IPs.
	resolved = unrelatedIP
	raw = doReq("GET", "/domains/"+created.ID+"/dns", "", 422)
	var failResp struct {
		Code  string         `json:"code"`
		Check domainDNSCheck `json:"dns_check"`
	}
	if err := json.Unmarshal(raw, &failResp); err != nil {
		t.Fatal(err)
	}
	if failResp.Code != "dns_check_failed" || failResp.Check.Status != "mismatch" {
		t.Fatalf("unexpected mismatch response: %+v", failResp)
	}
	for _, wantIP := range []string{managerIP, peerClusterIP, swarmWorkerIP} {
		if !slices.Contains(failResp.Check.ExpectedIPs, wantIP) {
			t.Fatalf("expected %s in expected_ips=%v", wantIP, failResp.Check.ExpectedIPs)
		}
	}
}

func TestResolveClusterEdgeUpstreamsPrefersPrivateThenPublic(t *testing.T) {
	node := &store.Node{
		ID:     "mgr-1",
		HostIP: "3.106.114.51",
		SystemInfo: store.NodeSystemInfo{
			PrivateIP: "172.31.10.5",
			PublicIP:  "3.106.114.51",
		},
	}
	sw := &docker.SwarmClusterInfo{
		NodeID:               "sw-mgr-1",
		AdvertiseAddr:        "172.31.10.5:2377",
		PrivateAdvertiseAddr: "172.31.10.5:2377",
		PublicAdvertiseAddr:  "3.106.114.51:2377",
		SwarmNodes: []docker.SwarmNodeInfo{
			{ID: "sw-mgr-1", IsSelf: true, Addr: "172.31.10.5"},
			{ID: "sw-wrk-2", IsSelf: false, Addr: "172.31.20.9"},
		},
	}
	got := resolveClusterEdgeUpstreams(node, sw)
	if len(got) != 2 || got[0] != "172.31.10.5" || got[1] != "3.106.114.51" {
		t.Fatalf("expected [172.31.10.5 3.106.114.51], got %v", got)
	}
}
