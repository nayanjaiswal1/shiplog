package users

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/nayanjaiswal1/kit/auth"
	"github.com/nayanjaiswal1/kit/httputil"
)

var uuidRE = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// ValidUUID reports whether s is a canonical UUID.
func ValidUUID(s string) bool { return uuidRE.MatchString(s) }

// HandleMe returns the signed-in user.
func (s *Service) HandleMe(w http.ResponseWriter, r *http.Request) {
	id, _ := auth.UserID(r.Context())
	u, err := s.Get(r.Context(), id)
	if errors.Is(err, ErrNotFound) {
		httputil.WriteError(w, http.StatusUnauthorized, "Authentication required.")
		return
	}
	if err != nil {
		slog.Error("users: me", "error", err)
		httputil.WriteError(w, http.StatusInternalServerError, "Could not load your account.")
		return
	}
	httputil.WriteJSON(w, http.StatusOK, u)
}

// HandleDevLogin signs in as the identity of the local `gh` CLI. The route is
// mounted only when config.DevLoginEnabled (no OAuth, SHIPLOG_DEV=1, loopback
// listener); this handler also refuses any non-loopback peer.
func (s *Service) HandleDevLogin(sessions *auth.Sessions) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
			httputil.WriteError(w, http.StatusForbidden, "Dev login is only available from this machine.")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, "gh", "auth", "token").Output()
		token := strings.TrimSpace(string(out))
		if err != nil || token == "" {
			httputil.WriteError(w, http.StatusServiceUnavailable, "No GitHub CLI login found. Run `gh auth login` and try again.")
			return
		}
		userID, err := s.UpsertFromToken(r.Context(), token)
		if err != nil {
			slog.Error("users: dev login", "error", err)
			httputil.WriteError(w, http.StatusBadGateway, "GitHub rejected the gh token. Run `gh auth refresh` and try again.")
			return
		}
		if err := sessions.Start(r.Context(), w, userID); err != nil {
			slog.Error("users: dev login session", "error", err)
			httputil.WriteError(w, http.StatusInternalServerError, "Sign-in failed.")
			return
		}
		httputil.WriteJSON(w, http.StatusOK, map[string]bool{"signed_in": true})
	}
}

// HandleMethods tells the login page which sign-in methods are on.
func HandleMethods(github, dev bool) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		httputil.WriteJSON(w, http.StatusOK, map[string]bool{"github": github, "dev": dev})
	}
}

// WorkspaceOf returns the caller's active workspace id from a request context.
type WorkspaceOf func(context.Context) string

// HandleListMCPTokens lists the caller's MCP tokens for the active workspace.
func (s *Service) HandleListMCPTokens(workspace WorkspaceOf) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, _ := auth.UserID(r.Context())
		tokens, err := s.ListMCPTokens(r.Context(), id, workspace(r.Context()))
		if err != nil {
			slog.Error("users: list mcp tokens", "error", err)
			httputil.WriteError(w, http.StatusInternalServerError, "Could not load tokens.")
			return
		}
		httputil.WriteJSON(w, http.StatusOK, map[string]any{"items": tokens})
	}
}

// HandleCreateMCPToken mints a token for the active workspace and returns its
// raw value once.
func (s *Service) HandleCreateMCPToken(workspace WorkspaceOf) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { s.createMCPToken(w, r, workspace(r.Context())) }
}

func (s *Service) createMCPToken(w http.ResponseWriter, r *http.Request, workspaceID string) {
	id, _ := auth.UserID(r.Context())
	var req struct {
		Name string `json:"name"`
	}
	if !httputil.DecodeJSON(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > 60 {
		httputil.WriteFieldErrors(w, http.StatusUnprocessableEntity, map[string]string{"name": "Name is required (max 60 characters)."})
		return
	}
	raw, t, err := s.CreateMCPToken(r.Context(), id, workspaceID, req.Name)
	if errors.Is(err, ErrTooManyTokens) {
		httputil.WriteError(w, http.StatusConflict, "You have the maximum number of tokens. Revoke one first.")
		return
	}
	if err != nil {
		slog.Error("users: create mcp token", "error", err)
		httputil.WriteError(w, http.StatusInternalServerError, "Could not create the token.")
		return
	}
	httputil.WriteJSON(w, http.StatusCreated, map[string]any{"token": raw, "item": t})
}

// HandleRevokeMCPToken revokes one token.
func (s *Service) HandleRevokeMCPToken(w http.ResponseWriter, r *http.Request) {
	userID, _ := auth.UserID(r.Context())
	tokenID := chi.URLParam(r, "id")
	if !ValidUUID(tokenID) {
		httputil.WriteError(w, http.StatusNotFound, "Token not found.")
		return
	}
	ok, err := s.RevokeMCPToken(r.Context(), userID, tokenID)
	if err != nil {
		slog.Error("users: revoke mcp token", "error", err)
		httputil.WriteError(w, http.StatusInternalServerError, "Could not revoke the token.")
		return
	}
	if !ok {
		httputil.WriteError(w, http.StatusNotFound, "Token not found.")
		return
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]bool{"revoked": true})
}
