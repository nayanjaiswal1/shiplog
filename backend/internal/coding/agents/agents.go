// Package agents is the registry of coding agent CLIs, by provider name.
// The API (key checks) and the runner (turns, gateway) both take it from
// here, so adding a CLI is one package plus one line in All.
package agents

import (
	"github.com/nayanjaiswal1/shiplog/backend/internal/coding"
	"github.com/nayanjaiswal1/shiplog/backend/internal/coding/claude"
	"github.com/nayanjaiswal1/shiplog/backend/internal/coding/codex"
)

// All returns every coding agent with its provider's real API address.
func All() map[string]coding.Agent {
	return map[string]coding.Agent{claude.Name: claude.New(""), codex.Name: codex.New("")}
}
