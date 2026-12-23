// Package setup is the first-run setup of a self-hosted install (milestone
// 7): the GitHub App made through GitHub's app manifest flow, stored
// encrypted in install_github_app, and the "Getting started" checks.
// Contract: openspec/changes/m7/contracts.md. Change it there first.
package setup

import "time"

// MinTokenLen is the shortest SHIPLOG_SETUP_TOKEN the API accepts.
const MinTokenLen = 32

// StateCookie holds the manifest flow's state between the redirect to
// GitHub and its callback (HttpOnly, SameSite=Lax, Path=/api/setup, 1 hour).
const StateCookie = "shiplog_setup_state"

// GitHub sources of Status.GitHub.
const (
	SourceEnv     = "env"     // SHIPLOG_GITHUB_* set: setup is closed
	SourceStored  = "stored"  // made by the setup page: install_github_app
	SourceMissing = "missing" // neither: the API runs in setup mode
)

// AppInfo is the public part of the stored GitHub App.
type AppInfo struct {
	Slug       string    `json:"slug"`
	HTMLURL    string    `json:"html_url"`    // https://github.com/apps/<slug>
	OwnerLogin string    `json:"owner_login"` // the account that owns the App
	OwnerType  string    `json:"owner_type"`  // "User" or "Organization"
	CreatedAt  time.Time `json:"created_at"`
}

// Status is GET /api/setup. Public: it holds no secret.
type Status struct {
	// Mode is "setup" while GitHub is missing: nobody can sign in (no
	// OAuth), so every signed-in route answers 401 as usual, while the
	// runner routes work and the setup routes are open. Else "ready".
	Mode   string `json:"mode"`
	GitHub string `json:"github"` // SourceEnv, SourceStored or SourceMissing
	// SetupOpen is true in setup mode when SHIPLOG_SETUP_TOKEN is set, so
	// the page can create the App.
	SetupOpen bool     `json:"setup_open"`
	App       *AppInfo `json:"app"`        // set when GitHub is SourceStored
	PublicURL string   `json:"public_url"` // SHIPLOG_PUBLIC_URL
	// Webhooks is false when PublicURL is loopback or http: the App is made
	// without a webhook and PRs are found by the one-minute check.
	Webhooks bool `json:"webhooks"`
}

// ManifestRequest is POST /api/setup/github/manifest.
type ManifestRequest struct {
	Token string `json:"token"` // SHIPLOG_SETUP_TOKEN, compared in constant time
	// Org is "" for an App owned by the person's own account, else the
	// login of a GitHub organization they administer.
	Org string `json:"org"`
}

// ManifestResponse tells the page what to POST to GitHub: an HTML form with
// one field, "manifest" = the JSON of Manifest, to PostURL (which carries
// the state). The answer also sets StateCookie.
type ManifestResponse struct {
	PostURL  string   `json:"post_url"`
	Manifest Manifest `json:"manifest"`
}

// Manifest is GitHub's app manifest
// (docs.github.com, "Registering a GitHub App from a manifest").
type Manifest struct {
	Name               string            `json:"name"`
	URL                string            `json:"url"`
	HookAttributes     *HookAttributes   `json:"hook_attributes,omitempty"` // nil: no webhook (Status.Webhooks false)
	RedirectURL        string            `json:"redirect_url"`
	CallbackURLs       []string          `json:"callback_urls"`
	SetupURL           string            `json:"setup_url"`
	SetupOnUpdate      bool              `json:"setup_on_update"`
	Public             bool              `json:"public"`
	DefaultPermissions map[string]string `json:"default_permissions"`
	DefaultEvents      []string          `json:"default_events"` // [] without a webhook
}

// HookAttributes is the App's webhook.
type HookAttributes struct {
	URL    string `json:"url"`
	Active bool   `json:"active"`
}

// Check statuses of CheckItem.
const (
	CheckOK      = "ok"
	CheckFailed  = "failed"
	CheckPending = "pending" // cannot tell yet, e.g. no runner has polled
)

// CheckItem is one row of the Getting started page.
type CheckItem struct {
	// ID is one of: "github_app", "app_installed", "runner", "isolation",
	// "memory", "agent_key".
	ID     string `json:"id"`
	Status string `json:"status"`
	Title  string `json:"title"`  // e.g. "Network blocking works"
	Detail string `json:"detail"` // what was seen, or how to fix it
	// Action is the page that fixes it, "" when none: a dashboard path
	// ("/settings/coding-agents") or an https URL on GitHub.
	Action string `json:"action"`
}

// Checks is GET /api/setup/checks (signed in; the current workspace).
type Checks struct {
	Items []CheckItem `json:"items"` // in the order of CheckItem.ID above; never null
	Ready bool        `json:"ready"` // every item ok
}
