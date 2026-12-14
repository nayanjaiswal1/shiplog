// Package users stores shiplog accounts (one per GitHub identity), their
// encrypted GitHub tokens and their MCP access tokens.
package users

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nayanjaiswal1/shiplog/backend/internal/github"
	"github.com/nayanjaiswal1/shiplog/backend/pkg/secrets"
)

// ErrNotFound means no such user.
var ErrNotFound = errors.New("users: not found")

// Service reads and writes users.
type Service struct {
	pool  *pgxpool.Pool
	vault *secrets.Vault
	ghAPI string
}

// New returns a Service. ghAPI is the GitHub REST base URL.
func New(pool *pgxpool.Pool, vault *secrets.Vault, ghAPI string) *Service {
	return &Service{pool: pool, vault: vault, ghAPI: ghAPI}
}

// User is the public view of an account.
type User struct {
	ID        string `json:"id"`
	Login     string `json:"login"`
	Name      string `json:"name"`
	AvatarURL string `json:"avatar_url"`
}

// UpsertFromToken resolves the GitHub identity behind token and creates or
// updates the matching user, storing the token encrypted.
func (s *Service) UpsertFromToken(ctx context.Context, token string) (string, error) {
	gu, err := github.New(s.ghAPI, token).CurrentUser(ctx)
	if err != nil {
		return "", fmt.Errorf("users: fetch github user: %w", err)
	}
	if gu.ID == 0 || gu.Login == "" {
		return "", errors.New("users: github returned no user id")
	}
	sealed, err := s.vault.Encrypt([]byte(token))
	if err != nil {
		return "", fmt.Errorf("users: encrypt token: %w", err)
	}
	var id string
	err = s.pool.QueryRow(ctx,
		`INSERT INTO users (github_id, login, name, avatar_url, github_token_enc)
		 VALUES ($1, $2, $3, $4, $5)
		 ON CONFLICT (github_id) DO UPDATE SET login = EXCLUDED.login, name = EXCLUDED.name,
		   avatar_url = EXCLUDED.avatar_url, github_token_enc = EXCLUDED.github_token_enc, updated_at = now()
		 RETURNING id::text`,
		gu.ID, gu.Login, gu.Name, gu.AvatarURL, sealed,
	).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("users: upsert: %w", err)
	}
	return id, nil
}

// Get returns a user.
func (s *Service) Get(ctx context.Context, id string) (User, error) {
	var u User
	err := s.pool.QueryRow(ctx, `SELECT id::text, login, name, avatar_url FROM users WHERE id = $1`, id).
		Scan(&u.ID, &u.Login, &u.Name, &u.AvatarURL)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrNotFound
	}
	if err != nil {
		return User{}, fmt.Errorf("users: get: %w", err)
	}
	return u, nil
}

// GitHubToken decrypts the user's GitHub token.
func (s *Service) GitHubToken(ctx context.Context, id string) (string, error) {
	var sealed []byte
	err := s.pool.QueryRow(ctx, `SELECT github_token_enc FROM users WHERE id = $1`, id).Scan(&sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("users: load token: %w", err)
	}
	plain, err := s.vault.Decrypt(sealed)
	if err != nil {
		return "", fmt.Errorf("users: decrypt token: %w", err)
	}
	return string(plain), nil
}

// GitHub returns an API client acting as the user.
func (s *Service) GitHub(ctx context.Context, id string) (*github.Client, error) {
	token, err := s.GitHubToken(ctx, id)
	if err != nil {
		return nil, err
	}
	return github.New(s.ghAPI, token), nil
}
