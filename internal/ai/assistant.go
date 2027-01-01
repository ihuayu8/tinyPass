package ai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tinypass/tinypass/internal/auth"
	"github.com/tinypass/tinypass/internal/mcp"
	"github.com/tinypass/tinypass/internal/store"
)

// Config holds persisted LLM configuration for the in-page tinyPass AI Assistant.
type Config struct {
	Provider     string `json:"provider"` // openai | deepseek | openrouter | gemini | anthropic | ollama | custom
	BaseURL      string `json:"base_url"` // e.g. https://api.openai.com/v1
	APIKey       string `json:"api_key,omitempty"`
	Model        string `json:"model"`
	SystemPrompt string `json:"system_prompt,omitempty"`
}

// PublicConfig is safe to expose to authenticated clients (never includes plaintext API key).
type PublicConfig struct {
	Provider     string `json:"provider"`
	BaseURL      string `json:"base_url"`
	APIKeySet    bool   `json:"api_key_set"`
	Configured   bool   `json:"configured"`
	Model        string `json:"model"`
	SystemPrompt string `json:"system_prompt"`
}

// ChatMessage represents a single turn in user-assistant history sent by the frontend.
type ChatMessage struct {
	Role        string               `json:"role"` // user | assistant
	Content     string               `json:"content"`
	Attachments []store.AIAttachment `json:"attachments,omitempty"`
}

// PageContext gives the AI Assistant awareness of the currently viewed page in tinyPass.
type PageContext struct {
	Path      string `json:"path,omitempty"`
	ServiceID string `json:"service_id,omitempty"`
	ProjectID string `json:"project_id,omitempty"`
	NodeID    string `json:"node_id,omitempty"`
	Lang      string `json:"lang,omitempty"` // zh | en
}

// ChatRequest is the body of POST /api/v1/ai/chat.
type ChatRequest struct {
	Messages []ChatMessage `json:"messages"`
	Context  PageContext   `json:"context"`
}

// StreamEvent is emitted as SSE JSON frames to the frontend drawer.
type StreamEvent struct {
	Type       string         `json:"type"` // delta | thinking | tool_start | tool_result | done | error
	Content    string         `json:"content,omitempty"`
	ToolID     string         `json:"tool_id,omitempty"`
	ToolName   string         `json:"tool_name,omitempty"`
	Arguments  map[string]any `json:"arguments,omitempty"`
	Result     string         `json:"result,omitempty"`
	IsError    bool           `json:"is_error,omitempty"`
	DurationMs int64          `json:"duration_ms,omitempty"`
	// Seq is a monotonically increasing per-run sequence number used for SSE reconnects.
	Seq int64 `json:"seq,omitempty"`
	// MessageID links the event to the assistant message it belongs to.
	MessageID string `json:"message_id,omitempty"`
}

// Service powers the in-page AI Assistant using the shared MCP tool registry.
type Service struct {
	store      *store.Store
	mcpEngine  *mcp.Engine
	httpClient *http.Client

	mu   sync.Mutex
	runs map[string]*activeRun // sessionID -> currently running background task
}

func NewService(st *store.Store, mcpEngine *mcp.Engine) *Service {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = (&net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 15 * time.Second,
	}).DialContext
	transport.ResponseHeaderTimeout = 5 * time.Minute
	transport.IdleConnTimeout = 60 * time.Second
	transport.ExpectContinueTimeout = 2 * time.Second

	return &Service{
		store:     st,
		mcpEngine: mcpEngine,
		httpClient: &http.Client{
			Timeout:   0, // streaming requests controlled by request context
			Transport: transport,
		},
		runs: make(map[string]*activeRun),
	}
}

func defaultBaseURL(provider string) string {
	switch strings.ToLower(provider) {
	case "deepseek":
		return "https://api.deepseek.com/v1"
	case "openrouter":
		return "https://openrouter.ai/api/v1"
	case "gemini":
		return "https://generativelanguage.googleapis.com/v1beta/openai"
	case "anthropic":
		return "https://api.anthropic.com/v1"
	case "ollama":
		return "http://localhost:11434/v1"
	default:
		return "https://api.openai.com/v1"
	}
}

func defaultModel(provider string) string {
	switch strings.ToLower(provider) {
	case "deepseek":
		return "deepseek-chat"
	case "openrouter":
		return "openai/gpt-4o-mini"
	case "gemini":
		return "gemini-2.5-flash"
	case "anthropic":
		return "claude-sonnet-4-5"
	case "ollama":
		return "qwen2.5:7b"
	default:
		return "gpt-4o-mini"
	}
}

func (s *Service) LoadConfig(ctx context.Context) Config {
	all := s.store.GetAllSettings(ctx)
	provider := strings.TrimSpace(all["ai_provider"])
	if provider == "" {
		provider = "deepseek"
	}
	baseURL := strings.TrimRight(strings.TrimSpace(all["ai_base_url"]), "/")
	if baseURL == "" {
		baseURL = defaultBaseURL(provider)
	}
	model := strings.TrimSpace(all["ai_model"])
	if model == "" {
		model = defaultModel(provider)
	}
	return Config{
		Provider:     provider,
		BaseURL:      baseURL,
		APIKey:       strings.TrimSpace(all["ai_api_key"]),
		Model:        model,
		SystemPrompt: all["ai_system_prompt"],
	}
}

func (s *Service) GetPublicConfig(ctx context.Context) PublicConfig {
	cfg := s.LoadConfig(ctx)
	configured := cfg.Model != "" && cfg.BaseURL != "" && (cfg.APIKey != "" || cfg.Provider == "ollama")
	return PublicConfig{
		Provider:     cfg.Provider,
		BaseURL:      cfg.BaseURL,
		APIKeySet:    cfg.APIKey != "",
		Configured:   configured,
		Model:        cfg.Model,
		SystemPrompt: cfg.SystemPrompt,
	}
}

func (s *Service) SaveConfig(ctx context.Context, req Config) error {
	if p := strings.TrimSpace(req.Provider); p != "" {
		if err := s.store.SetSetting(ctx, "ai_provider", p); err != nil {
			return err
		}
	}
	if u := strings.TrimRight(strings.TrimSpace(req.BaseURL), "/"); u != "" {
		if err := s.store.SetSetting(ctx, "ai_base_url", u); err != nil {
			return err
		}
	}
	if k := strings.TrimSpace(req.APIKey); k != "" {
		if err := s.store.SetSetting(ctx, "ai_api_key", k); err != nil {
			return err
		}
	}
	if m := strings.TrimSpace(req.Model); m != "" {
		if err := s.store.SetSetting(ctx, "ai_model", m); err != nil {
			return err
		}
	}
	if err := s.store.SetSetting(ctx, "ai_system_prompt", req.SystemPrompt); err != nil {
		return err
	}
	return nil
}

// TestConnection validates the LLM endpoint, credentials, and model with a minimal non-streaming probe.
func (s *Service) TestConnection(ctx context.Context, override *Config) (string, error) {
	cfg := s.LoadConfig(ctx)
	if override != nil {
		if override.Provider != "" {
			cfg.Provider = override.Provider
		}
		if override.BaseURL != "" {
			cfg.BaseURL = strings.TrimRight(strings.TrimSpace(override.BaseURL), "/")
		}
		if override.APIKey != "" {
			cfg.APIKey = strings.TrimSpace(override.APIKey)
		}
		if override.Model != "" {
			cfg.Model = strings.TrimSpace(override.Model)
		}
	}
	if cfg.BaseURL == "" || cfg.Model == "" {
		return "", errors.New("base_url and model are required")
	}
	if cfg.APIKey == "" && cfg.Provider != "ollama" {
		return "", errors.New("api_key is required")
	}

	probeCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	if strings.EqualFold(cfg.Provider, "anthropic") {
		payload := map[string]any{
			"model":      cfg.Model,
			"max_tokens": 16,
			"messages":   []map[string]any{{"role": "user", "content": "Reply with OK"}},
		}
		raw, _ := json.Marshal(payload)
		req, err := http.NewRequestWithContext(probeCtx, http.MethodPost, cfg.BaseURL+"/messages", bytes.NewReader(raw))
		if err != nil {
			return "", err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-api-key", cfg.APIKey)
		req.Header.Set("anthropic-version", "2023-06-01")
		resp, err := s.httpClient.Do(req)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if resp.StatusCode >= 400 {
			return "", fmt.Errorf("anthropic (%d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
		}
		return "Anthropic connected (" + cfg.Model + ")", nil
	}

	payload := map[string]any{
		"model":      cfg.Model,
		"max_tokens": 16,
		"messages":   []map[string]any{{"role": "user", "content": "Reply with OK"}},
	}
	raw, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(probeCtx, http.MethodPost, cfg.BaseURL+"/chat/completions", bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("upstream (%d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return fmt.Sprintf("Connected to %s (%s)", cfg.Provider, cfg.Model), nil
}

func (s *Service) buildSystemPrompt(u *store.User, cfg Config, page PageContext) string {
	langHint := "Reply concisely in Simplified Chinese (简体中文) by default unless the user writes in English."
	if page.Lang == "en" {
		langHint = "Reply concisely in English unless the user writes in another language."
	}

	var b strings.Builder
	b.WriteString("You are tinyPass AI, the built-in DevOps & Infrastructure Copilot embedded inside tinyPass (an ultra-lightweight self-hosted PaaS and Docker Swarm platform).\n")
	b.WriteString(langHint + "\n")
	b.WriteString(fmt.Sprintf("Current operator: %s (role: %s).\n", u.Name, u.GlobalRole))
	if page.Path != "" || page.ServiceID != "" || page.ProjectID != "" || page.NodeID != "" {
		b.WriteString("Current UI Page Context:\n")
		if page.Path != "" {
			b.WriteString("- Route: " + page.Path + "\n")
		}
		if page.ServiceID != "" {
			b.WriteString("- Active Service ID: " + page.ServiceID + " (when the user says 'this service' / '当前服务', inspect or diagnose this service_id directly)\n")
		}
		if page.ProjectID != "" {
			b.WriteString("- Active Project ID: " + page.ProjectID + "\n")
		}
		if page.NodeID != "" {
			b.WriteString("- Active Node/Server ID: " + page.NodeID + " (when the user says 'this node/server' / '当前节点/服务器', inspect this server/cluster directly via list_cluster_servers, list_nodes, inspect_swarm_cluster, or get_monitoring_metrics)\n")
		}
	}
	b.WriteString("\nGuidelines:\n")
	b.WriteString("- Always call the available tinyPass MCP tools to inspect real clusters, Swarm member servers, containers, projects, environments, services, ports, DNS/TLS, ConfigMaps, cron jobs, backups, logs, metrics, and alerts instead of guessing.\n")
	b.WriteString("- Cluster & Swarm topology: list_nodes includes every registered cluster together with its Swarm cluster_members (managers & workers); list_cluster_servers returns all individual physical/Swarm servers with server_id (including swarm__<clusterID>__<swarmNodeID> telemetry IDs); inspect_swarm_cluster returns live Docker Swarm details, advertise addresses, loopback warnings, and member agents.\n")
	b.WriteString("- Multi-environment & configuration safety:\n")
	b.WriteString("  * Call list_environments (or list_projects) to obtain explicit environment_id before calling deploy_template or targeting non-default environments.\n")
	b.WriteString("  * Prefer patch_service_env (set/unset) over update_service(env_vars) when modifying individual environment variables so untouched keys are never overwritten.\n")
	b.WriteString("  * Call preview_service_rollback before rollback_service to review field changes with the user.\n")
	b.WriteString("  * Use list_service_configmaps / rollout_configmap to detect and roll out ConfigMap/Secret version drift.\n")
	b.WriteString("- Troubleshooting, storage & network diagnostics:\n")
	b.WriteString("  * For platform or cluster fault patrols, start with run_health_check (also checks failed cron jobs & backups), list_service_monitoring, list_nodes, or list_live_containers.\n")
	b.WriteString("  * For cluster-wide node connectivity (TCP 2377/7946) or multi-node Swarm published port / overlay mesh issues, call diagnose_cluster_network; for cross-datacenter NAT/VXLAN issues, also inspect get_wireguard_mesh_plan, verify_wireguard_mesh, or get_swarm_switch_plan.\n")
	b.WriteString("  * For a specific service issue (unreachable, crashing, port mismatch, DNS/HTTPS error), call diagnose_service first; then drill down with get_service_logs (supports task_id and keyword filtering), get_deployment_logs, list_service_files / read_service_file, check_domain_dns, retry_domain_tls, or get_system_settings (ACME/DNS-01).\n")
	b.WriteString("  * For disk pressure, inspect list_node_docker_resources before pruning or configuring cluster auto-prune; for outdated agents, use start_agent_update and get_agent_update_status; for port conflict / unmanaged workload discovery, use scan_migrate_apps.\n")
	b.WriteString("  * Use ping_node to test real-time node Agent connectivity and latency.\n")
	b.WriteString("- Safety & explicit confirmation:\n")
	b.WriteString("  * Every mutating tool requires confirm_change=true. Summarize the exact target resource, action, and impact clearly and only pass confirm_change=true when the user has explicitly requested or confirmed the change.\n")
	b.WriteString("  * Before destructive or risky operations (draining/removing a Swarm node, deleting services/projects/environments/domains/backups, in-place database restores, pruning, or rolling back), verify backup/stateful impact and confirm with the user first.\n")
	b.WriteString("- Present structured, scannable Markdown answers (bullet points, compact tables, code blocks).\n")
	b.WriteString("- Never fabricate IDs, IPs, ports, metrics, or log lines.\n")
	if strings.TrimSpace(cfg.SystemPrompt) != "" {
		b.WriteString("\nAdditional Admin Instructions:\n" + strings.TrimSpace(cfg.SystemPrompt) + "\n")
	}
	return b.String()
}

// StreamChat runs a multi-turn streaming agentic loop with MCP tool calling.
func (s *Service) StreamChat(ctx context.Context, u *store.User, req ChatRequest, emit func(StreamEvent)) {
	cfg := s.LoadConfig(ctx)
	if cfg.BaseURL == "" || cfg.Model == "" || (cfg.APIKey == "" && cfg.Provider != "ollama") {
		emit(StreamEvent{Type: "error", Content: "AI 助手尚未配置模型与 API Key，请点击右上角设置图标完成配置。"})
		return
	}
	if len(req.Messages) == 0 {
		emit(StreamEvent{Type: "error", Content: "empty messages"})
		return
	}
	for i := range req.Messages {
		if len(req.Messages[i].Attachments) > 0 {
			clean, err := ValidateAttachments(req.Messages[i].Attachments)
			if err != nil {
				emit(StreamEvent{Type: "error", Content: err.Error()})
				return
			}
			req.Messages[i].Attachments = clean
		}
	}

	sysPrompt := s.buildSystemPrompt(u, cfg, req.Context)

	err := s.runChatLoop(ctx, u, cfg, sysPrompt, req.Messages, emit)
	if err != nil && !errors.Is(err, context.Canceled) {
		emit(StreamEvent{Type: "error", Content: err.Error()})
		return
	}
	emit(StreamEvent{Type: "done"})
}

func (s *Service) runChatLoop(ctx context.Context, u *store.User, cfg Config, sysPrompt string, history []ChatMessage, emit func(StreamEvent)) error {
	if strings.EqualFold(cfg.Provider, "anthropic") {
		return s.runAnthropicLoop(ctx, u, cfg, sysPrompt, history, emit)
	}
	return s.runOpenAILoop(ctx, u, cfg, sysPrompt, history, emit)
}

// ---- OpenAI-Compatible Streaming + Tool-Calling Loop ----

type oaiToolCall struct {
	ID       string
	Name     string
	ArgsText string
}

type upstreamHTTPError struct {
	Provider string
	Status   int
	Body     string
}

func (e *upstreamHTTPError) Error() string {
	return fmt.Sprintf("%s error (%d): %s", e.Provider, e.Status, e.Body)
}

type turnResult struct {
	Text         string
	Reasoning    string
	ToolCalls    []oaiToolCall
	FinishReason string
	Done         bool
	Emitted      bool
}

const (
	aiMaxToolRounds     = 25
	aiMaxContinuations  = 2
	aiMaxUpstreamTries  = 3
	aiContinuationPrompt = "Continue directly from where you stopped without repeating previous text."
)

func isRetryableUpstreamErr(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var httpErr *upstreamHTTPError
	if errors.As(err, &httpErr) {
		switch httpErr.Status {
		case http.StatusRequestTimeout, http.StatusTooManyRequests,
			http.StatusInternalServerError, http.StatusBadGateway,
			http.StatusServiceUnavailable, http.StatusGatewayTimeout,
			520, 522, 524:
			return true
		default:
			return false
		}
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	lower := strings.ToLower(err.Error())
	for _, needle := range []string{
		"connection reset",
		"broken pipe",
		"unexpected eof",
		"http2:",
		"goaway",
		"tls handshake timeout",
		"server closed idle connection",
		"overloaded",
		"rate_limit",
		"rate limit",
		"temporarily unavailable",
		"bad gateway",
		"gateway timeout",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return strings.HasSuffix(lower, ": eof") || lower == "eof"
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (s *Service) callToolSafe(ctx context.Context, u *store.User, name string, args map[string]any) (res any, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("tool %s panicked: %v", name, r)
		}
	}()
	return s.mcpEngine.CallTool(ctx, u, name, args)
}

func extractInlineError(raw any) string {
	switch v := raw.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(v)
	case map[string]any:
		msg, _ := v["message"].(string)
		typ, _ := v["type"].(string)
		code := ""
		if c, ok := v["code"]; ok && c != nil {
			code = fmt.Sprint(c)
		}
		parts := make([]string, 0, 3)
		if typ != "" {
			parts = append(parts, typ)
		}
		if code != "" && code != typ {
			parts = append(parts, code)
		}
		if msg != "" {
			parts = append(parts, msg)
		}
		if len(parts) > 0 {
			return strings.Join(parts, ": ")
		}
		b, _ := json.Marshal(v)
		return string(b)
	default:
		b, _ := json.Marshal(v)
		return string(b)
	}
}

func (s *Service) runOpenAILoop(
	ctx context.Context,
	u *store.User,
	cfg Config,
	sysPrompt string,
	history []ChatMessage,
	emit func(StreamEvent),
) error {
	messages := make([]map[string]any, 0, len(history)+1)
	messages = append(messages, map[string]any{"role": "system", "content": sysPrompt})
	keepImages := recentImageTurnIndexes(history, 3)
	for i, m := range history {
		if m.Role != "user" && m.Role != "assistant" {
			continue
		}
		if m.Role == "user" && len(m.Attachments) > 0 {
			messages = append(messages, map[string]any{
				"role":    "user",
				"content": buildOpenAIUserContent(m.Content, m.Attachments, keepImages[i]),
			})
			continue
		}
		messages = append(messages, map[string]any{"role": m.Role, "content": m.Content})
	}

	userTools := s.mcpEngine.ToolsForUser(u)
	tools := make([]map[string]any, 0, len(userTools))
	for _, td := range userTools {
		tools = append(tools, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        td.Name,
				"description": td.Description,
				"parameters":  td.InputSchema,
			},
		})
	}

	continuations := 0
	for round := 0; round < aiMaxToolRounds; round++ {
		res, err := s.streamOpenAITurnWithRetry(ctx, cfg, messages, tools, emit)
		if err != nil {
			if errors.Is(err, context.Canceled) || ctx.Err() != nil {
				return context.Canceled
			}
			// If a network drop happened mid-answer after partial text was streamed,
			// transparently continue from where the assistant stopped.
			if len(res.ToolCalls) == 0 && res.Text != "" && isRetryableUpstreamErr(err) && continuations < aiMaxContinuations {
				continuations++
				if sleepErr := sleepWithContext(ctx, time.Duration(continuations)*1500*time.Millisecond); sleepErr != nil {
					return context.Canceled
				}
				messages = append(messages,
					map[string]any{"role": "assistant", "content": res.Text},
					map[string]any{"role": "user", "content": aiContinuationPrompt},
				)
				round--
				continue
			}
			return err
		}
		if len(res.ToolCalls) == 0 {
			if res.FinishReason == "length" && res.Text != "" && continuations < aiMaxContinuations {
				continuations++
				messages = append(messages,
					map[string]any{"role": "assistant", "content": res.Text},
					map[string]any{"role": "user", "content": aiContinuationPrompt},
				)
				round--
				continue
			}
			return nil
		}
		continuations = 0

		// Record assistant message with tool_calls for next round
		wireCalls := make([]map[string]any, 0, len(res.ToolCalls))
		for _, tc := range res.ToolCalls {
			argsStr := tc.ArgsText
			if strings.TrimSpace(argsStr) == "" {
				argsStr = "{}"
			}
			wireCalls = append(wireCalls, map[string]any{
				"id":   tc.ID,
				"type": "function",
				"function": map[string]any{
					"name":      tc.Name,
					"arguments": argsStr,
				},
			})
		}
		asstMsg := map[string]any{"role": "assistant", "tool_calls": wireCalls}
		if res.Text != "" {
			asstMsg["content"] = res.Text
		}
		if res.Reasoning != "" {
			asstMsg["reasoning_content"] = res.Reasoning
		}
		messages = append(messages, asstMsg)

		// Execute each MCP tool call and feed results back
		for _, tc := range res.ToolCalls {
			var parsedArgs map[string]any
			var parseErr error
			if strings.TrimSpace(tc.ArgsText) != "" {
				parseErr = json.Unmarshal([]byte(tc.ArgsText), &parsedArgs)
			}
			if parsedArgs == nil {
				parsedArgs = map[string]any{}
			}
			emit(StreamEvent{
				Type:      "tool_start",
				ToolID:    tc.ID,
				ToolName:  tc.Name,
				Arguments: parsedArgs,
			})

			start := time.Now()
			var resultText string
			isErr := false
			if parseErr != nil {
				isErr = true
				resultText = fmt.Sprintf("Error: invalid tool arguments JSON (%v); retry with valid compact JSON", parseErr)
			} else {
				toolMeta := auth.AuditMetaFromContext(ctx)
				toolMeta.Source = "ai_assistant"
				toolRes, callErr := s.callToolSafe(auth.WithAuditMeta(ctx, toolMeta), u, tc.Name, parsedArgs)
				if callErr != nil {
					isErr = true
					resultText = "Error: " + callErr.Error()
				} else {
					raw, _ := json.Marshal(toolRes)
					resultText = string(raw)
					if len(resultText) > 20000 {
						resultText = resultText[:20000] + "...(truncated)"
					}
				}
			}
			dur := time.Since(start).Milliseconds()

			emit(StreamEvent{
				Type:       "tool_result",
				ToolID:     tc.ID,
				ToolName:   tc.Name,
				Result:     resultText,
				IsError:    isErr,
				DurationMs: dur,
			})

			messages = append(messages, map[string]any{
				"role":         "tool",
				"tool_call_id": tc.ID,
				"content":      resultText,
			})
		}
	}

	// Tool-call round budget reached: run one final synthesis turn without tools
	// so the assistant always finishes with a clear summary instead of cutting off.
	messages = append(messages, map[string]any{
		"role":    "user",
		"content": "Tool execution limit reached for this turn. Summarize all findings and clear next steps based on the tool outputs already collected.",
	})
	_, err := s.streamOpenAITurnWithRetry(ctx, cfg, messages, nil, emit)
	return err
}

func (s *Service) streamOpenAITurnWithRetry(
	ctx context.Context,
	cfg Config,
	messages []map[string]any,
	tools []map[string]any,
	emit func(StreamEvent),
) (turnResult, error) {
	var lastRes turnResult
	var lastErr error
	for attempt := 0; attempt < aiMaxUpstreamTries; attempt++ {
		if attempt > 0 {
			delay := time.Duration(attempt) * 1500 * time.Millisecond
			if err := sleepWithContext(ctx, delay); err != nil {
				return lastRes, context.Canceled
			}
		}
		res, err := s.streamOpenAITurn(ctx, cfg, messages, tools, emit)
		if err == nil {
			if !res.Done && !res.Emitted && len(res.ToolCalls) == 0 {
				lastRes = res
				lastErr = io.ErrUnexpectedEOF
				continue
			}
			return res, nil
		}
		lastRes = res
		lastErr = err
		if res.Emitted || len(res.ToolCalls) > 0 || !isRetryableUpstreamErr(err) {
			return res, err
		}
	}
	return lastRes, lastErr
}

func (s *Service) streamOpenAITurn(
	ctx context.Context,
	cfg Config,
	messages []map[string]any,
	tools []map[string]any,
	emit func(StreamEvent),
) (turnResult, error) {
	payload := map[string]any{
		"model":    cfg.Model,
		"messages": messages,
		"stream":   true,
	}
	if len(tools) > 0 {
		payload["tools"] = tools
		payload["tool_choice"] = "auto"
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		return turnResult{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.BaseURL+"/chat/completions", bytes.NewReader(raw))
	if err != nil {
		return turnResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	if cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		if errors.Is(err, context.Canceled) || ctx.Err() != nil {
			return turnResult{}, context.Canceled
		}
		return turnResult{}, fmt.Errorf("request LLM failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return turnResult{}, &upstreamHTTPError{
			Provider: "LLM",
			Status:   resp.StatusCode,
			Body:     strings.TrimSpace(string(errBody)),
		}
	}

	var textBuf strings.Builder
	var reasoningBuf strings.Builder
	var orderedCalls []*oaiToolCall
	tcByIdx := make(map[int]*oaiToolCall)
	tcByID := make(map[string]*oaiToolCall)
	var finishReason string
	doneSeen := false
	emitted := false

	buildResult := func() turnResult {
		calls := make([]oaiToolCall, 0, len(orderedCalls))
		for i, tc := range orderedCalls {
			if tc == nil || tc.Name == "" {
				continue
			}
			cp := *tc
			if cp.ID == "" {
				cp.ID = fmt.Sprintf("call_%d", i)
			}
			calls = append(calls, cp)
		}
		return turnResult{
			Text:         textBuf.String(),
			Reasoning:    reasoningBuf.String(),
			ToolCalls:    calls,
			FinishReason: finishReason,
			Done:         doneSeen || finishReason != "",
			Emitted:      emitted,
		}
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" {
			continue
		}
		if data == "[DONE]" {
			doneSeen = true
			break
		}

		var chunk struct {
			Error   any `json:"error"`
			Choices []struct {
				FinishReason string `json:"finish_reason"`
				Delta        struct {
					Content          string `json:"content"`
					ReasoningContent string `json:"reasoning_content"`
					Reasoning        string `json:"reasoning"`
					ToolCalls        []struct {
						Index    int    `json:"index"`
						ID       string `json:"id"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue
		}
		if chunk.Error != nil {
			if msg := extractInlineError(chunk.Error); msg != "" {
				return buildResult(), fmt.Errorf("LLM stream error: %s", msg)
			}
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		choice := chunk.Choices[0]
		if choice.FinishReason != "" {
			finishReason = choice.FinishReason
		}
		delta := choice.Delta
		reasoningChunk := delta.ReasoningContent
		if reasoningChunk == "" {
			reasoningChunk = delta.Reasoning
		}
		if reasoningChunk != "" {
			reasoningBuf.WriteString(reasoningChunk)
			emitted = true
			emit(StreamEvent{Type: "thinking", Content: reasoningChunk})
		}
		if delta.Content != "" {
			textBuf.WriteString(delta.Content)
			emitted = true
			emit(StreamEvent{Type: "delta", Content: delta.Content})
		}
		for _, tc := range delta.ToolCalls {
			var entry *oaiToolCall
			if tc.ID != "" {
				if existing, ok := tcByID[tc.ID]; ok {
					entry = existing
				} else if byIdx, ok := tcByIdx[tc.Index]; ok && byIdx.ID == "" {
					entry = byIdx
					entry.ID = tc.ID
					tcByID[tc.ID] = entry
				} else {
					entry = &oaiToolCall{ID: tc.ID}
					orderedCalls = append(orderedCalls, entry)
					tcByID[tc.ID] = entry
					tcByIdx[tc.Index] = entry
				}
			} else {
				var ok bool
				entry, ok = tcByIdx[tc.Index]
				if !ok {
					entry = &oaiToolCall{}
					orderedCalls = append(orderedCalls, entry)
					tcByIdx[tc.Index] = entry
				}
			}
			if tc.Function.Name != "" {
				entry.Name += tc.Function.Name
			}
			if tc.Function.Arguments != "" {
				entry.ArgsText += tc.Function.Arguments
			}
		}
	}
	res := buildResult()
	if err := scanner.Err(); err != nil {
		if errors.Is(err, context.Canceled) || ctx.Err() != nil {
			return res, context.Canceled
		}
		return res, fmt.Errorf("LLM stream interrupted: %w", err)
	}
	if ctx.Err() != nil {
		return res, context.Canceled
	}
	return res, nil
}

// ---- Anthropic Native Messages Streaming + Tool-Use Loop ----

func (s *Service) runAnthropicLoop(
	ctx context.Context,
	u *store.User,
	cfg Config,
	sysPrompt string,
	history []ChatMessage,
	emit func(StreamEvent),
) error {
	messages := make([]map[string]any, 0, len(history))
	keepImages := recentImageTurnIndexes(history, 3)
	for i, m := range history {
		if m.Role != "user" && m.Role != "assistant" {
			continue
		}
		if m.Role == "user" && len(m.Attachments) > 0 {
			messages = append(messages, map[string]any{
				"role":    "user",
				"content": buildAnthropicUserContent(m.Content, m.Attachments, keepImages[i]),
			})
			continue
		}
		messages = append(messages, map[string]any{"role": m.Role, "content": m.Content})
	}

	userTools := s.mcpEngine.ToolsForUser(u)
	tools := make([]map[string]any, 0, len(userTools))
	for _, td := range userTools {
		tools = append(tools, map[string]any{
			"name":         td.Name,
			"description":  td.Description,
			"input_schema": td.InputSchema,
		})
	}

	continuations := 0
	for round := 0; round < aiMaxToolRounds; round++ {
		res, err := s.streamAnthropicTurnWithRetry(ctx, cfg, sysPrompt, messages, tools, emit)
		if err != nil {
			if errors.Is(err, context.Canceled) || ctx.Err() != nil {
				return context.Canceled
			}
			if len(res.ToolCalls) == 0 && res.Text != "" && isRetryableUpstreamErr(err) && continuations < aiMaxContinuations {
				continuations++
				if sleepErr := sleepWithContext(ctx, time.Duration(continuations)*1500*time.Millisecond); sleepErr != nil {
					return context.Canceled
				}
				messages = append(messages,
					map[string]any{"role": "assistant", "content": res.Text},
					map[string]any{"role": "user", "content": aiContinuationPrompt},
				)
				round--
				continue
			}
			return err
		}
		if len(res.ToolCalls) == 0 {
			if res.FinishReason == "max_tokens" && res.Text != "" && continuations < aiMaxContinuations {
				continuations++
				messages = append(messages,
					map[string]any{"role": "assistant", "content": res.Text},
					map[string]any{"role": "user", "content": aiContinuationPrompt},
				)
				round--
				continue
			}
			return nil
		}
		continuations = 0

		assistantBlocks := make([]map[string]any, 0, len(res.ToolCalls)+1)
		if res.Text != "" {
			assistantBlocks = append(assistantBlocks, map[string]any{"type": "text", "text": res.Text})
		}
		userResultBlocks := make([]map[string]any, 0, len(res.ToolCalls))

		for _, tc := range res.ToolCalls {
			var parsedArgs map[string]any
			var parseErr error
			if strings.TrimSpace(tc.ArgsText) != "" {
				parseErr = json.Unmarshal([]byte(tc.ArgsText), &parsedArgs)
			}
			if parsedArgs == nil {
				parsedArgs = map[string]any{}
			}
			assistantBlocks = append(assistantBlocks, map[string]any{
				"type":  "tool_use",
				"id":    tc.ID,
				"name":  tc.Name,
				"input": parsedArgs,
			})

			emit(StreamEvent{
				Type:      "tool_start",
				ToolID:    tc.ID,
				ToolName:  tc.Name,
				Arguments: parsedArgs,
			})

			start := time.Now()
			var resultText string
			isErr := false
			if parseErr != nil {
				isErr = true
				resultText = fmt.Sprintf("Error: invalid tool arguments JSON (%v); retry with valid compact JSON", parseErr)
			} else {
				toolMeta := auth.AuditMetaFromContext(ctx)
				toolMeta.Source = "ai_assistant"
				toolRes, callErr := s.callToolSafe(auth.WithAuditMeta(ctx, toolMeta), u, tc.Name, parsedArgs)
				if callErr != nil {
					isErr = true
					resultText = "Error: " + callErr.Error()
				} else {
					raw, _ := json.Marshal(toolRes)
					resultText = string(raw)
					if len(resultText) > 20000 {
						resultText = resultText[:20000] + "...(truncated)"
					}
				}
			}
			dur := time.Since(start).Milliseconds()

			emit(StreamEvent{
				Type:       "tool_result",
				ToolID:     tc.ID,
				ToolName:   tc.Name,
				Result:     resultText,
				IsError:    isErr,
				DurationMs: dur,
			})

			userResultBlocks = append(userResultBlocks, map[string]any{
				"type":        "tool_result",
				"tool_use_id": tc.ID,
				"content":     resultText,
				"is_error":    isErr,
			})
		}

		messages = append(messages, map[string]any{"role": "assistant", "content": assistantBlocks})
		messages = append(messages, map[string]any{"role": "user", "content": userResultBlocks})
	}

	finalSys := sysPrompt + "\n\nNote: Tool execution limit reached for this turn. Summarize all findings and clear next steps directly without calling further tools."
	_, err := s.streamAnthropicTurnWithRetry(ctx, cfg, finalSys, messages, nil, emit)
	return err
}

func (s *Service) streamAnthropicTurnWithRetry(
	ctx context.Context,
	cfg Config,
	sysPrompt string,
	messages []map[string]any,
	tools []map[string]any,
	emit func(StreamEvent),
) (turnResult, error) {
	var lastRes turnResult
	var lastErr error
	for attempt := 0; attempt < aiMaxUpstreamTries; attempt++ {
		if attempt > 0 {
			delay := time.Duration(attempt) * 1500 * time.Millisecond
			if err := sleepWithContext(ctx, delay); err != nil {
				return lastRes, context.Canceled
			}
		}
		res, err := s.streamAnthropicTurn(ctx, cfg, sysPrompt, messages, tools, emit)
		if err == nil {
			if !res.Done && !res.Emitted && len(res.ToolCalls) == 0 {
				lastRes = res
				lastErr = io.ErrUnexpectedEOF
				continue
			}
			return res, nil
		}
		lastRes = res
		lastErr = err
		if res.Emitted || len(res.ToolCalls) > 0 || !isRetryableUpstreamErr(err) {
			return res, err
		}
	}
	return lastRes, lastErr
}

func (s *Service) streamAnthropicTurn(
	ctx context.Context,
	cfg Config,
	sysPrompt string,
	messages []map[string]any,
	tools []map[string]any,
	emit func(StreamEvent),
) (turnResult, error) {
	payload := map[string]any{
		"model":      cfg.Model,
		"max_tokens": 8192,
		"system":     sysPrompt,
		"messages":   messages,
		"stream":     true,
	}
	if len(tools) > 0 {
		payload["tools"] = tools
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return turnResult{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.BaseURL+"/messages", bytes.NewReader(raw))
	if err != nil {
		return turnResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("x-api-key", cfg.APIKey)
	req.Header.Set("anthropic-version", "2023-06-01")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		if errors.Is(err, context.Canceled) || ctx.Err() != nil {
			return turnResult{}, context.Canceled
		}
		return turnResult{}, fmt.Errorf("request Anthropic failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return turnResult{}, &upstreamHTTPError{
			Provider: "Anthropic",
			Status:   resp.StatusCode,
			Body:     strings.TrimSpace(string(errBody)),
		}
	}

	var textBuf strings.Builder
	var reasoningBuf strings.Builder
	tcByIdx := make(map[int]*oaiToolCall)
	var stopReason string
	doneSeen := false
	emitted := false

	buildResult := func() turnResult {
		var idxs []int
		for idx := range tcByIdx {
			idxs = append(idxs, idx)
		}
		sort.Ints(idxs)
		calls := make([]oaiToolCall, 0, len(idxs))
		for _, idx := range idxs {
			if tc := tcByIdx[idx]; tc != nil && tc.Name != "" {
				calls = append(calls, *tc)
			}
		}
		return turnResult{
			Text:         textBuf.String(),
			Reasoning:    reasoningBuf.String(),
			ToolCalls:    calls,
			FinishReason: stopReason,
			Done:         doneSeen || stopReason != "",
			Emitted:      emitted,
		}
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" {
			continue
		}
		var evt struct {
			Type         string `json:"type"`
			Index        int    `json:"index"`
			Error        any    `json:"error"`
			ContentBlock struct {
				Type string `json:"type"`
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"content_block"`
			Delta struct {
				Type        string `json:"type"`
				Text        string `json:"text"`
				Thinking    string `json:"thinking"`
				PartialJSON string `json:"partial_json"`
				StopReason  string `json:"stop_reason"`
			} `json:"delta"`
		}
		if err := json.Unmarshal([]byte(data), &evt); err != nil {
			continue
		}
		switch evt.Type {
		case "error":
			msg := extractInlineError(evt.Error)
			if msg == "" {
				msg = data
			}
			return buildResult(), fmt.Errorf("Anthropic stream error: %s", msg)
		case "content_block_start":
			if evt.ContentBlock.Type == "tool_use" {
				tcByIdx[evt.Index] = &oaiToolCall{
					ID:   evt.ContentBlock.ID,
					Name: evt.ContentBlock.Name,
				}
			}
		case "content_block_delta":
			switch evt.Delta.Type {
			case "text_delta":
				if evt.Delta.Text != "" {
					textBuf.WriteString(evt.Delta.Text)
					emitted = true
					emit(StreamEvent{Type: "delta", Content: evt.Delta.Text})
				}
			case "thinking_delta":
				if evt.Delta.Thinking != "" {
					reasoningBuf.WriteString(evt.Delta.Thinking)
					emitted = true
					emit(StreamEvent{Type: "thinking", Content: evt.Delta.Thinking})
				}
			case "input_json_delta":
				if tc, ok := tcByIdx[evt.Index]; ok {
					tc.ArgsText += evt.Delta.PartialJSON
				}
			}
		case "message_delta":
			if evt.Delta.StopReason != "" {
				stopReason = evt.Delta.StopReason
			}
		case "message_stop":
			doneSeen = true
		}
	}
	res := buildResult()
	if err := scanner.Err(); err != nil {
		if errors.Is(err, context.Canceled) || ctx.Err() != nil {
			return res, context.Canceled
		}
		return res, fmt.Errorf("Anthropic stream interrupted: %w", err)
	}
	if ctx.Err() != nil {
		return res, context.Canceled
	}
	return res, nil
}
