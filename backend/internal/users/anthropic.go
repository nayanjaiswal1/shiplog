package users

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
	"github.com/jackc/pgx/v5"

	"github.com/nayanjaiswal1/shiplog/backend/pkg/auth"
	"github.com/nayanjaiswal1/shiplog/backend/pkg/httputil"
)

// ErrNoAnthropicKey means the user has not saved an Anthropic API key.
var ErrNoAnthropicKey = errors.New("users: no anthropic api key")

// AnthropicKey decrypts the user's Anthropic API key. AI testing bills it, so
// each user pays for their own runs.
func (s *Service) AnthropicKey(ctx context.Context, id string) (string, error) {
	var sealed []byte
	err := s.pool.QueryRow(ctx, `SELECT anthropic_key_enc FROM users WHERE id = $1`, id).Scan(&sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("users: load anthropic key: %w", err)
	}
	if sealed == nil {
		return "", ErrNoAnthropicKey
	}
	plain, err := s.vault.Decrypt(sealed)
	if err != nil {
		return "", fmt.Errorf("users: decrypt anthropic key: %w", err)
	}
	return string(plain), nil
}

func (s *Service) setAnthropicKey(ctx context.Context, id string, key []byte) error {
	var sealed []byte
	if key != nil {
		var err error
		if sealed, err = s.vault.Encrypt(key); err != nil {
			return fmt.Errorf("users: encrypt anthropic key: %w", err)
		}
	}
	if _, err := s.pool.Exec(ctx, `UPDATE users SET anthropic_key_enc = $2, updated_at = now() WHERE id = $1`, id, sealed); err != nil {
		return fmt.Errorf("users: save anthropic key: %w", err)
	}
	return nil
}

// keyHint shows enough of a key to recognise it: its prefix and last 4 characters.
func keyHint(key string) string {
	if len(key) < 12 {
		return "saved"
	}
	return key[:7] + "…" + key[len(key)-4:]
}

// HandleGetAnthropicKey reports whether a key is saved, with a hint, never the key.
func (s *Service) HandleGetAnthropicKey(w http.ResponseWriter, r *http.Request) {
	id, _ := auth.UserID(r.Context())
	key, err := s.AnthropicKey(r.Context(), id)
	switch {
	case errors.Is(err, ErrNoAnthropicKey):
		httputil.WriteJSON(w, http.StatusOK, map[string]any{"configured": false, "hint": ""})
	case err != nil:
		slog.Error("users: get anthropic key", "error", err)
		httputil.WriteError(w, http.StatusInternalServerError, "Could not load your settings.")
	default:
		httputil.WriteJSON(w, http.StatusOK, map[string]any{"configured": true, "hint": keyHint(key)})
	}
}

// HandleSetAnthropicKey checks the key with Anthropic (listing models costs
// nothing), then saves it encrypted.
func (s *Service) HandleSetAnthropicKey(w http.ResponseWriter, r *http.Request) {
	id, _ := auth.UserID(r.Context())
	var req struct {
		APIKey string `json:"api_key"`
	}
	if !httputil.DecodeJSON(w, r, &req) {
		return
	}
	key := strings.TrimSpace(req.APIKey)
	if !strings.HasPrefix(key, "sk-ant-") || len(key) > 300 {
		httputil.WriteFieldErrors(w, http.StatusUnprocessableEntity, map[string]string{"api_key": "Paste an Anthropic API key; it starts with sk-ant-."})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	client := anthropic.NewClient(option.WithAPIKey(key), option.WithMaxRetries(1))
	if _, err := client.Models.List(ctx, anthropic.ModelListParams{Limit: anthropic.Int(1)}); err != nil {
		var apiErr *anthropic.Error
		if errors.As(err, &apiErr) && (apiErr.StatusCode == http.StatusUnauthorized || apiErr.StatusCode == http.StatusForbidden) {
			httputil.WriteFieldErrors(w, http.StatusUnprocessableEntity, map[string]string{"api_key": "Anthropic rejected this key. Check it and try again."})
			return
		}
		slog.Error("users: check anthropic key", "error", err)
		httputil.WriteError(w, http.StatusBadGateway, "Could not reach Anthropic to check the key. Try again.")
		return
	}
	if err := s.setAnthropicKey(r.Context(), id, []byte(key)); err != nil {
		slog.Error("users: set anthropic key", "error", err)
		httputil.WriteError(w, http.StatusInternalServerError, "Could not save the key.")
		return
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]any{"configured": true, "hint": keyHint(key)})
}

// HandleDeleteAnthropicKey forgets the key.
func (s *Service) HandleDeleteAnthropicKey(w http.ResponseWriter, r *http.Request) {
	id, _ := auth.UserID(r.Context())
	if err := s.setAnthropicKey(r.Context(), id, nil); err != nil {
		slog.Error("users: delete anthropic key", "error", err)
		httputil.WriteError(w, http.StatusInternalServerError, "Could not remove the key.")
		return
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]any{"configured": false, "hint": ""})
}
