package workspaces

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/nayanjaiswal1/kit/db"
	"github.com/nayanjaiswal1/shiplog/backend/internal/github"
)

var (
	// ErrNoApp means no GitHub App is configured on this server.
	ErrNoApp = errors.New("workspaces: github app not configured")
	// ErrNotInstallAdmin means the user does not administer the account the
	// app was installed on.
	ErrNotInstallAdmin = errors.New("workspaces: not an admin of the installation account")
	// ErrNeedOrgScope means the user's GitHub token cannot read org memberships.
	ErrNeedOrgScope = errors.New("workspaces: token lacks read:org")
	// ErrNoInstallation means background work found no usable App
	// installation on the workspace (unlinked or suspended).
	ErrNoInstallation = errors.New("workspaces: no usable github app installation")
)

// LinkInstallation connects GitHub App installation id to a workspace after
// GitHub redirects the installer back. The caller must administer the
// account the app is installed on (the user itself, or an org they are an
// admin of): the installation id arrives in a URL anyone can craft.
//
// The installation joins, in order: the workspace already linked to it (the
// caller becomes an admin there), the team workspace named by state if the
// caller manages it and it has no installation yet, or a new workspace named
// after the account. The caller is switched to it.
func (s *Service) LinkInstallation(ctx context.Context, userID string, installationID int64, state string) (string, error) {
	if s.app == nil {
		return "", ErrNoApp
	}
	in, err := s.app.Installation(ctx, installationID)
	if errors.Is(err, github.ErrNotFound) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	if err := s.checkInstallAdmin(ctx, userID, in); err != nil {
		return "", err
	}
	id, err := s.link(ctx, userID, in, state)
	if db.IsUniqueViolation(err) { // a concurrent callback linked it first: join that one
		id, err = s.link(ctx, userID, in, "")
	}
	return id, err
}

func (s *Service) checkInstallAdmin(ctx context.Context, userID string, in github.Installation) error {
	var githubID int64
	if err := s.pool.QueryRow(ctx, `SELECT github_id FROM users WHERE id = $1`, userID).Scan(&githubID); err != nil {
		return fmt.Errorf("workspaces: load github id: %w", err)
	}
	if in.Account.Type != "Organization" {
		if in.Account.ID != githubID {
			return ErrNotInstallAdmin
		}
		return nil
	}
	gh, err := s.users.GitHub(ctx, userID)
	if err != nil {
		return err
	}
	m, err := gh.MyOrgMembership(ctx, in.Account.Login)
	switch {
	case errors.Is(err, github.ErrNotFound):
		return ErrNotInstallAdmin
	case errors.Is(err, github.ErrForbidden):
		return ErrNeedOrgScope
	case err != nil:
		return fmt.Errorf("workspaces: org membership: %w", err)
	}
	if m.State != "active" || m.Role != "admin" {
		return ErrNotInstallAdmin
	}
	return nil
}

func (s *Service) link(ctx context.Context, userID string, in github.Installation, state string) (string, error) {
	var id string
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx,
			`UPDATE workspaces SET github_account = $2, github_suspended_at = $3
			 WHERE github_installation_id = $1 RETURNING id::text`,
			in.ID, in.Account.Login, in.SuspendedAt).Scan(&id)
		switch {
		case err == nil:
			if _, err := tx.Exec(ctx,
				`INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'admin')
				 ON CONFLICT (workspace_id, user_id) DO UPDATE SET role = 'admin' WHERE workspace_members.role = 'member'`,
				id, userID); err != nil {
				return fmt.Errorf("workspaces: join installation workspace: %w", err)
			}
		case !errors.Is(err, pgx.ErrNoRows):
			return fmt.Errorf("workspaces: find installation workspace: %w", err)
		case state != "":
			err := tx.QueryRow(ctx,
				`UPDATE workspaces w SET github_installation_id = $3, github_account = $4, github_suspended_at = $5
				 FROM workspace_members m
				 WHERE w.id = $1 AND m.workspace_id = w.id AND m.user_id = $2 AND m.role IN ('owner', 'admin')
				   AND w.github_installation_id IS NULL
				 RETURNING w.id::text`,
				state, userID, in.ID, in.Account.Login, in.SuspendedAt).Scan(&id)
			if err == nil {
				break
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("workspaces: link state workspace: %w", err)
			}
			fallthrough
		default:
			inst := in.ID
			if id, err = createTeam(ctx, tx, userID, in.Account.Login, &inst, in.Account.Login); err != nil {
				return err
			}
			if in.SuspendedAt != nil {
				if _, err := tx.Exec(ctx, `UPDATE workspaces SET github_suspended_at = $2 WHERE id = $1`, id, in.SuspendedAt); err != nil {
					return fmt.Errorf("workspaces: mark suspended: %w", err)
				}
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET active_workspace_id = $2 WHERE id = $1`, userID, id); err != nil {
			return fmt.Errorf("workspaces: activate: %w", err)
		}
		return nil
	})
	return id, err
}

// InstallationEvent applies an `installation` webhook inside the caller's
// transaction: a deleted installation is unlinked (the workspace and its data
// stay and sync falls back to member tokens); suspend and unsuspend toggle
// its use.
func (s *Service) InstallationEvent(ctx context.Context, tx pgx.Tx, action string, installationID int64) error {
	var q string
	switch action {
	case "deleted":
		q = `UPDATE workspaces SET github_installation_id = NULL, github_suspended_at = NULL WHERE github_installation_id = $1`
	case "suspend":
		q = `UPDATE workspaces SET github_suspended_at = now() WHERE github_installation_id = $1`
	case "unsuspend":
		q = `UPDATE workspaces SET github_suspended_at = NULL WHERE github_installation_id = $1`
	default:
		return nil
	}
	if s.app != nil {
		s.app.Forget(installationID)
	}
	if _, err := tx.Exec(ctx, q, installationID); err != nil {
		return fmt.Errorf("workspaces: installation %s: %w", action, err)
	}
	return nil
}

// InvalidateAccess makes every user's mirrored permission on repo (owner/name)
// stale, so it is checked with GitHub again on the next read. Called for
// `member` and `repository` webhooks; the last known answer holds until then.
func (s *Service) InvalidateAccess(ctx context.Context, tx pgx.Tx, repo string) error {
	if _, err := tx.Exec(ctx, `UPDATE repo_access SET checked_at = '-infinity' WHERE full_name = lower($1)`, repo); err != nil {
		return fmt.Errorf("workspaces: invalidate access: %w", err)
	}
	return nil
}
