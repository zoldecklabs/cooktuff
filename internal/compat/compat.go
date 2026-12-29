// Package compat records which harness features cooktuff relies on and the
// first harness version that has each one. This table is the single source:
// review it when a harness ships a release, and keep, update, or remove
// entries.
package compat

import (
	"fmt"
	"regexp"
	"strconv"

	"github.com/zoldecklabs/cooktuff/internal/config"
)

// Feature is a harness feature that cooktuff relies on.
type Feature struct {
	// ID names the feature inside its harness.
	ID string
	// Description completes the sentence "this harness version supports ...".
	Description string
	// MinVersion is the first harness version with the feature, as x.y.z.
	// It is empty when no primary source confirmed a version.
	MinVersion string
	// Unverified is true when MinVersion could not be confirmed.
	Unverified bool
	// Source is where the minimum version, or the feature, is documented.
	Source string
}

// Harness is a harness and the features cooktuff relies on in it.
type Harness struct {
	// ID is the harness name used in the cooktuff config.
	ID       string
	Features []Feature
}

const (
	claudeChangelog = "https://github.com/anthropics/claude-code/blob/main/CHANGELOG.md"
	codexRelease    = "https://github.com/openai/codex/releases/tag/rust-v"
)

var matrix = []Harness{
	{
		ID: config.HarnessClaudeCode,
		Features: []Feature{
			{
				ID:          "agents_md",
				Description: "AGENTS.md as project instructions when there is no CLAUDE.md",
				MinVersion:  "2.1.277",
				Source:      claudeChangelog + "#21277",
			},
			{
				ID:          "skills",
				Description: "skills in .claude/skills",
				MinVersion:  "2.0.20",
				Source:      claudeChangelog + "#2020",
			},
			{
				ID:          "subagent_model",
				Description: "subagent definitions in .claude/agents with a model for each agent",
				MinVersion:  "1.0.64",
				Source:      claudeChangelog + "#1064",
			},
			{
				// The changelog dates effort for plugin agents (2.1.78) but
				// not for agents in .claude/agents.
				ID:          "subagent_effort",
				Description: "an effort level for each agent in .claude/agents",
				Unverified:  true,
				Source:      "https://code.claude.com/docs/en/sub-agents#supported-frontmatter-fields",
			},
			{
				ID:          "hooks",
				Description: "hooks in .claude/settings.json",
				MinVersion:  "1.0.38",
				Source:      claudeChangelog + "#1038",
			},
		},
	},
	{
		ID: config.HarnessCodex,
		Features: []Feature{
			{
				// Release notes mention AGENTS.md from 0.24.0, but as a
				// change to a feature that was already there.
				ID:          "agents_md",
				Description: "AGENTS.md as project instructions",
				Unverified:  true,
				Source:      "https://developers.openai.com/codex/guides/agents-md",
			},
			{
				ID:          "skills",
				Description: "skills in .agents/skills",
				MinVersion:  "0.94.0",
				Source:      codexRelease + "0.94.0",
			},
			{
				ID:          "subagents",
				Description: "subagent definitions in .codex/agents/*.toml",
				Unverified:  true,
				Source:      "https://developers.openai.com/codex/subagents",
			},
			{
				// Hooks were experimental from 0.114.0; 0.124.0 made them
				// stable and added config.toml next to hooks.json.
				ID:          "hooks",
				Description: "hooks in hooks.json or config.toml",
				MinVersion:  "0.124.0",
				Source:      codexRelease + "0.124.0",
			},
		},
	},
}

// Matrix returns every harness with the features cooktuff relies on.
func Matrix() []Harness {
	return matrix
}

// Features returns the features cooktuff relies on in a harness, or nil for
// a harness the matrix does not know.
func Features(harness string) []Feature {
	for _, h := range matrix {
		if h.ID == harness {
			return h.Features
		}
	}
	return nil
}

// Version is a harness version: major, minor, patch.
type Version [3]int

var versionPattern = regexp.MustCompile(`(\d+)\.(\d+)\.(\d+)`)

// ParseVersion finds the first x.y.z version in raw, which may carry other
// text, as in "2.1.358 (Claude Code)" or "codex-cli 0.149.1".
func ParseVersion(raw string) (Version, bool) {
	match := versionPattern.FindStringSubmatch(raw)
	if match == nil {
		return Version{}, false
	}
	var v Version
	for i := range v {
		n, err := strconv.Atoi(match[i+1])
		if err != nil {
			return Version{}, false
		}
		v[i] = n
	}
	return v, true
}

// Less reports whether v is older than other.
func (v Version) Less(other Version) bool {
	for i := range v {
		if v[i] != other[i] {
			return v[i] < other[i]
		}
	}
	return false
}

// String returns the version as x.y.z.
func (v Version) String() string {
	return fmt.Sprintf("%d.%d.%d", v[0], v[1], v[2])
}
