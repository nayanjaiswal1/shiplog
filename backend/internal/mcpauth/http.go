package mcpauth

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/nayanjaiswal1/kit/auth"
	"github.com/nayanjaiswal1/kit/httputil"
	"github.com/nayanjaiswal1/shiplog/backend/internal/users"
)

// maxFormBody bounds token, revocation and registration requests.
const maxFormBody = 16 << 10

func writeSpec(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeOAuthError(w http.ResponseWriter, status int, code, desc string) {
	writeSpec(w, status, Error{code, desc})
}

// metadataURL is the RFC 9728 document for the /mcp resource.
func (s *Service) metadataURL() string { return s.issuer + "/.well-known/oauth-protected-resource/mcp" }

// Routes mounts the public OAuth endpoints (no session, no CSRF): metadata,
// registration, token and revocation.
func (s *Service) Routes(r chi.Router) {
	r.Get("/.well-known/oauth-authorization-server", s.handleServerMetadata)
	// The path-suffixed form is canonical for a resource at /mcp; the bare
	// form serves clients that probe the origin.
	r.Get("/.well-known/oauth-protected-resource", s.handleResourceMetadata)
	r.Get("/.well-known/oauth-protected-resource/mcp", s.handleResourceMetadata)
	r.Post("/oauth/register", s.handleRegister)
	r.Post("/oauth/token", s.handleToken)
	r.Post("/oauth/revoke", s.handleRevoke)
}

func (s *Service) handleServerMetadata(w http.ResponseWriter, _ *http.Request) {
	writeSpec(w, http.StatusOK, map[string]any{
		"issuer":                                         s.issuer,
		"authorization_endpoint":                         s.issuer + "/oauth/authorize",
		"token_endpoint":                                 s.issuer + "/oauth/token",
		"registration_endpoint":                          s.issuer + "/oauth/register",
		"revocation_endpoint":                            s.issuer + "/oauth/revoke",
		"response_types_supported":                       []string{"code"},
		"grant_types_supported":                          []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":               []string{"S256"},
		"token_endpoint_auth_methods_supported":          []string{"none"},
		"revocation_endpoint_auth_methods_supported":     []string{"none"},
		"authorization_response_iss_parameter_supported": true,
	})
}

func (s *Service) handleResourceMetadata(w http.ResponseWriter, _ *http.Request) {
	writeSpec(w, http.StatusOK, map[string]any{
		"resource":                 s.resource,
		"resource_name":            "shiplog",
		"authorization_servers":    []string{s.issuer},
		"bearer_methods_supported": []string{"header"},
	})
}

func (s *Service) handleRegister(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ClientName   string   `json:"client_name"`
		RedirectURIs []string `json:"redirect_uris"`
		GrantTypes   []string `json:"grant_types"`
		Response     []string `json:"response_types"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxFormBody)).Decode(&req); err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_client_metadata", "The body must be a JSON client metadata document.")
		return
	}
	for _, g := range req.GrantTypes {
		if g != "authorization_code" && g != "refresh_token" {
			writeOAuthError(w, http.StatusBadRequest, "invalid_client_metadata", "Only authorization_code and refresh_token grants are supported.")
			return
		}
	}
	for _, rt := range req.Response {
		if rt != "code" {
			writeOAuthError(w, http.StatusBadRequest, "invalid_client_metadata", "Only the code response type is supported.")
			return
		}
	}
	c, err := s.Register(r.Context(), req.ClientName, req.RedirectURIs)
	switch {
	case errors.Is(err, errInvalidRedirect):
		writeOAuthError(w, http.StatusBadRequest, "invalid_redirect_uri",
			"Give 1-10 redirect_uris, each an https URL or an http URL on localhost, without a fragment.")
	case errors.Is(err, errTooManyClients):
		w.Header().Set("Retry-After", "3600")
		writeOAuthError(w, http.StatusTooManyRequests, "temporarily_unavailable", "Too many registrations; try again later.")
	case err != nil:
		slog.ErrorContext(r.Context(), "mcpauth: register", "error", err)
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "Registration failed.")
	default:
		// Public clients only: the server picks "none" whatever was asked (RFC 7591 §3.2.1).
		writeSpec(w, http.StatusCreated, map[string]any{
			"client_id": c.ID, "client_name": c.Name, "redirect_uris": c.RedirectURIs, "client_id_issued_at": c.IssuedAt,
			"token_endpoint_auth_method": "none",
			"grant_types":                []string{"authorization_code", "refresh_token"},
			"response_types":             []string{"code"},
		})
	}
}

func (s *Service) handleToken(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBody)
	if err := r.ParseForm(); err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "The body must be form-encoded.")
		return
	}
	f := r.PostForm
	var (
		t   Tokens
		err error
	)
	switch f.Get("grant_type") {
	case "authorization_code":
		t, err = s.ExchangeCode(r.Context(), f.Get("code"), f.Get("client_id"), f.Get("redirect_uri"), f.Get("code_verifier"), f.Get("resource"))
	case "refresh_token":
		t, err = s.Refresh(r.Context(), f.Get("refresh_token"), f.Get("client_id"), f.Get("resource"))
	default:
		writeOAuthError(w, http.StatusBadRequest, "unsupported_grant_type", "Use authorization_code or refresh_token.")
		return
	}
	var oe *Error
	switch {
	case errors.As(err, &oe):
		writeSpec(w, http.StatusBadRequest, oe)
	case err != nil:
		slog.ErrorContext(r.Context(), "mcpauth: token", "error", err)
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "Token request failed.")
	default:
		writeSpec(w, http.StatusOK, t)
	}
}

func (s *Service) handleRevoke(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBody)
	if err := r.ParseForm(); err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "The body must be form-encoded.")
		return
	}
	if err := s.Revoke(r.Context(), r.PostForm.Get("token"), r.PostForm.Get("client_id")); err != nil {
		slog.ErrorContext(r.Context(), "mcpauth: revoke", "error", err)
		writeOAuthError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "Revocation failed; retry.")
		return
	}
	w.WriteHeader(http.StatusOK)
}

// Challenge wraps the MCP handler so every 401 points clients at the
// protected resource metadata (RFC 9728 §5.1), which starts the OAuth flow.
func (s *Service) Challenge(next http.Handler) http.Handler {
	value := `Bearer resource_metadata="` + s.metadataURL() + `"`
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(challengeWriter{w, value}, r)
	})
}

// ponytail: rewrites kit mcp.Server's realm-only challenge; a ResourceMetadata
// field on mcp.Server would remove this wrapper.
type challengeWriter struct {
	http.ResponseWriter
	value string
}

func (c challengeWriter) WriteHeader(status int) {
	if status == http.StatusUnauthorized {
		c.Header().Set("WWW-Authenticate", c.value)
	}
	c.ResponseWriter.WriteHeader(status)
}

// Signed-in API (session + CSRF) behind the consent screen and settings.

// UserRoutes mounts the consent and connected-app endpoints.
func (s *Service) UserRoutes(r chi.Router) {
	r.Get("/authorize", s.handleDetails)
	r.Post("/authorize", s.handleApprove)
	r.Get("/grants", s.handleListGrants)
	r.Delete("/grants/{id}", func(w http.ResponseWriter, r *http.Request) {
		userID, _ := auth.UserID(r.Context())
		id := chi.URLParam(r, "id")
		if !users.ValidUUID(id) {
			httputil.WriteError(w, http.StatusNotFound, "Connected app not found.")
			return
		}
		ok, err := s.DeleteGrant(r.Context(), userID, id)
		if err != nil {
			slog.ErrorContext(r.Context(), "mcpauth: delete grant", "error", err)
			httputil.WriteError(w, http.StatusInternalServerError, "Could not disconnect the app.")
			return
		}
		if !ok {
			httputil.WriteError(w, http.StatusNotFound, "Connected app not found.")
			return
		}
		httputil.WriteJSON(w, http.StatusOK, map[string]bool{"revoked": true})
	})
}

func authRequestFromQuery(r *http.Request) AuthRequest {
	q := r.URL.Query()
	return AuthRequest{
		ClientID: q.Get("client_id"), RedirectURI: q.Get("redirect_uri"), ResponseType: q.Get("response_type"),
		CodeChallenge: q.Get("code_challenge"), CodeChallengeMethod: q.Get("code_challenge_method"),
		State: q.Get("state"), Resource: q.Get("resource"),
	}
}

// handleDetails backs the consent screen. A request the client got wrong
// goes back to it as {redirect_url}; one that cannot be trusted is a 400.
func (s *Service) handleDetails(w http.ResponseWriter, r *http.Request) {
	req := authRequestFromQuery(r)
	c, err := s.Check(r.Context(), req)
	var oe *Error
	switch {
	case errors.Is(err, ErrUnknownClient):
		httputil.WriteError(w, http.StatusBadRequest, "This connection link is not valid. Start connecting again from your AI app.")
	case errors.As(err, &oe):
		httputil.WriteJSON(w, http.StatusOK, map[string]string{"redirect_url": s.ErrorRedirect(req, oe)})
	case err != nil:
		slog.ErrorContext(r.Context(), "mcpauth: authorize details", "error", err)
		httputil.WriteError(w, http.StatusInternalServerError, "Could not load the connection request.")
	default:
		httputil.WriteJSON(w, http.StatusOK, map[string]string{
			"client_name":   c.Name,
			"redirect_host": redirectHost(req.RedirectURI),
			"deny_url":      s.ErrorRedirect(req, &Error{"access_denied", "The user declined access."}),
		})
	}
}

func (s *Service) handleApprove(w http.ResponseWriter, r *http.Request) {
	userID, _ := auth.UserID(r.Context())
	var req struct {
		AuthRequest
		WorkspaceID string `json:"workspace_id"`
	}
	if !httputil.DecodeJSON(w, r, &req) {
		return
	}
	if !users.ValidUUID(req.WorkspaceID) {
		httputil.WriteFieldErrors(w, http.StatusUnprocessableEntity, map[string]string{"workspace_id": "Choose a workspace."})
		return
	}
	redirect, err := s.Approve(r.Context(), userID, req.WorkspaceID, req.AuthRequest)
	var oe *Error
	switch {
	case errors.Is(err, ErrUnknownClient), errors.As(err, &oe):
		httputil.WriteError(w, http.StatusBadRequest, "This connection request is not valid. Start connecting again from your AI app.")
	case errors.Is(err, ErrNotMember):
		httputil.WriteError(w, http.StatusForbidden, "You are not a member of that workspace.")
	case errors.Is(err, ErrTooManyGrants):
		httputil.WriteError(w, http.StatusConflict, "You have the maximum number of connected apps. Disconnect one in Settings first.")
	case err != nil:
		slog.ErrorContext(r.Context(), "mcpauth: approve", "error", err)
		httputil.WriteError(w, http.StatusInternalServerError, "Could not connect the app.")
	default:
		httputil.WriteJSON(w, http.StatusOK, map[string]string{"redirect_url": redirect})
	}
}

func (s *Service) handleListGrants(w http.ResponseWriter, r *http.Request) {
	userID, _ := auth.UserID(r.Context())
	grants, err := s.Grants(r.Context(), userID)
	if err != nil {
		slog.ErrorContext(r.Context(), "mcpauth: list grants", "error", err)
		httputil.WriteError(w, http.StatusInternalServerError, "Could not load connected apps.")
		return
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]any{"items": grants})
}
