package tasks

import "time"

// Milestone 7: "Draft it for me" (spec §6.2 step 2). Contract:
// openspec/changes/m7/contracts.md §3.3. Change it there first.

// Draft limits.
const (
	// DraftTimeout bounds one draft request, model calls included; below the
	// API server's WriteTimeout (2 minutes).
	DraftTimeout = 100 * time.Second
	// DraftMaxOutput is the model's output budget per call (two calls at most).
	DraftMaxOutput = 8000
	// DraftMaxTree is how many repo paths the prompt lists at most.
	DraftMaxTree = 2000
	// DraftMaxFiles bounds the bytes of repo files quoted in the prompt.
	DraftMaxFiles = 96 * 1024
)

// DraftRequest is POST /api/projects/{slug}/preview-config/draft.
type DraftRequest struct {
	Repo  string `json:"repo"`   // owner/name, one of the project's repos
	Ref   string `json:"ref"`    // "" = the repo's default branch
	KeyID string `json:"key_id"` // an agent key the caller may use for this project
	Model string `json:"model"`  // "" = the key's first allowed model, else the agent's default (§3.3)
}

// DraftService is one service of a draft, for "What will run".
type DraftService struct {
	Name   string `json:"name"`
	Run    string `json:"run"`
	Port   int    `json:"port"`
	Public bool   `json:"public"`
}

// DraftSummary is the draft in plain words (spec §6.2 step 3); lists are
// never null.
type DraftSummary struct {
	Services []DraftService `json:"services"`
	Prepare  []string       `json:"prepare"` // prepare.run commands
	Data     []string       `json:"data"`    // "postgres 17", "redis 7", "minio"
	Secrets  []string       `json:"secrets"` // ${secrets.*} and prepare.secrets names, sorted, unique
	Checks   []string       `json:"checks"`  // check names
}

// Draft is a stored draft: the answer of POST …/draft (200) and of
// GET /api/projects/{slug}/preview-config/draft?repo=owner/name (404 when none).
type Draft struct {
	Repo      string       `json:"repo"`
	Ref       string       `json:"ref"`
	Commit    string       `json:"commit"`
	Body      string       `json:"body"` // the .shiplog/preview.yml text; passed config.Parse
	Agent     string       `json:"agent"`
	Model     string       `json:"model"`
	Summary   DraftSummary `json:"summary"`
	CreatedBy *UserRef     `json:"created_by"`
	CreatedAt time.Time    `json:"created_at"`
	// NewFileURL opens GitHub's "new file" page on Ref with the path and
	// body filled in, so the person commits it themselves:
	// <web>/<repo>/new/<ref>?filename=.shiplog/preview.yml&value=<body>,
	// "" when the URL would pass 8000 bytes (the page then offers Copy only).
	NewFileURL string `json:"new_file_url"`
}
