// Package sessionhook builds the session-start hook that every harness
// adapter registers. Claude Code and Codex read the same JSON shape, each
// from its own file.
package sessionhook

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"slices"

	"github.com/zoldecklabs/cooktuff/internal/generate"
)

// commands lists the command line of the hook, as this and every earlier
// version of cooktuff generated it. A version that changes the command line
// adds the new one and keeps the old ones, or sync would treat the entries of
// older versions as the user's.
var commands = []string{"cooktuff hook session-start"}

// timeout is how many seconds the harness gives the hook.
const timeout = "10"

// entry returns one group of the SessionStart array that runs command. It
// has no matcher, so it runs however the session starts, also after the
// context was compacted. The command is a bare program name: the file is
// shared with a team, so it must not hold one person's path. The harness
// stops the hook after timeout seconds, so a hung cooktuff does not hold a
// session.
func entry(command string) string {
	return `{"hooks":[{"type":"command","command":"` + command + `","timeout":` + timeout + `}]}`
}

// Part is where the entry goes in a hooks file, as a JSON Pointer. Sync names
// the part with it in its actions.
const Part = "/hooks/SessionStart/-"

var keys = []string{"hooks", "SessionStart"}

// Output returns the output that puts the session-start hook into the JSON
// file at path, next to the hooks the user has there.
func Output(path string) generate.Output {
	return generate.SharedJSON(path, generate.Element([]byte(entry(commands[len(commands)-1])), keys...))
}

// Claims reports whether item is a session-start entry in the file at path
// that is exactly what cooktuff generates: the same members with the same
// names and values, and nothing else. A harness may read an entry in another
// way than a lenient decoder does, for example take the first of two members
// whose names differ only by letter case, so an entry that merely holds
// cooktuff's command is not claimed.
func Claims(item generate.Item, path string) bool {
	if item.Kind != generate.KindSharedJSON || item.Path != path || !item.Element || !slices.Equal(item.Keys, keys) {
		return false
	}
	got, ok := parse(item.Value)
	if !ok {
		return false
	}
	for _, command := range commands {
		if want, _ := parse([]byte(entry(command))); reflect.DeepEqual(got, want) {
			return true
		}
	}
	return false
}

// parse reads one JSON value: an object as a map, an array as a slice, and a
// number as its text. It refuses what encoding/json accepts without a word:
// an object with two members of one name, and text after the value.
func parse(data []byte) (any, bool) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	value, err := parseValue(decoder)
	if err != nil {
		return nil, false
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, false
	}
	return value, true
}

var errDuplicate = errors.New("an object has two members of one name")

func parseValue(decoder *json.Decoder) (any, error) {
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	switch token {
	case json.Delim('{'):
		object := map[string]any{}
		for decoder.More() {
			name, err := decoder.Token()
			if err != nil {
				return nil, err
			}
			// The name of a member is always a string.
			key := name.(string)
			if _, twice := object[key]; twice {
				return nil, errDuplicate
			}
			if object[key], err = parseValue(decoder); err != nil {
				return nil, err
			}
		}
		_, err := decoder.Token()
		return object, err
	case json.Delim('['):
		array := []any{}
		for decoder.More() {
			element, err := parseValue(decoder)
			if err != nil {
				return nil, err
			}
			array = append(array, element)
		}
		_, err := decoder.Token()
		return array, err
	}
	return token, nil
}
