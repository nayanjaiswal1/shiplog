package users

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/nayanjaiswal1/shiplog/backend/pkg/auth"
	"github.com/nayanjaiswal1/shiplog/backend/pkg/mcp"
)

// MCPTokenPrefix marks shiplog MCP tokens so secret scanners can spot them.
const MCPTokenPrefix = "shp_"

// MaxMCPTokens bounds live tokens per user (the list is unpaginated).
const MaxMCPTokens = 20

// ErrTooManyTokens is returned when a user already has MaxMCPTokens.
var ErrTooManyTokens = errors.New("users: too many MCP tokens")

// MCPToken is a token's metadata; the raw value is shown once at creation.
type MCPToken struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
}

// CreateMCPToken mints a bearer token for the MCP endpoint; only its hash is kept.
func (s *Service) CreateMCPToken(ctx context.Context, userID, name string) (string, MCPToken, error) {
	rnd, err := auth.RandomHex(32)
	if err != nil {
		return "", MCPToken{}, err
	}
	raw := MCPTokenPrefix + rnd
	t := MCPToken{Name: name}
	// The count check and insert are one statement so concurrent creates
	// cannot overshoot the cap.
	err = s.pool.QueryRow(ctx,
		`INSERT INTO mcp_tokens (user_id, name, token_hash)
		 SELECT $1, $2, $3
		 WHERE (SELECT count(*) FROM mcp_tokens WHERE user_id = $1 AND revoked_at IS NULL) < $4
		 RETURNING id::text, created_at`,
		userID, name, auth.HashToken(raw), MaxMCPTokens,
	).Scan(&t.ID, &t.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", MCPToken{}, ErrTooManyTokens
	}
	if err != nil {
		return "", MCPToken{}, fmt.Errorf("users: create mcp token: %w", err)
	}
	return raw, t, nil
}

// ListMCPTokens returns the user's live tokens, newest first.
func (s *Service) ListMCPTokens(ctx context.Context, userID string) ([]MCPToken, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id::text, name, created_at, last_used_at FROM mcp_tokens
		 WHERE user_id = $1 AND revoked_at IS NULL ORDER BY created_at DESC LIMIT $2`, userID, MaxMCPTokens)
	if err != nil {
		return nil, fmt.Errorf("users: list mcp tokens: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (MCPToken, error) {
		var t MCPToken
		return t, r.Scan(&t.ID, &t.Name, &t.CreatedAt, &t.LastUsedAt)
	})
	if err != nil {
		return nil, fmt.Errorf("users: scan mcp tokens: %w", err)
	}
	return out, nil
}

// RevokeMCPToken revokes one of the user's tokens; false when not found.
func (s *Service) RevokeMCPToken(ctx context.Context, userID, id string) (bool, error) {
	tag, err := s.pool.Exec(ctx,
		`UPDATE mcp_tokens SET revoked_at = now() WHERE id = $1 AND user_id = $2 AND revoked_at IS NULL`, id, userID)
	if err != nil {
		return false, fmt.Errorf("users: revoke mcp token: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// AuthenticateMCP maps a bearer token to its user (mcp.Server.Authenticate).
func (s *Service) AuthenticateMCP(ctx context.Context, raw string) (string, error) {
	if !strings.HasPrefix(raw, MCPTokenPrefix) || len(raw) > 128 {
		return "", mcp.ErrInvalidToken
	}
	var userID string
	err := s.pool.QueryRow(ctx,
		`UPDATE mcp_tokens SET last_used_at = now()
		 WHERE token_hash = $1 AND revoked_at IS NULL
		 RETURNING user_id::text`, auth.HashToken(raw)).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", mcp.ErrInvalidToken
	}
	if err != nil {
		return "", fmt.Errorf("users: authenticate mcp: %w", err)
	}
	return userID, nil
}
