package hub

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/tinypass/tinypass/internal/crypto"
	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/store"
)

func setupTestHub(t *testing.T) (*Hub, *store.Store, string, string, *httptest.Server) {
	t.Helper()
	dir := t.TempDir()
	cipher, err := crypto.NewCipher("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}
	st, err := store.Open("", dir, cipher)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	token := "test-agent-token-123"
	node := &store.Node{
		Name:      "vps-test",
		Mode:      "remote",
		TokenHash: crypto.HashToken(token),
		Status:    "offline",
	}
	if err := st.CreateNode(context.Background(), node); err != nil {
		t.Fatalf("CreateNode: %v", err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := New(st, "local-node", nil, nil, logger)

	srv := httptest.NewServer(http.HandlerFunc(h.HandleAgentWS))
	t.Cleanup(srv.Close)
	return h, st, node.ID, token, srv
}

func dialTestAgent(t *testing.T, srv *httptest.Server, token string, extraHeaders http.Header) *websocket.Conn {
	t.Helper()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+token)
	for k, vals := range extraHeaders {
		for _, v := range vals {
			headers.Add(k, v)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: headers})
	if err != nil {
		t.Fatalf("websocket.Dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	return conn
}

func waitForOnline(t *testing.T, h *Hub, nodeID string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if h.IsNodeOnline(nodeID) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("node %s did not come online", nodeID)
}

func TestHeartbeatPublicIP(t *testing.T) {
	h, st, nodeID, _, _ := setupTestHub(t)
	ac := &agentConn{nodeID: nodeID, peerIP: "203.0.113.12"}
	heartbeat := func(hostIP, detectedIP string) *store.Node {
		t.Helper()
		raw, err := json.Marshal(HeartbeatPayload{
			HostIP: hostIP, SystemInfo: store.NodeSystemInfo{PublicIP: detectedIP},
			DockerAvailable: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		h.handleAgentMessage(ac, Envelope{Type: MsgHeartbeat, Payload: raw})
		n, err := st.GetNodeByID(t.Context(), nodeID)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if got := heartbeat("172.18.0.2", "").PublicIP(); got != ac.peerIP {
		t.Fatalf("legacy container address should fall back to peer, got %q", got)
	}
	if got := heartbeat("172.18.0.2", "203.0.113.22").PublicIP(); got != "203.0.113.22" {
		t.Fatalf("detected IP should take precedence over peer, got %q", got)
	}
	ac.peerIP = ""
	if got := heartbeat("172.18.0.2", "").PublicIP(); got != "" {
		t.Fatalf("unexpected public address %q", got)
	}
	configured := &store.Node{Name: "configured", Mode: "remote", HostIP: "203.0.113.30"}
	if err := st.CreateNode(t.Context(), configured); err != nil {
		t.Fatal(err)
	}
	ac.nodeID, nodeID = configured.ID, configured.ID
	n := heartbeat("172.18.0.2", "203.0.113.22")
	if n.HostIP != configured.HostIP || n.PublicIP() != configured.HostIP {
		t.Fatalf("configured IP overwritten by heartbeat: %+v", n)
	}
}

func TestCallAgentLegacyPreMigrationVersionFailsFast(t *testing.T) {
	h, _, nodeID, token, srv := setupTestHub(t)
	conn := dialTestAgent(t, srv, token, nil)
	waitForOnline(t, h, nodeID)

	// Simulate an older agent (d2d935c) that only sends a heartbeat without Capabilities
	// and silently ignores unknown commands.
	hbRaw, _ := json.Marshal(HeartbeatPayload{
		AgentVersion:    "0.5.0-d2d935c",
		HostIP:          "10.0.0.2",
		DockerAvailable: true,
	})
	envRaw, _ := json.Marshal(Envelope{Type: MsgHeartbeat, Payload: hbRaw})
	if err := conn.Write(context.Background(), websocket.MessageText, envRaw); err != nil {
		t.Fatalf("write heartbeat: %v", err)
	}
	// Wait briefly for the hub to ingest the heartbeat.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		h.mu.RLock()
		ac := h.agents[nodeID]
		h.mu.RUnlock()
		if ac != nil {
			ac.metaMu.RLock()
			known := ac.versionKnown
			ac.metaMu.RUnlock()
			if known {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}

	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := h.DiscoverNodeApps(ctx, nodeID)
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("expected error for pre-migration legacy agent, got nil")
	}
	if elapsed > 2*time.Second {
		t.Fatalf("expected fast failure for legacy agent, took %v", elapsed)
	}
	var unsupported *AgentUnsupportedCommandError
	if !errors.As(err, &unsupported) {
		t.Fatalf("expected AgentUnsupportedCommandError, got %T: %v", err, err)
	}
	if !unsupported.CanSelfUpdate {
		t.Fatalf("expected d2d935c agent to support remote self-update, got CanSelfUpdate=false")
	}
	if unsupported.AgentVersion != "0.5.0-d2d935c" {
		t.Fatalf("unexpected agent version: %q", unsupported.AgentVersion)
	}
}

func TestCallAgentLegacyPreSelfUpdateCannotSelfUpdate(t *testing.T) {
	h, _, nodeID, token, srv := setupTestHub(t)
	conn := dialTestAgent(t, srv, token, nil)
	waitForOnline(t, h, nodeID)

	hbRaw, _ := json.Marshal(HeartbeatPayload{
		AgentVersion:    "0.5.0-7334855",
		DockerAvailable: true,
	})
	envRaw, _ := json.Marshal(Envelope{Type: MsgHeartbeat, Payload: hbRaw})
	_ = conn.Write(context.Background(), websocket.MessageText, envRaw)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		h.mu.RLock()
		ac := h.agents[nodeID]
		h.mu.RUnlock()
		if ac != nil {
			ac.metaMu.RLock()
			known := ac.versionKnown
			ac.metaMu.RUnlock()
			if known {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}

	_, err := h.DiscoverNodeApps(context.Background(), nodeID)
	var unsupported *AgentUnsupportedCommandError
	if !errors.As(err, &unsupported) {
		t.Fatalf("expected AgentUnsupportedCommandError, got %v", err)
	}
	if unsupported.CanSelfUpdate {
		t.Fatalf("expected 7334855 agent to have CanSelfUpdate=false")
	}

	_, updErr := h.UpdateNodeAgent(context.Background(), nodeID, "huayu8/tinypass:latest")
	if !errors.As(updErr, &unsupported) {
		t.Fatalf("expected UpdateNodeAgent to fail fast with AgentUnsupportedCommandError, got %v", updErr)
	}
}

func TestCallAgentWakesUpImmediatelyOnDisconnect(t *testing.T) {
	h, _, nodeID, token, srv := setupTestHub(t)
	headers := http.Header{}
	headers.Set(HeaderAgentVersion, "0.5.0-new")
	headers.Set(HeaderAgentCapabilities, strings.Join(AgentCapabilities(), ","))
	conn := dialTestAgent(t, srv, token, headers)
	waitForOnline(t, h, nodeID)

	// Read one command from the server and immediately drop the connection without replying.
	go func() {
		_, _, err := conn.Read(context.Background())
		if err == nil {
			_ = conn.Close(websocket.StatusNormalClosure, "bye")
		}
	}()

	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_, err := h.DiscoverNodeApps(ctx, nodeID)
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("expected disconnect error, got nil")
	}
	if elapsed > 3*time.Second {
		t.Fatalf("expected callAgent to abort promptly on disconnect, took %v (err=%v)", elapsed, err)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("should not fail with context.DeadlineExceeded on disconnect: %v", err)
	}
}

func TestDiscoverNodeAppsHydratesSourceMetadataOverWS(t *testing.T) {
	h, _, nodeID, token, srv := setupTestHub(t)
	headers := http.Header{}
	headers.Set(HeaderAgentVersion, "0.5.0-new")
	headers.Set(HeaderAgentCapabilities, strings.Join(AgentCapabilities(), ","))
	conn := dialTestAgent(t, srv, token, headers)
	waitForOnline(t, h, nodeID)

	// Mock agent replies to MsgDiscoverApps with apps serialized to JSON (stripping json:"-" fields).
	go func() {
		for {
			_, data, err := conn.Read(context.Background())
			if err != nil {
				return
			}
			var env Envelope
			if err := json.Unmarshal(data, &env); err != nil {
				continue
			}
			if env.Type != MsgDiscoverApps {
				continue
			}
			apps := []docker.DiscoveredApp{
				{
					Key:  "compose:shop",
					Kind: "compose",
					Name: "shop",
					Containers: []docker.DiscoveredContainer{
						{ID: "cid-1", Name: "shop-web-1"},
						{ID: "cid-2", Name: "shop-db-1"},
					},
				},
				{
					Key:  "container:standalone123",
					Kind: "container",
					Name: "blog",
					Containers: []docker.DiscoveredContainer{
						{ID: "standalone123", Name: "blog"},
					},
				},
				{
					Key:  "swarm:swarmsvc999",
					Kind: "swarm",
					Name: "api",
				},
			}
			rawApps, _ := json.Marshal(apps)
			resRaw, _ := json.Marshal(CommandResultPayload{OK: true, Data: rawApps})
			replyRaw, _ := json.Marshal(Envelope{
				Type:      MsgCommandResult,
				RequestID: env.RequestID,
				Payload:   resRaw,
			})
			_ = conn.Write(context.Background(), websocket.MessageText, replyRaw)
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	apps, err := h.DiscoverNodeApps(ctx, nodeID)
	if err != nil {
		t.Fatalf("DiscoverNodeApps: %v", err)
	}
	if len(apps) != 3 {
		t.Fatalf("expected 3 apps, got %d", len(apps))
	}
	if apps[0].ComposeProject != "shop" || len(apps[0].ContainerIDs) != 2 {
		t.Fatalf("compose metadata not hydrated: %+v", apps[0])
	}
	if len(apps[1].ContainerIDs) != 1 || apps[1].ContainerIDs[0] != "standalone123" {
		t.Fatalf("container metadata not hydrated: %+v", apps[1])
	}
	if apps[2].SwarmServiceID != "swarmsvc999" || apps[2].SwarmName != "api" {
		t.Fatalf("swarm metadata not hydrated: %+v", apps[2])
	}
}
