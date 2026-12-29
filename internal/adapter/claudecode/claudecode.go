// Package claudecode decides what Claude Code needs on disk.
package claudecode

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/zoldecklabs/cooktuff/internal/config"
	"github.com/zoldecklabs/cooktuff/internal/generate"
)

const (
	// sharedSkills is where skills live. Codex reads this folder itself.
	sharedSkills = ".agents/skills"
	// claudeSkills is the only project folder Claude Code reads skills from.
	claudeSkills = ".claude/skills"
)

// Adapter is the Claude Code adapter.
type Adapter struct{}

// Name returns the harness id used in the config.
func (Adapter) Name() string { return config.HarnessClaudeCode }

// Outputs links Claude Code's skills folder to the shared one, so a skill is
// written once and every harness sees it. A project without shared skills
// needs nothing.
func (Adapter) Outputs(_ config.Config, root string) ([]generate.Output, error) {
	info, err := os.Stat(filepath.Join(root, filepath.FromSlash(sharedSkills)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("look for %s: %w", sharedSkills, err)
	}
	if !info.IsDir() {
		return nil, nil
	}

	target, err := filepath.Rel(filepath.Dir(claudeSkills), sharedSkills)
	if err != nil {
		return nil, fmt.Errorf("link %s: %w", claudeSkills, err)
	}
	return []generate.Output{generate.Symlink(claudeSkills, target)}, nil
}
