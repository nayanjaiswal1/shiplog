package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/nayanjaiswal1/shiplog/backend/internal/gitprovider"
)

// BaseURL is the REST API URL the App calls.
func (a *App) BaseURL() string { return a.base }

// ScopedToken mints an installation token that reaches only repo ("owner/name"
// or "name") with only perms (such as {"contents": "write"}). It is never
// cached: each caller gets its own token, and a push token is revoked after
// use. A permission the installation has not granted, or a repo outside it,
// is gitprovider.ErrPermission; an unknown installation is
// gitprovider.ErrNotFound.
func (a *App) ScopedToken(ctx context.Context, installationID int64, repo string, perms map[string]string) (string, time.Time, error) {
	name := repo[strings.LastIndexByte(repo, '/')+1:]
	if installationID <= 0 || name == "" || len(perms) == 0 {
		return "", time.Time{}, fmt.Errorf("github: scoped token: installation, repo and permissions are required")
	}
	c, err := a.appClient()
	if err != nil {
		return "", time.Time{}, err
	}
	in := struct {
		Repositories []string          `json:"repositories"`
		Permissions  map[string]string `json:"permissions"`
	}{[]string{name}, perms}
	var out struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	err = c.Send(ctx, http.MethodPost, "/app/installations/"+strconv.FormatInt(installationID, 10)+"/access_tokens", in, &out)
	switch {
	// GitHub answers 422 both for a permission the installation lacks ("not
	// granted") and for a repo it cannot reach; both are a missing grant.
	case errors.Is(err, ErrInvalid), errors.Is(err, ErrForbidden):
		return "", time.Time{}, fmt.Errorf("github: token for %s: %w: %w", repo, gitprovider.ErrPermission, err)
	case errors.Is(err, ErrNotFound):
		return "", time.Time{}, fmt.Errorf("github: installation %d: %w: %w", installationID, gitprovider.ErrNotFound, err)
	case err != nil:
		return "", time.Time{}, fmt.Errorf("github: token for %s: %w", repo, err)
	case out.Token == "":
		return "", time.Time{}, errors.New("github: scoped token response had no token")
	}
	return out.Token, out.ExpiresAt, nil
}
