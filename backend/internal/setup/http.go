package setup

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/nayanjaiswal1/kit/auth"
	"github.com/nayanjaiswal1/kit/authtoken"
	"github.com/nayanjaiswal1/kit/httputil"
	"github.com/nayanjaiswal1/shiplog/backend/internal/tasks"
	"github.com/nayanjaiswal1/shiplog/backend/internal/workspaces"
)

// Handler serves /api/setup* (contracts m7 §3.1, §3.2, §3.6). It is built
// once per start of the app, so Source and SetupMode are fixed for its life;
// the restart after the callback builds a new one.
type Handler struct {
	Store     *Store
	Source    string     // SourceEnv, SourceStored or SourceMissing
	App       *StoredApp // set when Source is SourceStored
	SetupMode bool       // SourceMissing and no dev login
	Token     string     // SHIPLOG_SETUP_TOKEN; "" keeps the setup page closed
	PublicURL string
	// Webhooks: PublicURL is https and not loopback, so GitHub can deliver.
	Webhooks      bool
	SecureCookies bool
	GitHubWebURL  string // https://github.com
	GitHubAPIURL  string // https://api.github.com
	// For the checks: whether the App is configured, its slug, and the
	// default memory of a task.
	AppEnabled    bool
	AppSlug       string
	TaskMemoryMiB int
	Workspaces    *workspaces.Service
	Tasks         *tasks.Service
	// Restart is called once the callback stored the App, so the process
	// restarts into ready mode at once instead of at its next poll.
	Restart func()
	// HTTP makes the manifest conversion call; nil uses a 15 s client.
	HTTP *http.Client
}

// HandleStatus is GET /api/setup: public, no secret.
func (h *Handler) HandleStatus(w http.ResponseWriter, _ *http.Request) {
	st := Status{Mode: "ready", GitHub: h.Source, PublicURL: h.PublicURL, Webhooks: h.Webhooks}
	if h.SetupMode {
		st.Mode = "setup"
		st.SetupOpen = h.Token != ""
	}
	if h.App != nil {
		st.App = h.App.Info()
	}
	httputil.WriteJSON(w, http.StatusOK, st)
}

// orgRE is a GitHub login.
var orgRE = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`)

// HandleManifest is POST /api/setup/github/manifest: it checks the setup
// token, sets the state cookie and returns the manifest the page posts to
// GitHub.
func (h *Handler) HandleManifest(w http.ResponseWriter, r *http.Request) {
	if !h.SetupMode || h.Token == "" {
		httputil.WriteError(w, http.StatusConflict, "setup_closed")
		return
	}
	var req ManifestRequest
	if !httputil.DecodeJSON(w, r, &req) {
		return
	}
	if subtle.ConstantTimeCompare([]byte(req.Token), []byte(h.Token)) != 1 {
		httputil.WriteError(w, http.StatusForbidden, "bad_token")
		return
	}
	if req.Org != "" && !orgRE.MatchString(req.Org) {
		httputil.WriteFieldErrors(w, http.StatusUnprocessableEntity, map[string]string{"org": "Enter the login of a GitHub organization."})
		return
	}
	state := authtoken.RandomHex(32)
	http.SetCookie(w, &http.Cookie{
		Name: StateCookie, Value: state, Path: "/api/setup", MaxAge: 3600,
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: h.SecureCookies,
	})
	post := h.GitHubWebURL + "/settings/apps/new?state=" + state
	if req.Org != "" {
		post = h.GitHubWebURL + "/organizations/" + req.Org + "/settings/apps/new?state=" + state
	}
	httputil.WriteJSON(w, http.StatusOK, ManifestResponse{PostURL: post, Manifest: h.manifest()})
}

// manifest is the GitHub App the setup page makes (contracts m7 §3.2).
func (h *Handler) manifest() Manifest {
	m := Manifest{
		Name:          "shiplog-" + strings.ToLower(rand.Text()[:6]),
		URL:           h.PublicURL,
		RedirectURL:   h.PublicURL + "/api/setup/github/callback",
		CallbackURLs:  []string{h.PublicURL + "/api/auth/github/callback"},
		SetupURL:      h.PublicURL + "/github/setup",
		SetupOnUpdate: true,
		DefaultPermissions: map[string]string{
			"contents": "write", "pull_requests": "write", "metadata": "read", "issues": "read",
			"actions": "read", "checks": "read", "members": "read",
		},
		DefaultEvents: []string{},
		// Always sent: GitHub defaults hook_attributes.active to true and
		// then requires a URL, so a loopback install sends active false.
		HookAttributes: &HookAttributes{URL: h.PublicURL + "/api/github/webhook", Active: h.Webhooks},
	}
	if h.Webhooks {
		m.DefaultEvents = []string{"pull_request", "push", "create", "delete", "release", "issues", "workflow_run", "check_suite", "member", "repository"}
	}
	return m
}

// codeRE bounds the conversion code before it goes into a GitHub path.
var codeRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,200}$`)

// HandleCallback is GET /api/setup/github/callback, where GitHub sends the
// browser after making the App. It always answers a 303 to the setup page.
// The code, the pem and the secrets are never logged.
func (h *Handler) HandleCallback(w http.ResponseWriter, r *http.Request) {
	done := func(q string) { http.Redirect(w, r, "/setup?"+q, http.StatusSeeOther) }
	cookie, _ := r.Cookie(StateCookie)
	http.SetCookie(w, &http.Cookie{
		Name: StateCookie, Value: "", Path: "/api/setup", MaxAge: -1,
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: h.SecureCookies,
	})
	state := r.URL.Query().Get("state")
	if cookie == nil || state == "" || subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(state)) != 1 {
		done("error=state")
		return
	}
	if !h.SetupMode {
		done("error=closed")
		return
	}
	code := r.URL.Query().Get("code")
	if !codeRE.MatchString(code) {
		done("error=conversion")
		return
	}
	app, err := h.convert(r.Context(), code)
	if err != nil {
		slog.Error("setup: app manifest conversion", "error", err)
		done("error=conversion")
		return
	}
	inserted, err := h.Store.Insert(r.Context(), app)
	if err != nil {
		slog.Error("setup: store app", "error", err)
		done("error=conversion")
		return
	}
	if !inserted {
		done("error=exists")
		return
	}
	slog.Info("setup: GitHub App stored", "slug", app.Slug, "owner", app.OwnerLogin)
	if h.Restart != nil {
		h.Restart()
	}
	done("done=1")
}

// conversion is GitHub's answer to POST /app-manifests/{code}/conversions.
type conversion struct {
	ID      int64  `json:"id"`
	Slug    string `json:"slug"`
	HTMLURL string `json:"html_url"`
	Owner   struct {
		Login string `json:"login"`
		ID    int64  `json:"id"`
		Type  string `json:"type"`
	} `json:"owner"`
	ClientID      string  `json:"client_id"`
	ClientSecret  string  `json:"client_secret"`
	WebhookSecret *string `json:"webhook_secret"`
	PEM           string  `json:"pem"`
}

var slugRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,99}$`)

// convert trades the one-time code for the App's credentials. Errors name
// no secret and not the code.
func (h *Handler) convert(ctx context.Context, code string) (StoredApp, error) {
	client := h.HTTP
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.GitHubAPIURL+"/app-manifests/"+url.PathEscape(code)+"/conversions", nil)
	if err != nil {
		return StoredApp{}, errors.New("build request")
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := client.Do(req)
	if err != nil {
		// The URL in a *url.Error holds the code: keep only the cause.
		var uerr *url.Error
		if errors.As(err, &uerr) {
			err = uerr.Err
		}
		return StoredApp{}, fmt.Errorf("call GitHub: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return StoredApp{}, fmt.Errorf("GitHub answered %d", resp.StatusCode)
	}
	var c conversion
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&c); err != nil {
		return StoredApp{}, errors.New("GitHub's answer is not JSON")
	}
	switch {
	case c.ID <= 0, !slugRE.MatchString(c.Slug), !strings.HasPrefix(c.HTMLURL, "https://"), len(c.HTMLURL) > 300,
		c.Owner.Login == "", len(c.Owner.Login) > 100, c.Owner.ID <= 0,
		c.Owner.Type != "User" && c.Owner.Type != "Organization",
		c.ClientID == "", len(c.ClientID) > 100, c.ClientSecret == "", c.PEM == "":
		return StoredApp{}, errors.New("GitHub's answer misses fields")
	}
	hook := authtoken.RandomHex(32) // no webhook: a secret nobody uses, but the column needs one
	if c.WebhookSecret != nil && *c.WebhookSecret != "" {
		hook = *c.WebhookSecret
	}
	return StoredApp{
		AppID: c.ID, Slug: c.Slug, HTMLURL: c.HTMLURL, OwnerLogin: c.Owner.Login, OwnerID: c.Owner.ID, OwnerType: c.Owner.Type,
		ClientID: c.ClientID, ClientSecret: c.ClientSecret, PrivateKey: c.PEM, WebhookSecret: hook,
	}, nil
}

// HandleChecks is GET /api/setup/checks: the Getting started list of the
// caller's current workspace.
func (h *Handler) HandleChecks(w http.ResponseWriter, r *http.Request) {
	userID, _ := auth.UserID(r.Context())
	c, err := h.Checks(r.Context(), workspaces.FromContext(r.Context()), userID)
	if err != nil {
		slog.Error("setup: checks", "error", err)
		httputil.WriteError(w, http.StatusInternalServerError, "Could not read the setup checks.")
		return
	}
	httputil.WriteJSON(w, http.StatusOK, c)
}

// Checks computes the six items of contracts m7 §3.6, in that order.
func (h *Handler) Checks(ctx context.Context, cur workspaces.Current, userID string) (Checks, error) {
	item := func(id, title string, ok bool, detail, action string) CheckItem {
		if ok {
			return CheckItem{ID: id, Status: CheckOK, Title: title}
		}
		return CheckItem{ID: id, Status: CheckFailed, Title: title, Detail: detail, Action: action}
	}
	installation, err := h.Workspaces.Installation(ctx, cur.ID)
	if err != nil {
		return Checks{}, err
	}
	// Only owners and admins can install the App, as on the workspace page.
	installDetail, installLink := "Ask an owner or admin of this workspace to install the GitHub App.", ""
	if cur.CanManage() {
		installDetail = "Install the GitHub App on the repositories you want previews of."
		installLink = workspaces.AppInfo{WebURL: h.GitHubWebURL, Slug: h.AppSlug}.InstallURL(cur.ID)
	}
	runner, found, err := h.Tasks.BestRunner(ctx, cur.ID)
	if err != nil {
		return Checks{}, err
	}
	var hasKey bool
	if err := h.Store.pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM agent_keys k WHERE k.workspace_id = $1 AND k.paused_at IS NULL
		                AND (k.user_id IS NULL OR k.user_id = $2))`, cur.ID, userID).Scan(&hasKey); err != nil {
		return Checks{}, fmt.Errorf("setup: usable keys: %w", err)
	}

	items := []CheckItem{
		item("github_app", "GitHub App created", h.AppEnabled, "Create the GitHub App on the setup page.", "/setup"),
		item("app_installed", "GitHub App installed", installation != 0,
			installDetail, installLink),
		item("runner", "A runner is online", found && runner.Online && runner.Accepting,
			"No runner is online. Run deploy/local/install.sh, or add one.", "/settings/runners"),
	}
	const notReported = "The runner has not reported it yet."
	isolation := CheckItem{ID: "isolation", Title: "Network blocking works", Status: CheckPending, Detail: notReported}
	memory := CheckItem{ID: "memory", Title: "The runner has enough memory", Status: CheckPending, Detail: notReported}
	if found {
		switch iso := runner.Checks.Isolation; iso.Status {
		case CheckOK:
			isolation.Status, isolation.Detail = CheckOK, ""
		case "", CheckPending:
		default:
			isolation.Status, isolation.Detail = CheckFailed, iso.Detail
		}
		memory = item("memory", memory.Title, runner.MaxMemoryMiB == 0 || runner.MaxMemoryMiB >= h.TaskMemoryMiB,
			fmt.Sprintf("A task needs %d MiB; the runner offers %d MiB.", h.TaskMemoryMiB, runner.MaxMemoryMiB), "/settings/runners")
	}
	items = append(items, isolation, memory,
		item("agent_key", "A coding agent key", hasKey, "Add a Claude or OpenAI API key.", "/settings/coding-agents"))
	ready := true
	for _, it := range items {
		ready = ready && it.Status == CheckOK
	}
	return Checks{Items: items, Ready: ready}, nil
}
