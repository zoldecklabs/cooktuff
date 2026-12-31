// Package codex decides what Codex needs on disk.
package codex

import (
	"github.com/zoldecklabs/cooktuff/internal/adapter/sessionhook"
	"github.com/zoldecklabs/cooktuff/internal/config"
	"github.com/zoldecklabs/cooktuff/internal/generate"
)

// hooksFile is the project file Codex reads hooks from.
const hooksFile = ".codex/hooks.json"

// Adapter is the Codex adapter.
type Adapter struct{}

// Name returns the harness id used in the config.
func (Adapter) Name() string { return config.HarnessCodex }

// Outputs registers the session-start hook. Codex reads skills from
// .agents/skills itself, so it needs no link.
func (Adapter) Outputs(config.Config, string) ([]generate.Output, error) {
	return []generate.Output{sessionhook.Output(hooksFile)}, nil
}

// Claims reports whether item is the hook entry this adapter generates.
func (Adapter) Claims(item generate.Item) bool {
	return sessionhook.Claims(item, hooksFile)
}

// Notes tells the user about the steps Codex adds. It reads .codex/hooks.json
// only in a project the user has trusted, and it does not run a new or
// changed hook until the user has reviewed it with /hooks.
func (Adapter) Notes(actions []generate.Action) []string {
	for _, a := range actions {
		if a.Path == hooksFile && a.Part == sessionhook.Part && (a.Op == generate.OpCreate || a.Op == generate.OpUpdate) {
			return []string{"codex: Codex skips the new hook until you trust this project and review the hook with /hooks in Codex"}
		}
	}
	return nil
}
