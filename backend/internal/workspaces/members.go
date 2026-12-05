package workspaces

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/nayanjaiswal1/shiplog/backend/internal/github"
)

var (
	// ErrNoUser means the session's user no longer exists.
	ErrNoUser = errors.New("workspaces: no such user")
	// ErrNotFound means no such workspace, member or invite for this caller.
	ErrNotFound = errors.New("workspaces: not found")
	// ErrPersonal means the action needs a team workspace.
	ErrPersonal = errors.New("workspaces: personal workspace")
	// ErrForbidden means the caller's role does not allow the action.
	ErrForbidden = errors.New("workspaces: not allowed")
	// ErrLastOwner means the change would leave the workspace without an owner.
	ErrLastOwner = errors.New("workspaces: last owner")
	// ErrLimit means a per-user or per-workspace cap was reached.
	ErrLimit = errors.New("workspaces: limit reached")
	// ErrAlreadyMember means the invited account is already a member.
	ErrAlreadyMember = errors.New("workspaces: already a member")
	// ErrNoGitHubUser means no GitHub account has that login.
	ErrNoGitHubUser = errors.New("workspaces: no such github user")
)

// Caps keep every list below bounded without pagination.
const (
	MaxMembers    = 200 // members plus pending invites, per workspace
	MaxWorkspaces = 200 // memberships per user
	MaxOwned      = 20  // team workspaces a user may create
)

// Summary is one of the caller's workspaces.
type Summary struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Role          string `json:"role"`
	Personal      bool   `json:"personal"`
	GitHubAccount string `json:"github_account"`
	Installed     bool   `json:"installed"`
	Suspended     bool   `json:"suspended"`
	Active        bool   `json:"active"`
}

// List returns the user's workspaces: personal first, then by name.
func (s *Service) List(ctx context.Context, userID, activeID string) ([]Summary, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT w.id::text, w.name, m.role, w.personal_owner IS NOT NULL, w.github_account,
		        w.github_installation_id IS NOT NULL, w.github_suspended_at IS NOT NULL
		 FROM workspace_members m JOIN workspaces w ON w.id = m.workspace_id
		 WHERE m.user_id = $1
		 ORDER BY w.personal_owner IS NULL, lower(w.name), w.id LIMIT $2`, userID, MaxWorkspaces)
	if err != nil {
		return nil, fmt.Errorf("workspaces: list: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Summary, error) {
		var x Summary
		err := r.Scan(&x.ID, &x.Name, &x.Role, &x.Personal, &x.GitHubAccount, &x.Installed, &x.Suspended)
		x.Active = x.ID == activeID
		return x, err
	})
	if err != nil {
		return nil, fmt.Errorf("workspaces: scan list: %w", err)
	}
	return out, nil
}

// Get returns one workspace summary for a member.
func (s *Service) Get(ctx context.Context, userID, id string) (Summary, error) {
	var x Summary
	err := s.pool.QueryRow(ctx,
		`SELECT w.id::text, w.name, m.role, w.personal_owner IS NOT NULL, w.github_account,
		        w.github_installation_id IS NOT NULL, w.github_suspended_at IS NOT NULL
		 FROM workspace_members m JOIN workspaces w ON w.id = m.workspace_id
		 WHERE m.user_id = $1 AND w.id = $2`, userID, id,
	).Scan(&x.ID, &x.Name, &x.Role, &x.Personal, &x.GitHubAccount, &x.Installed, &x.Suspended)
	if errors.Is(err, pgx.ErrNoRows) {
		return Summary{}, ErrNotFound
	}
	if err != nil {
		return Summary{}, fmt.Errorf("workspaces: get: %w", err)
	}
	x.Active = true
	return x, nil
}

// Create makes a team workspace owned by the user and switches to it.
func (s *Service) Create(ctx context.Context, userID, name string) (string, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", fmt.Errorf("workspaces: begin: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	// Serialise this user's creates so the cap holds under concurrency.
	if _, err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR UPDATE`, userID); err != nil {
		return "", fmt.Errorf("workspaces: lock user: %w", err)
	}
	var owned int
	if err := tx.QueryRow(ctx,
		`SELECT count(*) FROM workspace_members m JOIN workspaces w ON w.id = m.workspace_id
		 WHERE m.user_id = $1 AND m.role = 'owner' AND w.personal_owner IS NULL`, userID).Scan(&owned); err != nil {
		return "", fmt.Errorf("workspaces: count owned: %w", err)
	}
	if owned >= MaxOwned {
		return "", ErrLimit
	}
	id, err := createTeam(ctx, tx, userID, name, nil, "")
	if err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("workspaces: commit: %w", err)
	}
	return id, nil
}

func createTeam(ctx context.Context, tx pgx.Tx, userID, name string, installation *int64, account string) (string, error) {
	var id string
	if err := tx.QueryRow(ctx,
		`INSERT INTO workspaces (name, github_installation_id, github_account) VALUES ($1, $2, $3) RETURNING id::text`,
		name, installation, account).Scan(&id); err != nil {
		return "", fmt.Errorf("workspaces: create: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'owner')`, id, userID); err != nil {
		return "", fmt.Errorf("workspaces: add owner: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE users SET active_workspace_id = $2 WHERE id = $1`, userID, id); err != nil {
		return "", fmt.Errorf("workspaces: activate: %w", err)
	}
	return id, nil
}

// Switch makes a workspace the user is a member of their active one.
func (s *Service) Switch(ctx context.Context, userID, id string) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE users SET active_workspace_id = $2 WHERE id = $1
		 AND EXISTS (SELECT 1 FROM workspace_members WHERE workspace_id = $2 AND user_id = $1)`, userID, id)
	if err != nil {
		return fmt.Errorf("workspaces: switch: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// Member is one person in a workspace.
type Member struct {
	UserID    string    `json:"user_id"`
	Login     string    `json:"login"`
	Name      string    `json:"name"`
	AvatarURL string    `json:"avatar_url"`
	Role      string    `json:"role"`
	JoinedAt  time.Time `json:"joined_at"`
}

// Members lists a workspace's members, owners first.
func (s *Service) Members(ctx context.Context, workspaceID string) ([]Member, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT u.id::text, u.login, u.name, u.avatar_url, m.role, m.created_at
		 FROM workspace_members m JOIN users u ON u.id = m.user_id
		 WHERE m.workspace_id = $1
		 ORDER BY array_position(ARRAY['owner','admin','member'], m.role), lower(u.login) LIMIT $2`,
		workspaceID, MaxMembers)
	if err != nil {
		return nil, fmt.Errorf("workspaces: members: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Member, error) {
		var m Member
		return m, r.Scan(&m.UserID, &m.Login, &m.Name, &m.AvatarURL, &m.Role, &m.JoinedAt)
	})
	if err != nil {
		return nil, fmt.Errorf("workspaces: scan members: %w", err)
	}
	return out, nil
}

// Invite is a pending invitation.
type Invite struct {
	GitHubID  int64     `json:"github_id"`
	Login     string    `json:"login"`
	Role      string    `json:"role"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Invites lists a workspace's unexpired invites, newest first.
func (s *Service) Invites(ctx context.Context, workspaceID string) ([]Invite, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT github_id, login, role, created_at, expires_at FROM workspace_invites
		 WHERE workspace_id = $1 AND expires_at > now() ORDER BY created_at DESC LIMIT $2`, workspaceID, MaxMembers)
	if err != nil {
		return nil, fmt.Errorf("workspaces: invites: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Invite, error) {
		var i Invite
		return i, r.Scan(&i.GitHubID, &i.Login, &i.Role, &i.CreatedAt, &i.ExpiresAt)
	})
	if err != nil {
		return nil, fmt.Errorf("workspaces: scan invites: %w", err)
	}
	return out, nil
}

// InviteMember invites a GitHub login to the caller's team workspace (or
// renews the invite). Only owners and admins invite.
func (s *Service) InviteMember(ctx context.Context, ws Current, inviterID, login, role string) (Invite, error) {
	if ws.Personal {
		return Invite{}, ErrPersonal
	}
	if !ws.CanManage() {
		return Invite{}, ErrForbidden
	}
	gh, err := s.users.GitHub(ctx, inviterID)
	if err != nil {
		return Invite{}, err
	}
	gu, err := gh.UserByLogin(ctx, login)
	if errors.Is(err, github.ErrNotFound) {
		return Invite{}, ErrNoGitHubUser
	}
	if err != nil {
		return Invite{}, fmt.Errorf("workspaces: look up %s: %w", login, err)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Invite{}, fmt.Errorf("workspaces: begin: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	// Serialise invites and joins of this workspace so the cap holds.
	if _, err := tx.Exec(ctx, `SELECT 1 FROM workspaces WHERE id = $1 FOR UPDATE`, ws.ID); err != nil {
		return Invite{}, fmt.Errorf("workspaces: lock: %w", err)
	}
	var member bool
	var seats int
	if err := tx.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM workspace_members m JOIN users u ON u.id = m.user_id
		                WHERE m.workspace_id = $1 AND u.github_id = $2),
		        (SELECT count(*) FROM workspace_members WHERE workspace_id = $1)
		      + (SELECT count(*) FROM workspace_invites WHERE workspace_id = $1 AND expires_at > now() AND github_id <> $2)`,
		ws.ID, gu.ID).Scan(&member, &seats); err != nil {
		return Invite{}, fmt.Errorf("workspaces: invite checks: %w", err)
	}
	if member {
		return Invite{}, ErrAlreadyMember
	}
	if seats >= MaxMembers {
		return Invite{}, ErrLimit
	}
	inv := Invite{GitHubID: gu.ID, Login: gu.Login, Role: role}
	if err := tx.QueryRow(ctx,
		`INSERT INTO workspace_invites (workspace_id, github_id, login, role, invited_by) VALUES ($1, $2, $3, $4, $5)
		 ON CONFLICT (workspace_id, github_id) DO UPDATE SET login = EXCLUDED.login, role = EXCLUDED.role,
		   invited_by = EXCLUDED.invited_by, created_at = now(), expires_at = now() + interval '14 days'
		 RETURNING created_at, expires_at`,
		ws.ID, gu.ID, gu.Login, role, inviterID).Scan(&inv.CreatedAt, &inv.ExpiresAt); err != nil {
		return Invite{}, fmt.Errorf("workspaces: save invite: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Invite{}, fmt.Errorf("workspaces: commit: %w", err)
	}
	return inv, nil
}

// RevokeInvite deletes a pending invite of the caller's workspace.
func (s *Service) RevokeInvite(ctx context.Context, ws Current, githubID int64) error {
	if !ws.CanManage() {
		return ErrForbidden
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM workspace_invites WHERE workspace_id = $1 AND github_id = $2`, ws.ID, githubID)
	if err != nil {
		return fmt.Errorf("workspaces: revoke invite: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// MyInvite is an invitation addressed to the caller.
type MyInvite struct {
	WorkspaceID   string    `json:"workspace_id"`
	WorkspaceName string    `json:"workspace_name"`
	Role          string    `json:"role"`
	InvitedBy     string    `json:"invited_by"`
	ExpiresAt     time.Time `json:"expires_at"`
}

// MyInvites lists the unexpired invites addressed to the user's GitHub account.
func (s *Service) MyInvites(ctx context.Context, userID string) ([]MyInvite, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT w.id::text, w.name, i.role, b.login, i.expires_at
		 FROM users u
		 JOIN workspace_invites i ON i.github_id = u.github_id AND i.expires_at > now()
		 JOIN workspaces w ON w.id = i.workspace_id
		 JOIN users b ON b.id = i.invited_by
		 WHERE u.id = $1 ORDER BY i.created_at DESC LIMIT $2`, userID, MaxWorkspaces)
	if err != nil {
		return nil, fmt.Errorf("workspaces: my invites: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (MyInvite, error) {
		var i MyInvite
		return i, r.Scan(&i.WorkspaceID, &i.WorkspaceName, &i.Role, &i.InvitedBy, &i.ExpiresAt)
	})
	if err != nil {
		return nil, fmt.Errorf("workspaces: scan my invites: %w", err)
	}
	return out, nil
}

// AcceptInvite joins the workspace the user was invited to and switches to it.
func (s *Service) AcceptInvite(ctx context.Context, userID, workspaceID string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("workspaces: begin: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	if _, err := tx.Exec(ctx, `SELECT 1 FROM workspaces WHERE id = $1 FOR UPDATE`, workspaceID); err != nil {
		return fmt.Errorf("workspaces: lock: %w", err)
	}
	var role string
	err = tx.QueryRow(ctx,
		`DELETE FROM workspace_invites i USING users u
		 WHERE i.workspace_id = $1 AND u.id = $2 AND i.github_id = u.github_id AND i.expires_at > now()
		 RETURNING i.role`, workspaceID, userID).Scan(&role)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("workspaces: take invite: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`,
		workspaceID, userID, role); err != nil {
		return fmt.Errorf("workspaces: join: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE users SET active_workspace_id = $2 WHERE id = $1`, userID, workspaceID); err != nil {
		return fmt.Errorf("workspaces: activate: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("workspaces: commit: %w", err)
	}
	return nil
}

// DeclineInvite deletes an invite addressed to the user.
func (s *Service) DeclineInvite(ctx context.Context, userID, workspaceID string) error {
	tag, err := s.pool.Exec(ctx,
		`DELETE FROM workspace_invites i USING users u
		 WHERE i.workspace_id = $1 AND u.id = $2 AND i.github_id = u.github_id`, workspaceID, userID)
	if err != nil {
		return fmt.Errorf("workspaces: decline: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// lockMember locks the workspace's member rows and returns the target's role
// and the number of owners.
func lockMember(ctx context.Context, tx pgx.Tx, workspaceID, userID string) (role string, owners int, err error) {
	rows, err := tx.Query(ctx,
		`SELECT user_id::text, role FROM workspace_members WHERE workspace_id = $1 FOR UPDATE`, workspaceID)
	if err != nil {
		return "", 0, fmt.Errorf("workspaces: lock members: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, r string
		if err := rows.Scan(&id, &r); err != nil {
			return "", 0, fmt.Errorf("workspaces: scan member: %w", err)
		}
		if r == RoleOwner {
			owners++
		}
		if id == userID {
			role = r
		}
	}
	if err := rows.Err(); err != nil {
		return "", 0, fmt.Errorf("workspaces: lock members: %w", err)
	}
	if role == "" {
		return "", 0, ErrNotFound
	}
	return role, owners, nil
}

// SetRole changes a member's role. Admins move people between member and
// admin; only owners grant or take away ownership. A workspace keeps at least
// one owner.
func (s *Service) SetRole(ctx context.Context, ws Current, targetID, role string) error {
	if ws.Personal {
		return ErrPersonal
	}
	if !ws.CanManage() || (role == RoleOwner && ws.Role != RoleOwner) {
		return ErrForbidden
	}
	return s.inTx(ctx, func(tx pgx.Tx) error {
		cur, owners, err := lockMember(ctx, tx, ws.ID, targetID)
		if err != nil {
			return err
		}
		if cur == RoleOwner && ws.Role != RoleOwner {
			return ErrForbidden
		}
		if cur == RoleOwner && role != RoleOwner && owners == 1 {
			return ErrLastOwner
		}
		if _, err := tx.Exec(ctx,
			`UPDATE workspace_members SET role = $3 WHERE workspace_id = $1 AND user_id = $2`, ws.ID, targetID, role); err != nil {
			return fmt.Errorf("workspaces: set role: %w", err)
		}
		return nil
	})
}

// RemoveMember removes someone from the caller's workspace, or the caller
// themselves (leaving). Their MCP tokens for it are deleted with them.
func (s *Service) RemoveMember(ctx context.Context, ws Current, actorID, targetID string) error {
	if ws.Personal {
		return ErrPersonal
	}
	self := actorID == targetID
	if !self && !ws.CanManage() {
		return ErrForbidden
	}
	return s.inTx(ctx, func(tx pgx.Tx) error {
		cur, owners, err := lockMember(ctx, tx, ws.ID, targetID)
		if err != nil {
			return err
		}
		if cur == RoleOwner && !self && ws.Role != RoleOwner {
			return ErrForbidden
		}
		if cur == RoleOwner && owners == 1 {
			return ErrLastOwner
		}
		if _, err := tx.Exec(ctx,
			`DELETE FROM workspace_members WHERE workspace_id = $1 AND user_id = $2`, ws.ID, targetID); err != nil {
			return fmt.Errorf("workspaces: remove member: %w", err)
		}
		return nil
	})
}

func (s *Service) inTx(ctx context.Context, f func(pgx.Tx) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("workspaces: begin: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	if err := f(tx); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("workspaces: commit: %w", err)
	}
	return nil
}
