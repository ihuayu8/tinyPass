package docker

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"testing"
)

func TestDiagnosticTCP(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	got := dialDiagnosticTCP(t.Context(), address)
	_ = listener.Close()
	if got.Status != "ok" {
		t.Fatalf("live listener: %+v", got)
	}
	if got := dialDiagnosticTCP(t.Context(), address); got.Status != "refused" {
		t.Fatalf("closed listener: %+v", got)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got := dialDiagnosticTCP(ctx, address); got.Status != "cancelled" {
		t.Fatalf("cancelled: %+v", got)
	}
	for _, target := range []DiagnosticTarget{
		{Kind: "gossip", IP: "10.0.0.1", Port: 9999},
		{Kind: "manager", IP: "127.0.0.1", Port: 2377},
		{Kind: "manager", IP: "169.254.169.254", Port: 2377},
		{Kind: "public", IP: "10.0.0.1", Port: 3065},
		{Kind: "public", IP: "localhost", Port: 3065},
		{Kind: "published", IP: "::", Port: 3065},
		{Kind: "published", IP: "10.0.0.1", Port: 65536},
	} {
		if got := CheckTCP(t.Context(), target); got.Status != "invalid" {
			t.Errorf("accepted unexpected target %+v: %+v", target, got)
		}
	}
}

func TestNetworkDiagnosticsUsesLiveEndpoint(t *testing.T) {
	c := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/"+apiVersion+"/services/tp-demo" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		fmt.Fprint(w, `{"Spec":{"EndpointSpec":{"Ports":[{"PublishedPort":1000}]}},"Endpoint":{"Ports":[{"PublishedPort":3065,"TargetPort":80,"Protocol":"tcp","PublishMode":"host"}]}}`)
	})
	result, err := c.NetworkDiagnostics(t.Context(), DiagnosticRequest{ServiceName: "tp-demo"})
	if err != nil || len(result.Ports) != 1 || result.Ports[0].PublishedPort != 3065 || result.Ports[0].TargetPort != 80 || result.Ports[0].PublishMode != "host" {
		t.Fatalf("live ports %+v %v", result, err)
	}
	if _, err := c.NetworkDiagnostics(t.Context(), DiagnosticRequest{Targets: make([]DiagnosticTarget, 65)}); err == nil {
		t.Error("oversized batch accepted")
	}
	prev := detectRunningInContainer
	detectRunningInContainer = func() bool { return false }
	defer func() { detectRunningInContainer = prev }()
	result, err = c.NetworkDiagnostics(t.Context(), DiagnosticRequest{Targets: []DiagnosticTarget{
		{Kind: "task", IP: "10.0.0.4", Network: "overlay", Port: 3065},
		{Kind: "gossip", IP: "::1", Port: 7946},
	}})
	if err != nil || len(result.Results) != 2 || result.Results[0].Status != "no_network" || result.Results[1].Status != "invalid" {
		t.Fatalf("expected ordered skipped checks, got %+v %v", result, err)
	}
}
