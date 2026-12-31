// Package sessionhook builds the session-start hook that every harness
// adapter registers. Claude Code and Codex read the same JSON shape, each
// from its own file.
package sessionhook

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	"github.com/zoldecklabs/cooktuff/internal/generate"
)

// commandPrefix starts the command line of every hook cooktuff registers.
const commandPrefix = "cooktuff hook "

// entry is one group of the SessionStart array. It has no matcher, so it runs
// however the session starts, also after the context was compacted. The
// command is a bare program name: the file is shared with a team, so it must
// not hold one person's path. The harness stops the hook after timeout
// seconds, so a hung cooktuff does not hold a session.
const entry = `{"hooks":[{"type":"command","command":"` + commandPrefix + `session-start","timeout":10}]}`

// Part is where the entry goes in a hooks file, as a JSON Pointer. Sync names
// the part with it in its actions.
const Part = "/hooks/SessionStart/-"

var keys = []string{"hooks", "SessionStart"}

// Output returns the output that puts the session-start hook into the JSON
// file at path, next to the hooks the user has there.
func Output(path string) generate.Output {
	return generate.SharedJSON(path, generate.Element([]byte(entry), keys...))
}

// group is the shape of an entry cooktuff writes, with every field it has
// ever written. A field it never wrote makes the entry the user's.
type group struct {
	Hooks []struct {
		Type    string `json:"type"`
		Command string `json:"command"`
		Timeout *int   `json:"timeout"`
	} `json:"hooks"`
}

// Claims reports whether item is a session-start entry in the file at path
// that only runs cooktuff's own hook command.
func Claims(item generate.Item, path string) bool {
	if item.Kind != generate.KindSharedJSON || item.Path != path || !item.Element || !slices.Equal(item.Keys, keys) {
		return false
	}
	var g group
	decoder := json.NewDecoder(bytes.NewReader(item.Value))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&g); err != nil || len(g.Hooks) == 0 {
		return false
	}
	for _, h := range g.Hooks {
		if h.Type != "command" || !ownCommand(h.Command) {
			return false
		}
	}
	return true
}

// ownCommand reports whether a shell would run command as cooktuff's hook
// command and nothing else: the prefix, then only words and flags.
func ownCommand(command string) bool {
	rest, ok := strings.CutPrefix(command, commandPrefix)
	return ok && rest != "" && !strings.ContainsFunc(rest, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' && r != ' ' && r != '='
	})
}
