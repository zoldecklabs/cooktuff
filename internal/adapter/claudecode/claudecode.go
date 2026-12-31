// Package claudecode decides what Claude Code needs on disk.
package claudecode

import (
	"github.com/zoldecklabs/cooktuff/internal/adapter/sessionhook"
	"github.com/zoldecklabs/cooktuff/internal/config"
	"github.com/zoldecklabs/cooktuff/internal/generate"
)

const (
	// claudeSkills is the only project folder Claude Code reads skills from.
	claudeSkills = ".claude/skills"
	// skillsTarget leads from the folder that holds claudeSkills to
	// .agents/skills, where skills live. Codex reads that folder itself.
	skillsTarget = "../.agents/skills"
	// settings is the project file Claude Code shares with the user. It holds
	// their permissions and hooks next to the hook cooktuff adds.
	settings = ".claude/settings.json"
)

// Adapter is the Claude Code adapter.
type Adapter struct{}

// Name returns the harness id used in the config.
func (Adapter) Name() string { return config.HarnessClaudeCode }

// Outputs links Claude Code's skills folder to the shared one, so a skill is
// written once and every harness sees it, and registers the session-start
// hook. The link does not wait for the shared folder: the same sync may
// create it, and a link to a folder that is not there yet does no harm.
func (Adapter) Outputs(config.Config, string) ([]generate.Output, error) {
	return []generate.Output{
		generate.Symlink(claudeSkills, skillsTarget),
		sessionhook.Output(settings),
	}, nil
}

// Claims reports whether item is the skills link or the hook entry this
// adapter generates. Another link at that path, and everything else in the
// settings file, is the user's: sync never replaces or removes it, whatever
// the manifest says. The target reaches Claims with forward slashes. A
// version that links to another target must still claim this one.
func (Adapter) Claims(item generate.Item) bool {
	if item.Kind == generate.KindSymlink {
		return item.Path == claudeSkills && item.Target == skillsTarget
	}
	return sessionhook.Claims(item, settings)
}
