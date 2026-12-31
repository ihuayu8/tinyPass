package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/tinypass/tinypass/internal/store"
)

// TokenScope uses the existing api_tokens.scope field. A legacy full token remains
// full; unknown or malformed persisted policies fail closed.
type TokenScope struct {
	ServiceID           string   `json:"service_id,omitempty"`
	ProjectID           string   `json:"project_id,omitempty"`
	EnvironmentID       string   `json:"environment_id,omitempty"`
	Permissions         []string `json:"permissions"`
	RequireConfirmation bool     `json:"require_confirmation,omitempty"`
}

func ParseTokenScope(raw string) (*TokenScope, error) {
	if raw == "" || raw == "full" {
		return nil, nil
	}
	var p TokenScope
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return nil, err
	}
	if len(p.Permissions) == 0 {
		return nil, errors.New("no token permissions")
	}
	if p.ServiceID == "" && (p.ProjectID != "" || p.EnvironmentID != "") {
		return nil, errors.New("unbound service policy")
	}
	if p.ServiceID != "" && (p.ProjectID == "" || p.EnvironmentID == "") {
		return nil, errors.New("incomplete service policy")
	}
	for _, perm := range p.Permissions {
		switch perm {
		case "inspect":
		case "deploy", "logs", "secrets", "terminal", "change", "delete":
			if p.ServiceID == "" {
				return nil, errors.New("service required for privileged permission")
			}
		default:
			return nil, errors.New("unknown permission")
		}
	}
	return &p, nil
}
func (p *TokenScope) Has(name string) bool {
	for _, v := range p.Permissions {
		if v == name {
			return true
		}
	}
	return false
}
func (p *TokenScope) Matches(sv *store.Service) bool {
	return sv != nil && (p.ServiceID == "" || (p.ServiceID == sv.ID && p.ProjectID == sv.ProjectID && p.EnvironmentID == sv.EnvironmentID))
}

// AllowTokenRequest is a fail-closed allowlist. Unknown routes (including token
// issuance, settings, configmap/secret lists, and assistant delegation) are denied.
func (a *Service) AllowTokenRequest(ctx context.Context, u *store.User, raw string, r *http.Request) bool {
	p, err := ParseTokenScope(raw)
	if err != nil {
		return false
	}
	if p == nil {
		return true
	}
	if r.URL.Path == "/mcp" || r.URL.Path == "/mcp/sse" || r.URL.Path == "/mcp/messages" {
		return true
	} // checked per RPC
	if r.Method == http.MethodGet && r.URL.Path == "/api/v1/auth/me" {
		return true
	}
	if r.Method == http.MethodGet && r.URL.Path == "/api/v1/projects" {
		return p.ServiceID == "" && p.Has("inspect")
	}
	const prefix = "/api/v1/services/"
	if !strings.HasPrefix(r.URL.Path, prefix) {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, prefix), "/")
	if len(parts) == 0 || parts[0] == "" {
		return false
	}
	sv, err := a.store.GetServiceByID(ctx, parts[0])
	if err != nil || !p.Matches(sv) || !a.CanReadProject(ctx, u, sv.ProjectID) {
		return false
	}
	rest := strings.Join(parts[1:], "/")
	var perm string
	mutating := false
	switch {
	case r.Method == http.MethodGet && (rest == "status" || rest == "tasks"):
		perm = "inspect"
	case r.Method == http.MethodGet && rest == "configuration":
		perm = "secrets"
	case r.Method == http.MethodGet && rest == "logs/stream" && r.URL.Query().Get("task_id") == "":
		perm = "logs"
	case r.Method == http.MethodGet && rest == "terminal" && r.URL.Query().Get("sub_service") == "":
		perm = "terminal"
		mutating = true
	case r.Method == http.MethodPost && rest == "deploy":
		if r.URL.Query().Get("promote_deployment_id") != "" {
			return false
		} // scoped single-service token cannot read or promote another service release
		perm = "deploy"
		mutating = true
	case r.Method == http.MethodPost && (rest == "rollback" || rest == "scale" || rest == "actions/start" || rest == "actions/stop" || rest == "actions/restart"):
		perm = "change"
		mutating = true
	case r.Method == http.MethodDelete && rest == "":
		perm = "delete"
		mutating = true
	default:
		return false
	}
	if !p.Has(perm) {
		return false
	}
	if mutating && (!a.CanWriteProject(ctx, u, sv.ProjectID) || (p.RequireConfirmation && r.Header.Get("X-TinyPass-Confirm-Change") != "true")) {
		return false
	}
	return true
}
