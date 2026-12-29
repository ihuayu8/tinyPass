package auth

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/tinypass/tinypass/internal/crypto"
	"github.com/tinypass/tinypass/internal/store"
)

const CookieName = "tinypass_session"

type contextKey string

const userContextKey contextKey = "tinypass_user"

// Claims holds JWT session payload.
type Claims struct {
	UserID     string `json:"uid"`
	Email      string `json:"email"`
	Name       string `json:"name"`
	GlobalRole string `json:"role"`
	jwt.RegisteredClaims
}

// Service manages JWT sessions, API tokens, and RBAC permission checks.
type Service struct {
	store     *store.Store
	jwtSecret []byte
}

func NewService(st *store.Store, secret string) *Service {
	return &Service{
		store:     st,
		jwtSecret: []byte(secret),
	}
}

// IssueSession creates a signed JWT valid for 7 days and sets an HttpOnly cookie.
func (a *Service) IssueSession(w http.ResponseWriter, u *store.User, secure bool) (string, error) {
	now := time.Now()
	exp := now.Add(7 * 24 * time.Hour)
	claims := Claims{
		UserID:     u.ID,
		Email:      u.Email,
		Name:       u.Name,
		GlobalRole: u.GlobalRole,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   u.ID,
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(exp),
			Issuer:    "tinypass",
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := token.SignedString(a.jwtSecret)
	if err != nil {
		return "", err
	}
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    signed,
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
		Expires:  exp,
		MaxAge:   int(7 * 24 * time.Hour / time.Second),
	})
	return signed, nil
}

// ClearSession removes the session cookie.
func (a *Service) ClearSession(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
}

// AuthenticateRequest resolves the user from Cookie JWT, Authorization Bearer JWT/API token, or ?token= (for SSE/WS).
func (a *Service) AuthenticateRequest(r *http.Request) (*store.User, error) {
	var raw string
	if c, err := r.Cookie(CookieName); err == nil && c.Value != "" {
		raw = c.Value
	}
	if raw == "" {
		authz := strings.TrimSpace(r.Header.Get("Authorization"))
		if strings.HasPrefix(strings.ToLower(authz), "bearer ") {
			raw = strings.TrimSpace(authz[7:])
		}
	}
	if raw == "" {
		raw = strings.TrimSpace(r.URL.Query().Get("token"))
	}
	if raw == "" {
		return nil, errors.New("missing authentication credentials")
	}

	// API token path (prefixed with tp_)
	if strings.HasPrefix(raw, "tp_") {
		tok, u, err := a.store.LookupAPIToken(r.Context(), crypto.HashToken(raw))
		if err != nil {
			return nil, errors.New("invalid api token")
		}
		if u.Disabled {
			return nil, errors.New("account disabled")
		}
		if tok.ExpiresAt > 0 && time.Now().Unix() > tok.ExpiresAt {
			return nil, errors.New("api token expired")
		}
		return u, nil
	}

	// JWT path
	var claims Claims
	parsed, err := jwt.ParseWithClaims(raw, &claims, func(token *jwt.Token) (any, error) {
		if _, ok := token.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, errors.New("unexpected signing method")
		}
		return a.jwtSecret, nil
	})
	if err != nil || !parsed.Valid {
		return nil, errors.New("invalid session token")
	}
	u, err := a.store.GetUserByID(r.Context(), claims.UserID)
	if err != nil {
		return nil, errors.New("user not found")
	}
	if u.Disabled {
		return nil, errors.New("account disabled")
	}
	return u, nil
}

// Middleware enforces authentication on protected routes.
func (a *Service) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, err := a.AuthenticateRequest(r)
		if err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
			return
		}
		ctx := context.WithValue(r.Context(), userContextKey, u)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// UserFromContext extracts the authenticated user from request context.
func UserFromContext(ctx context.Context) *store.User {
	u, _ := ctx.Value(userContextKey).(*store.User)
	return u
}

func IsAdmin(u *store.User) bool {
	return u != nil && (u.GlobalRole == "owner" || u.GlobalRole == "admin")
}

func IsOwner(u *store.User) bool {
	return u != nil && u.GlobalRole == "owner"
}

// CanReadProject verifies whether u can read resources in projectID.
func (a *Service) CanReadProject(ctx context.Context, u *store.User, projectID string) bool {
	if IsAdmin(u) {
		return true
	}
	role, err := a.store.GetUserProjectRole(ctx, projectID, u.ID)
	return err == nil && (role == "developer" || role == "viewer")
}

// CanWriteProject verifies whether u can mutate or deploy resources in projectID.
func (a *Service) CanWriteProject(ctx context.Context, u *store.User, projectID string) bool {
	if IsAdmin(u) {
		return true
	}
	role, err := a.store.GetUserProjectRole(ctx, projectID, u.ID)
	return err == nil && role == "developer"
}
