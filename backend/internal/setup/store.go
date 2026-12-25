package setup

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nayanjaiswal1/kit/secrets"
)

// StoredApp is the install_github_app row with its secrets decrypted. It
// never leaves the API: Status shows only its AppInfo.
type StoredApp struct {
	AppID         int64
	Slug          string
	HTMLURL       string
	OwnerLogin    string
	OwnerID       int64
	OwnerType     string // "User" or "Organization"
	ClientID      string
	ClientSecret  string
	PrivateKey    string // PEM
	WebhookSecret string
	CreatedAt     time.Time
}

// Info is the public part of the App.
func (a *StoredApp) Info() *AppInfo {
	return &AppInfo{Slug: a.Slug, HTMLURL: a.HTMLURL, OwnerLogin: a.OwnerLogin, OwnerType: a.OwnerType, CreatedAt: a.CreatedAt}
}

// Store reads and writes install_github_app; secrets are sealed with the
// install's vault and stored base64, like agent_keys.value_enc.
type Store struct {
	pool  *pgxpool.Pool
	vault *secrets.Vault
}

// NewStore returns a Store.
func NewStore(pool *pgxpool.Pool, vault *secrets.Vault) *Store {
	return &Store{pool: pool, vault: vault}
}

// Exists reports whether the App row is there; setup mode polls it to
// restart once the callback (of any process) stored it.
func (s *Store) Exists(ctx context.Context) (bool, error) {
	var ok bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM install_github_app)`).Scan(&ok); err != nil {
		return false, fmt.Errorf("setup: app exists: %w", err)
	}
	return ok, nil
}

// Load returns the stored App, nil when there is none.
func (s *Store) Load(ctx context.Context) (*StoredApp, error) {
	var a StoredApp
	var secret, key, hook string
	err := s.pool.QueryRow(ctx,
		`SELECT app_id, slug, html_url, owner_login, owner_id, owner_type, client_id,
		        client_secret_enc, private_key_enc, webhook_secret_enc, created_at
		 FROM install_github_app`,
	).Scan(&a.AppID, &a.Slug, &a.HTMLURL, &a.OwnerLogin, &a.OwnerID, &a.OwnerType, &a.ClientID, &secret, &key, &hook, &a.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("setup: load app: %w", err)
	}
	for _, f := range []struct {
		enc string
		dst *string
	}{{secret, &a.ClientSecret}, {key, &a.PrivateKey}, {hook, &a.WebhookSecret}} {
		if *f.dst, err = s.open(f.enc); err != nil {
			return nil, err
		}
	}
	return &a, nil
}

// Insert stores the App once; false when a row was already there.
func (s *Store) Insert(ctx context.Context, a StoredApp) (bool, error) {
	var sealed [3]string
	for i, v := range []string{a.ClientSecret, a.PrivateKey, a.WebhookSecret} {
		b, err := s.vault.Encrypt([]byte(v))
		if err != nil {
			return false, fmt.Errorf("setup: encrypt: %w", err)
		}
		sealed[i] = base64.StdEncoding.EncodeToString(b)
	}
	tag, err := s.pool.Exec(ctx,
		`INSERT INTO install_github_app (app_id, slug, html_url, owner_login, owner_id, owner_type, client_id,
		                                 client_secret_enc, private_key_enc, webhook_secret_enc)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) ON CONFLICT (id) DO NOTHING`,
		a.AppID, a.Slug, a.HTMLURL, a.OwnerLogin, a.OwnerID, a.OwnerType, a.ClientID, sealed[0], sealed[1], sealed[2])
	if err != nil {
		return false, fmt.Errorf("setup: insert app: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

func (s *Store) open(enc string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		return "", fmt.Errorf("setup: decode secret: %w", err)
	}
	b, err := s.vault.Decrypt(raw)
	if err != nil {
		return "", fmt.Errorf("setup: decrypt secret: %w", err)
	}
	return string(b), nil
}
