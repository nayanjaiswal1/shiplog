package ghsync

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nayanjaiswal1/kit/httputil"
	"github.com/nayanjaiswal1/shiplog/backend/internal/github"
	"github.com/nayanjaiswal1/shiplog/backend/internal/workspaces"
)

// MaxWebhookBody is GitHub's own cap on a webhook payload.
const MaxWebhookBody = 25 << 20

// Webhook receives the GitHub App's webhooks at /api/github/webhook.
type Webhook struct {
	Pool   *pgxpool.Pool
	Secret string
	WS     *workspaces.Service
}

// event holds the fields of a delivery that routing needs.
type event struct {
	Action       string `json:"action"`
	Installation struct {
		ID int64 `json:"id"`
	} `json:"installation"`
	Repository struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
	PullRequest struct {
		Number int  `json:"number"`
		Merged bool `json:"merged"`
	} `json:"pull_request"`
	Ref        string `json:"ref"`
	RefType    string `json:"ref_type"`
	ReposAdded []struct {
		FullName string `json:"full_name"`
	} `json:"repositories_added"`
}

// ServeHTTP verifies the signature, records the delivery once (a redelivery
// with the same X-GitHub-Delivery is acknowledged and ignored) and, in the
// same transaction, applies installation changes and queues repo syncs. It
// answers without calling GitHub; workers do the syncing.
func (h *Webhook) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		httputil.WriteError(w, http.StatusRequestEntityTooLarge, "Could not read the body.")
		return
	}
	if !github.ValidWebhook(h.Secret, body, r.Header.Get("X-Hub-Signature-256")) {
		httputil.WriteError(w, http.StatusUnauthorized, "Bad signature.")
		return
	}
	name, delivery := r.Header.Get("X-GitHub-Event"), r.Header.Get("X-GitHub-Delivery")
	var ev event
	if name == "" || delivery == "" || len(delivery) > 100 || json.Unmarshal(body, &ev) != nil {
		httputil.WriteError(w, http.StatusBadRequest, "Malformed delivery.")
		return
	}
	ctx := r.Context()
	err = pgx.BeginFunc(ctx, h.Pool, func(tx pgx.Tx) error {
		var inst *int64
		if ev.Installation.ID > 0 {
			inst = &ev.Installation.ID
		}
		tag, err := tx.Exec(ctx,
			`INSERT INTO github_deliveries (id, event, action, installation_id, repo, payload)
			 VALUES ($1, $2, $3, $4, lower($5), $6) ON CONFLICT (id) DO NOTHING`,
			delivery, name, ev.Action, inst, ev.Repository.FullName, string(body))
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return nil // a redelivery
		}
		return h.apply(ctx, tx, name, ev)
	})
	if err != nil {
		slog.Error("ghsync: webhook", "event", name, "delivery", delivery, "error", err)
		httputil.WriteError(w, http.StatusInternalServerError, "Could not record the delivery.")
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func (h *Webhook) apply(ctx context.Context, tx pgx.Tx, name string, ev event) error {
	inst, repo := ev.Installation.ID, ev.Repository.FullName
	switch name {
	case "installation":
		return h.WS.InstallationEvent(ctx, tx, ev.Action, inst)
	case "installation_repositories":
		for _, r := range ev.ReposAdded {
			if err := touchAndQueue(ctx, tx, inst, r.FullName, []Resource{All}, 0); err != nil {
				return err
			}
		}
		return nil
	case "member", "repository":
		if repo != "" {
			return h.WS.InvalidateAccess(ctx, tx, repo)
		}
		return nil
	}
	if inst <= 0 || repo == "" {
		return nil
	}
	pr := 0
	if name == "pull_request" && slices.Contains(prPreviewActions, ev.Action) {
		pr = ev.PullRequest.Number
	}
	return touchAndQueue(ctx, tx, inst, repo, route(name, ev.Action, ev.PullRequest.Merged, ev.Ref, ev.RefType), pr)
}

// prPreviewActions are the pull_request actions that can change a PR's
// preview (contracts m5 §3.3).
var prPreviewActions = []string{"opened", "reopened", "synchronize", "closed", "labeled", "unlabeled", "edited",
	"ready_for_review", "converted_to_draft"}

// touchAndQueue records that repo had an event and queues its refreshes, in
// the projects of the workspaces linked to installation inst, and with pr >
// 0 a sync of that PR's preview.
func touchAndQueue(ctx context.Context, tx pgx.Tx, inst int64, repo string, res []Resource, pr int) error {
	tag, err := tx.Exec(ctx,
		`UPDATE repos r SET event_at = now() FROM projects p, workspaces w
		 WHERE r.project_id = p.id AND w.id = p.workspace_id AND w.github_installation_id = $1
		   AND lower(r.full_name) = lower($2)`, inst, repo)
	if err != nil || tag.RowsAffected() == 0 {
		return err // no project holds the repo: nothing to sync
	}
	for _, x := range res {
		if err := EnqueueRepo(ctx, tx, inst, repo, x); err != nil {
			return err
		}
	}
	if pr > 0 {
		return EnqueuePRPreview(ctx, tx, inst, repo, pr)
	}
	return nil
}

// route maps a webhook to the facts it can change. Only merged PRs are
// facts, so other PR activity (opened, synchronize) changes nothing;
// check_run is covered by its check_suite completing.
func route(name, action string, merged bool, ref, refType string) []Resource {
	switch name {
	case "pull_request":
		if merged && slices.Contains([]string{"closed", "edited", "labeled", "unlabeled"}, action) {
			return []Resource{Pulls}
		}
	case "push":
		if strings.HasPrefix(ref, "refs/tags/") {
			return []Resource{Tags}
		}
	case "create", "delete":
		if refType == "tag" {
			return []Resource{Tags}
		}
	case "release":
		return []Resource{Tags}
	case "issues":
		return []Resource{Issues}
	case "workflow_run", "check_suite":
		if action == "completed" {
			return []Resource{Runs}
		}
	}
	return nil
}
