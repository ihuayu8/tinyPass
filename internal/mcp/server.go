package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/tinypass/tinypass/internal/auth"
	"github.com/tinypass/tinypass/internal/store"
)

const (
	protocolVersionLatest = "2025-03-26"
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

type rpcResponse struct {
	JSONRPC string    `json:"jsonrpc"`
	ID      any       `json:"id,omitempty"`
	Result  any       `json:"result,omitempty"`
	Error   *rpcError `json:"error,omitempty"`
}

type sseSession struct {
	id      string
	userID  string
	tokenID string
	ch      chan []byte
}

// HTTPServer exposes the tinyPass MCP Engine over both Streamable HTTP (/mcp) and legacy SSE (/mcp/sse + /mcp/messages).
type HTTPServer struct {
	engine   *Engine
	mu       sync.RWMutex
	sessions map[string]*sseSession
}

func NewHTTPServer(engine *Engine) *HTTPServer {
	return &HTTPServer{
		engine:   engine,
		sessions: make(map[string]*sseSession),
	}
}

func (s *HTTPServer) IsEnabled(ctx context.Context) bool {
	return s.engine.store.GetSetting(ctx, "mcp_enabled") != "false"
}

// HandleStreamableHTTP implements MCP Streamable HTTP transport (POST / GET / DELETE /mcp).
func (s *HTTPServer) HandleStreamableHTTP(w http.ResponseWriter, r *http.Request) {
	if !s.IsEnabled(r.Context()) {
		http.Error(w, `{"error":"MCP server is disabled in tinyPass settings"}`, http.StatusForbidden)
		return
	}
	u := auth.UserFromContext(r.Context())
	if u == nil {
		http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
		return
	}

	switch r.Method {
	case http.MethodDelete:
		w.WriteHeader(http.StatusNoContent)
		return
	case http.MethodGet:
		// Open optional server-push SSE stream per MCP Streamable HTTP spec
		s.serveKeepaliveSSE(w, r)
		return
	case http.MethodPost:
		// Handle JSON-RPC single or batch payload below
	default:
		http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
		return
	}

	rawBody, err := io.ReadAll(io.LimitReader(r.Body, 4*1024*1024))
	if err != nil {
		writeRPCJSON(w, http.StatusBadRequest, rpcResponse{
			JSONRPC: "2.0",
			Error:   &rpcError{Code: -32700, Message: "failed to read request body"},
		})
		return
	}
	trimmed := strings.TrimSpace(string(rawBody))
	if trimmed == "" {
		writeRPCJSON(w, http.StatusBadRequest, rpcResponse{
			JSONRPC: "2.0",
			Error:   &rpcError{Code: -32700, Message: "empty body"},
		})
		return
	}

	// Support JSON-RPC batch arrays
	if strings.HasPrefix(trimmed, "[") {
		var batch []rpcRequest
		if err := json.Unmarshal(rawBody, &batch); err != nil {
			writeRPCJSON(w, http.StatusBadRequest, rpcResponse{
				JSONRPC: "2.0",
				Error:   &rpcError{Code: -32700, Message: "invalid JSON batch"},
			})
			return
		}
		var responses []rpcResponse
		for _, req := range batch {
			if resp, ok := s.dispatchRPC(r.Context(), u, req); ok {
				responses = append(responses, resp)
			}
		}
		if len(responses) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		writeRPCJSON(w, http.StatusOK, responses)
		return
	}

	var req rpcRequest
	if err := json.Unmarshal(rawBody, &req); err != nil {
		writeRPCJSON(w, http.StatusBadRequest, rpcResponse{
			JSONRPC: "2.0",
			Error:   &rpcError{Code: -32700, Message: "parse error: " + err.Error()},
		})
		return
	}

	if req.Method == "initialize" {
		sid := r.Header.Get("Mcp-Session-Id")
		if sid == "" {
			sid = "mcp-" + store.NewID()
		}
		w.Header().Set("Mcp-Session-Id", sid)
	}

	resp, hasResp := s.dispatchRPC(r.Context(), u, req)
	if !hasResp {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	writeRPCJSON(w, http.StatusOK, resp)
}

// HandleLegacySSE implements the legacy MCP SSE transport (GET /mcp/sse).
func (s *HTTPServer) HandleLegacySSE(w http.ResponseWriter, r *http.Request) {
	if !s.IsEnabled(r.Context()) {
		http.Error(w, `{"error":"MCP server is disabled in tinyPass settings"}`, http.StatusForbidden)
		return
	}
	u := auth.UserFromContext(r.Context())
	if u == nil {
		http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	sid := store.NewID()
	sess := &sseSession{
		id:      sid,
		userID:  u.ID,
		tokenID: auth.AuditMetaFromContext(r.Context()).TokenID,
		ch:      make(chan []byte, 32),
	}
	s.mu.Lock()
	s.sessions[sid] = sess
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.sessions, sid)
		s.mu.Unlock()
	}()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	// Point client to POST /mcp/messages?sessionId=<id> (preserving ?token= if query auth was used)
	endpoint := "/mcp/messages?sessionId=" + sid
	if tok := strings.TrimSpace(r.URL.Query().Get("token")); tok != "" {
		endpoint += "&token=" + tok
	}
	fmt.Fprintf(w, "event: endpoint\ndata: %s\n\n", endpoint)
	flusher.Flush()

	keepalive := time.NewTicker(20 * time.Second)
	defer keepalive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case payload := <-sess.ch:
			fmt.Fprintf(w, "event: message\ndata: %s\n\n", payload)
			flusher.Flush()
		case <-keepalive.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

// HandleLegacyMessages receives JSON-RPC POST requests for a legacy SSE session (POST /mcp/messages?sessionId=...).
func (s *HTTPServer) HandleLegacyMessages(w http.ResponseWriter, r *http.Request) {
	if !s.IsEnabled(r.Context()) {
		http.Error(w, `{"error":"MCP server is disabled in tinyPass settings"}`, http.StatusForbidden)
		return
	}
	u := auth.UserFromContext(r.Context())
	if u == nil {
		http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
		return
	}
	sid := strings.TrimSpace(r.URL.Query().Get("sessionId"))
	s.mu.RLock()
	sess, ok := s.sessions[sid]
	s.mu.RUnlock()
	if !ok || sess.userID != u.ID || sess.tokenID != auth.AuditMetaFromContext(r.Context()).TokenID {
		http.Error(w, `{"error":"invalid or expired MCP SSE session"}`, http.StatusNotFound)
		return
	}

	var req rpcRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 4*1024*1024)).Decode(&req); err != nil {
		http.Error(w, `{"error":"invalid json"}`, http.StatusBadRequest)
		return
	}
	resp, hasResp := s.dispatchRPC(r.Context(), u, req)
	if hasResp {
		if raw, err := json.Marshal(resp); err == nil {
			select {
			case sess.ch <- raw:
			default:
			}
		}
	}
	w.WriteHeader(http.StatusAccepted)
}

func (s *HTTPServer) serveKeepaliveSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	t := time.NewTicker(25 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-t.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

func (s *HTTPServer) dispatchRPC(ctx context.Context, u *store.User, req rpcRequest) (rpcResponse, bool) {
	// Notifications have no ID and must not receive a JSON-RPC response
	if strings.HasPrefix(req.Method, "notifications/") {
		return rpcResponse{}, false
	}

	switch req.Method {
	case "initialize":
		proto := protocolVersionLatest
		var initParams struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if len(req.Params) > 0 && json.Unmarshal(req.Params, &initParams) == nil && initParams.ProtocolVersion != "" {
			if initParams.ProtocolVersion == "2024-11-05" || initParams.ProtocolVersion == "2025-03-26" {
				proto = initParams.ProtocolVersion
			}
		}
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": proto,
				"capabilities": map[string]any{
					"tools":     map[string]any{"listChanged": false},
					"resources": map[string]any{"subscribe": false, "listChanged": false},
				},
				"serverInfo": map[string]any{
					"name":    "tinyPass",
					"version": s.engine.version,
				},
				"instructions": "tinyPass PaaS & Docker Swarm MCP Server. Use tools to inspect clusters, Swarm member servers, live containers, projects, environments, services, ConfigMaps, cron jobs, backups, container files, Docker resources, logs, and metrics; run platform health checks, bidirectional Swarm network & port diagnostics, WireGuard/Swarm-switch plans, unmanaged app scans, deep service troubleshooting, and DNS/TLS checks; and execute confirmed (confirm_change=true) deployments, promotions, rollbacks, scaling, env patches, ConfigMap rollouts, backups, cron jobs, alert rules, agent updates, or cluster recovery actions.",
			},
		}, true

	case "ping":
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}, true

	case "tools/list":
		tools := s.engine.ToolsForUser(u)
		list := make([]map[string]any, 0, len(tools))
		for _, td := range tools {
			if !scopedToolVisible(ctx, td.Name) {
				continue
			}
			schema := td.InputSchema
			list = append(list, map[string]any{
				"name":        td.Name,
				"description": td.Description,
				"inputSchema": schema,
			})
		}
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"tools": list},
		}, true

	case "tools/call":
		var params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil || params.Name == "" {
			return rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &rpcError{Code: -32602, Message: "invalid tools/call params"},
			}, true
		}
		meta := auth.AuditMetaFromContext(ctx)
		meta.Source = "mcp"
		res, err := s.engine.CallTool(auth.WithAuditMeta(ctx, meta), u, params.Name, params.Arguments)
		if err != nil {
			return rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Result: map[string]any{
					"content": []map[string]any{{"type": "text", "text": "Error: " + err.Error()}},
					"isError": true,
				},
			}, true
		}
		pretty, _ := json.MarshalIndent(res, "", "  ")
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"content": []map[string]any{{"type": "text", "text": string(pretty)}},
				"isError": false,
			},
		}, true

	case "resources/list":
		resources := s.engine.Resources()
		if p, err := auth.ParseTokenScope(auth.AuditMetaFromContext(ctx).TokenScope); err != nil || p != nil {
			resources = []ResourceDef{}
		}
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"resources": resources},
		}, true

	case "resources/read":
		var params struct {
			URI string `json:"uri"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil || params.URI == "" {
			return rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &rpcError{Code: -32602, Message: "invalid resources/read params"},
			}, true
		}
		text, err := s.engine.ReadResource(ctx, u, params.URI)
		if err != nil {
			return rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &rpcError{Code: -32002, Message: err.Error()},
			}, true
		}
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"contents": []map[string]any{
					{"uri": params.URI, "mimeType": "application/json", "text": text},
				},
			},
		}, true

	default:
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32601, Message: "method not found: " + req.Method},
		}, true
	}
}

func writeRPCJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
