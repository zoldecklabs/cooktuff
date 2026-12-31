package generate_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/zoldecklabs/cooktuff/internal/generate"
)

const settings = ".claude/settings.json"

func member(value string, keys ...string) generate.Part {
	return generate.Member([]byte(value), keys...)
}

func element(value string, keys ...string) generate.Part {
	return generate.Element([]byte(value), keys...)
}

func shared(parts ...generate.Part) generate.Output {
	return generate.SharedJSON(settings, parts...)
}

// pretty returns compact JSON in the form the engine writes: two spaces per
// level and a final newline. json.Indent keeps every token as written.
func pretty(t *testing.T, compact string) string {
	t.Helper()
	var buf bytes.Buffer
	if err := json.Indent(&buf, []byte(compact), "", "  "); err != nil {
		t.Fatalf("test JSON %s: %v", compact, err)
	}
	return buf.String() + "\n"
}

// trackedParts returns the parts recorded in the manifest as
// "<file> <kind> <pointer>", sorted.
func trackedParts(t *testing.T, root string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(manifestPath)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Shared map[string][]struct {
			Kind string   `json:"kind"`
			Path []string `json:"path"`
			Hash string   `json:"hash"`
		} `json:"shared"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("manifest is not valid JSON: %v", err)
	}
	var got []string
	for file, parts := range m.Shared {
		for _, p := range parts {
			if !strings.HasPrefix(p.Hash, "sha256:") {
				t.Errorf("manifest part %v has hash %q", p.Path, p.Hash)
			}
			got = append(got, file+" "+p.Kind+" /"+strings.Join(p.Path, "/"))
		}
	}
	slices.Sort(got)
	return got
}

func part(pointer string, op generate.Op, reason string) generate.Action {
	return generate.Action{Path: settings, Part: pointer, Op: op, Reason: reason}
}

const (
	reasonForeign  = "exists and was not created by cooktuff"
	reasonEdited   = "changed since the last sync"
	reasonOrphaned = "changed since the last sync; left in place and no longer tracked"
	reasonGone     = "changed or removed since the last sync; no longer tracked"
	reasonMissing  = "changed or removed since the last sync"
	reasonExisted  = "existed before cooktuff; left in place and no longer tracked"
	reasonNoClaim  = "no adapter claims it; left in place and no longer tracked"

	userHook  = `{"matcher":"Edit","hooks":[{"type":"command","command":"mine"}]}`
	ourHook   = `{"matcher":"Bash","hooks":[{"type":"command","command":"cooktuff hook pre-tool-use"}]}`
	ourHookV2 = `{"matcher":"Bash","hooks":[{"type":"command","command":"cooktuff hook v2"}]}`
)

func TestSyncSharedJSON(t *testing.T) {
	const absent = "absent"
	raw := func(s string) func(*testing.T) string { return func(*testing.T) string { return s } }
	compact := func(s string) func(*testing.T) string {
		return func(t *testing.T) string { return pretty(t, s) }
	}

	tests := []struct {
		name string
		// before is the file before the first sync; empty means no file.
		before string
		// first is synced before the case to record ownership.
		first []generate.Part
		// edit replaces the file between the first sync and the one under test.
		edit string
		// parts are the desired parts of the sync under test.
		parts       []generate.Part
		want        []generate.Action
		wantFile    func(*testing.T) string
		wantTracked []string
	}{
		// Object members.
		{
			name:        "absent file is created with only the parts and their parents",
			parts:       []generate.Part{member(`true`, "a", "b")},
			want:        []generate.Action{part("/a/b", generate.OpCreate, "")},
			wantFile:    compact(`{"a":{"b":true}}`),
			wantTracked: []string{settings + " member /a/b"},
		},
		{
			name:        "empty object gets the member",
			before:      `{}`,
			parts:       []generate.Part{member(`"x"`, "a")},
			want:        []generate.Action{part("/a", generate.OpCreate, "")},
			wantFile:    compact(`{"a":"x"}`),
			wantTracked: []string{settings + " member /a"},
		},
		{
			name:        "absent member is added after the user's members, which keep their order",
			before:      `{"z":1,"a":{"keep":[1,2]},"m":null}`,
			parts:       []generate.Part{member(`{"k":1}`, "a", "ours")},
			want:        []generate.Action{part("/a/ours", generate.OpCreate, "")},
			wantFile:    compact(`{"z":1,"a":{"keep":[1,2],"ours":{"k":1}},"m":null}`),
			wantTracked: []string{settings + " member /a/ours"},
		},
		{
			name:        "own member with the desired value is unchanged, also after the user reformats the file",
			before:      `{"user":1}`,
			first:       []generate.Part{member(`{"a":1,"b":[1,2]}`, "ours")},
			edit:        "{\"ours\":\t{ \"b\" : [1,\n2], \"a\":1 },\r\n\"user\":1}",
			parts:       []generate.Part{member(`{"a":1,"b":[1,2]}`, "ours")},
			want:        []generate.Action{part("/ours", generate.OpUnchanged, "")},
			wantFile:    raw("{\"ours\":\t{ \"b\" : [1,\n2], \"a\":1 },\r\n\"user\":1}"),
			wantTracked: []string{settings + " member /ours"},
		},
		{
			name:        "own member with a different desired value is updated in place",
			before:      `{"a":1,"z":2}`,
			first:       []generate.Part{member(`"one"`, "m")},
			edit:        `{"a":1,"m":"one","z":2}`,
			parts:       []generate.Part{member(`"two"`, "m")},
			want:        []generate.Action{part("/m", generate.OpUpdate, "")},
			wantFile:    compact(`{"a":1,"m":"two","z":2}`),
			wantTracked: []string{settings + " member /m"},
		},
		{
			name:        "member edited by the user is a conflict and is not touched",
			first:       []generate.Part{member(`"one"`, "m")},
			edit:        `{"m":"mine"}`,
			parts:       []generate.Part{member(`"two"`, "m")},
			want:        []generate.Action{part("/m", generate.OpConflict, reasonEdited)},
			wantFile:    raw(`{"m":"mine"}`),
			wantTracked: []string{settings + " member /m"},
		},
		{
			name:        "member edited to the desired value is adopted again",
			first:       []generate.Part{member(`"one"`, "m")},
			edit:        `{"m":"two"}`,
			parts:       []generate.Part{member(`"two"`, "m")},
			want:        []generate.Action{part("/m", generate.OpAdopt, "")},
			wantFile:    raw(`{"m":"two"}`),
			wantTracked: []string{settings + " member /m"},
		},
		{
			name:        "member deleted by the user is created again",
			first:       []generate.Part{member(`"one"`, "m")},
			edit:        `{"user":1}`,
			parts:       []generate.Part{member(`"one"`, "m")},
			want:        []generate.Action{part("/m", generate.OpCreate, "")},
			wantFile:    compact(`{"user":1,"m":"one"}`),
			wantTracked: []string{settings + " member /m"},
		},
		{
			name:        "foreign member equal to the desired value is adopted",
			before:      `{ "m": {"b":2, "a":1} }`,
			parts:       []generate.Part{member(`{"a":1,"b":2}`, "m")},
			want:        []generate.Action{part("/m", generate.OpAdopt, "")},
			wantFile:    raw(`{ "m": {"b":2, "a":1} }`),
			wantTracked: []string{settings + " member /m"},
		},
		{
			name:     "foreign member that differs is a conflict and is not touched",
			before:   `{"m":"mine"}`,
			parts:    []generate.Part{member(`"one"`, "m")},
			want:     []generate.Action{part("/m", generate.OpConflict, reasonForeign)},
			wantFile: raw(`{"m":"mine"}`),
		},
		{
			name:     "member no longer desired is removed when untouched; the parent and the file stay",
			first:    []generate.Part{member(`"one"`, "a", "m")},
			want:     []generate.Action{part("/a/m", generate.OpDelete, "")},
			wantFile: compact(`{"a":{}}`),
		},
		{
			name:     "member no longer desired but edited is kept and no longer tracked",
			first:    []generate.Part{member(`"one"`, "m")},
			edit:     `{"m":"mine"}`,
			want:     []generate.Action{part("/m", generate.OpConflict, reasonOrphaned)},
			wantFile: raw(`{"m":"mine"}`),
		},
		{
			name:     "member no longer desired and already gone is dropped from the manifest",
			first:    []generate.Part{member(`"one"`, "m")},
			edit:     `{"user":1}`,
			wantFile: raw(`{"user":1}`),
		},
		{
			name:     "member whose path runs through a string is a conflict",
			before:   `{"a":"text"}`,
			parts:    []generate.Part{member(`1`, "a", "b", "c")},
			want:     []generate.Action{part("/a/b/c", generate.OpConflict, "a value on the way is not an object")},
			wantFile: raw(`{"a":"text"}`),
		},
		{
			name:        "one blocked part does not stop the other parts",
			before:      `{"a":[]}`,
			parts:       []generate.Part{member(`1`, "a", "b"), member(`2`, "c")},
			want:        []generate.Action{part("/a/b", generate.OpConflict, "a value on the way is not an object"), part("/c", generate.OpCreate, "")},
			wantFile:    compact(`{"a":[],"c":2}`),
			wantTracked: []string{settings + " member /c"},
		},
		{
			name:        "member names are compared exactly, so another letter case is another member",
			before:      `{"Hooks":"mine"}`,
			parts:       []generate.Part{member(`1`, "hooks")},
			want:        []generate.Action{part("/hooks", generate.OpCreate, "")},
			wantFile:    compact(`{"Hooks":"mine","hooks":1}`),
			wantTracked: []string{settings + " member /hooks"},
		},

		// Array elements.
		{
			name:        "absent array is created with the element",
			before:      `{"user":1}`,
			parts:       []generate.Part{element(ourHook, "hooks", "PreToolUse")},
			want:        []generate.Action{part("/hooks/PreToolUse/-", generate.OpCreate, "")},
			wantFile:    compact(`{"user":1,"hooks":{"PreToolUse":[` + ourHook + `]}}`),
			wantTracked: []string{settings + " element /hooks/PreToolUse"},
		},
		{
			name:        "absent element is appended after the user's elements",
			before:      `{"hooks":{"PreToolUse":[` + userHook + `]},"permissions":{"allow":["Bash(ls:*)"]}}`,
			parts:       []generate.Part{element(ourHook, "hooks", "PreToolUse")},
			want:        []generate.Action{part("/hooks/PreToolUse/-", generate.OpCreate, "")},
			wantFile:    compact(`{"hooks":{"PreToolUse":[` + userHook + `,` + ourHook + `]},"permissions":{"allow":["Bash(ls:*)"]}}`),
			wantTracked: []string{settings + " element /hooks/PreToolUse"},
		},
		{
			name:        "foreign element equal to the desired one is adopted",
			before:      `{"list":[1, {"b":2,"a":1}, 3]}`,
			parts:       []generate.Part{element(`{"a":1,"b":2}`, "list")},
			want:        []generate.Action{part("/list/-", generate.OpAdopt, "")},
			wantFile:    raw(`{"list":[1, {"b":2,"a":1}, 3]}`),
			wantTracked: []string{settings + " element /list"},
		},
		{
			name:        "own element is unchanged, also after the user moves and reformats it",
			before:      `{"list":[1]}`,
			first:       []generate.Part{element(`{"a":1,"b":2}`, "list")},
			edit:        `{"list":[{ "b":2, "a":1 }, 1]}`,
			parts:       []generate.Part{element(`{"a":1,"b":2}`, "list")},
			want:        []generate.Action{part("/list/-", generate.OpUnchanged, "")},
			wantFile:    raw(`{"list":[{ "b":2, "a":1 }, 1]}`),
			wantTracked: []string{settings + " element /list"},
		},
		{
			name:     "element no longer desired is removed and the user's elements stay",
			before:   `{"list":["u1"]}`,
			first:    []generate.Part{element(`"ours"`, "list")},
			edit:     `{"list":["u1","ours","u2"]}`,
			want:     []generate.Action{part("/list/-", generate.OpDelete, "")},
			wantFile: compact(`{"list":["u1","u2"]}`),
		},
		{
			name:     "of several equal elements the last is removed, so the user's order stays",
			first:    []generate.Part{element(`"X"`, "list")},
			edit:     `{"list":["X","Y","X"]}`,
			want:     []generate.Action{part("/list/-", generate.OpDelete, "")},
			wantFile: compact(`{"list":["X","Y"]}`),
		},
		{
			name:     "last element removed leaves an empty array",
			first:    []generate.Part{element(`"ours"`, "list")},
			want:     []generate.Action{part("/list/-", generate.OpDelete, "")},
			wantFile: compact(`{"list":[]}`),
		},
		{
			name:     "element no longer desired but changed by the user is kept and no longer tracked",
			first:    []generate.Part{element(`"ours"`, "list")},
			edit:     `{"list":["ours, edited"]}`,
			want:     []generate.Action{part("/list/-", generate.OpConflict, reasonGone)},
			wantFile: raw(`{"list":["ours, edited"]}`),
		},
		{
			name:     "element no longer desired whose array is gone is no longer tracked",
			first:    []generate.Part{element(`"ours"`, "list")},
			edit:     `{"list":"text"}`,
			want:     []generate.Action{part("/list/-", generate.OpConflict, reasonGone)},
			wantFile: raw(`{"list":"text"}`),
		},
		{
			name:        "new version of a tracked element replaces it at the same position",
			before:      `{"hooks":{"PreToolUse":[` + userHook + `]}}`,
			first:       []generate.Part{element(ourHook, "hooks", "PreToolUse")},
			edit:        `{"hooks":{"PreToolUse":[` + ourHook + `,` + userHook + `]}}`,
			parts:       []generate.Part{element(ourHookV2, "hooks", "PreToolUse")},
			want:        []generate.Action{part("/hooks/PreToolUse/-", generate.OpUpdate, "")},
			wantFile:    compact(`{"hooks":{"PreToolUse":[` + ourHookV2 + `,` + userHook + `]}}`),
			wantTracked: []string{settings + " element /hooks/PreToolUse"},
		},
		{
			name:        "desired element removed by the user is a conflict and is not put back",
			first:       []generate.Part{element(`"ours"`, "list")},
			edit:        `{"list":["u"]}`,
			parts:       []generate.Part{element(`"ours"`, "list")},
			want:        []generate.Action{part("/list/-", generate.OpConflict, reasonMissing)},
			wantFile:    raw(`{"list":["u"]}`),
			wantTracked: []string{settings + " element /list"},
		},
		{
			name:        "desired element edited by the user is a conflict and gets no copy next to it",
			first:       []generate.Part{element(`{"cmd":"x"}`, "list")},
			edit:        `{"list":[{"cmd":"x","disabled":true}]}`,
			parts:       []generate.Part{element(`{"cmd":"x"}`, "list")},
			want:        []generate.Action{part("/list/-", generate.OpConflict, reasonMissing)},
			wantFile:    raw(`{"list":[{"cmd":"x","disabled":true}]}`),
			wantTracked: []string{settings + " element /list"},
		},
		{
			name:        "desired element whose array the user removed is a conflict",
			first:       []generate.Part{element(`"ours"`, "list")},
			edit:        `{"user":1}`,
			parts:       []generate.Part{element(`"ours"`, "list")},
			want:        []generate.Action{part("/list/-", generate.OpConflict, reasonMissing)},
			wantFile:    raw(`{"user":1}`),
			wantTracked: []string{settings + " element /list"},
		},
		{
			name:        "new element is still added while another one is in conflict",
			first:       []generate.Part{element(`"ours"`, "list")},
			edit:        `{"list":["ours, edited"]}`,
			parts:       []generate.Part{element(`"ours"`, "list"), element(`"more"`, "list")},
			want:        []generate.Action{part("/list/-", generate.OpConflict, reasonMissing), part("/list/-", generate.OpCreate, "")},
			wantFile:    compact(`{"list":["ours, edited","more"]}`),
			wantTracked: []string{settings + " element /list", settings + " element /list"},
		},
		{
			name:     "element whose path ends at an object is a conflict",
			before:   `{"hooks":{"PreToolUse":{}}}`,
			parts:    []generate.Part{element(ourHook, "hooks", "PreToolUse")},
			want:     []generate.Action{part("/hooks/PreToolUse/-", generate.OpConflict, "is not an array")},
			wantFile: raw(`{"hooks":{"PreToolUse":{}}}`),
		},
		{
			name:     "element whose path runs through an array is a conflict",
			before:   `{"hooks":[]}`,
			parts:    []generate.Part{element(ourHook, "hooks", "PreToolUse")},
			want:     []generate.Action{part("/hooks/PreToolUse/-", generate.OpConflict, "a value on the way is not an object")},
			wantFile: raw(`{"hooks":[]}`),
		},
		{
			name:   "members and elements together, in the order given",
			before: `{"user":1}`,
			parts:  []generate.Part{element(`"e1"`, "z", "list"), member(`1`, "a"), element(`"e2"`, "z", "list")},
			want: []generate.Action{
				part("/a", generate.OpCreate, ""),
				part("/z/list/-", generate.OpCreate, ""),
				part("/z/list/-", generate.OpCreate, ""),
			},
			wantFile:    compact(`{"user":1,"z":{"list":["e1","e2"]},"a":1}`),
			wantTracked: []string{settings + " element /z/list", settings + " element /z/list", settings + " member /a"},
		},
		{
			name:     "output without parts and without history creates no file",
			wantFile: raw(absent),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			if tt.before != "" {
				write(t, root, settings, tt.before)
			}
			if tt.first != nil {
				mustSync(t, root, []generate.Output{shared(tt.first...)})
			}
			if tt.edit != "" {
				write(t, root, settings, tt.edit)
			}
			outputs := []generate.Output{shared(tt.parts...)}

			predicted, err := generate.Sync(root, outputs, claimAll, true)
			if err != nil {
				t.Fatalf("dry run: %v", err)
			}
			got := mustSync(t, root, outputs)

			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("actions = %+v, want %+v", got, tt.want)
			}
			if !reflect.DeepEqual(predicted, got) {
				t.Errorf("dry run predicted %+v, the real run did %+v", predicted, got)
			}
			wantDisk := "file:" + tt.wantFile(t)
			if tt.wantFile(t) == absent {
				wantDisk = absent
			}
			if got := disk(t, root, settings); got != wantDisk {
				t.Errorf("file = %q, want %q", got, wantDisk)
			}
			if got := trackedParts(t, root); !slices.Equal(got, tt.wantTracked) {
				t.Errorf("manifest parts = %v, want %v", got, tt.wantTracked)
			}
		})
	}
}

func TestSyncSharedJSONWritesTwoSpaceIndentAndFinalNewline(t *testing.T) {
	root := t.TempDir()
	write(t, root, settings, "{\"user\":\t[1,{}],\r\n\"empty\":[]}")

	mustSync(t, root, []generate.Output{shared(member(`{"b":[true,null]}`, "a"))})

	want := `{
  "user": [
    1,
    {}
  ],
  "empty": [],
  "a": {
    "b": [
      true,
      null
    ]
  }
}
`
	if got := disk(t, root, settings); got != "file:"+want {
		t.Errorf("file = %q, want %q", got, "file:"+want)
	}
}

func TestSyncSharedJSONKeepsNumbersAndStringsAsWritten(t *testing.T) {
	// Every token here changes if it goes through float64 or a string decoder.
	const user = `{"int":1,"float":1.0,"big":12345678901234567890,"huge":1e400,"zero":-0,"exp":1E+2,` +
		`"precise":0.1000000000000000055511151231257827,"esc":"\u00e9\/\u003c","raw":"é<>&","pair":"\ud83d\ude00","k\u0065y":"\t"}`
	root := t.TempDir()
	write(t, root, settings, user)

	mustSync(t, root, []generate.Output{shared(member(`{"n":1.50,"s":"\u00e9"}`, "ours"))})

	want := pretty(t, strings.TrimSuffix(user, "}")+`,"ours":{"n":1.50,"s":"\u00e9"}}`)
	if got := disk(t, root, settings); got != "file:"+want {
		t.Errorf("file = %q, want %q", got, "file:"+want)
	}
	// The same tokens survive the removal.
	mustSync(t, root, []generate.Output{shared()})
	if got := disk(t, root, settings); got != "file:"+pretty(t, user) {
		t.Errorf("after removal file = %q, want %q", got, "file:"+pretty(t, user))
	}
}

func TestSyncSharedJSONValueIdentity(t *testing.T) {
	tests := []struct {
		name string
		edit string
		want generate.Op
	}{
		{name: "member order", edit: `{"m":{"b":"x","a":[1,{"d":null,"c":true}]}}`, want: generate.OpUnchanged},
		{name: "whitespace", edit: "{\n\t\"m\" : { \"a\" : [ 1 , { \"c\" : true , \"d\" : null } ] , \"b\" : \"x\" }\n}\n", want: generate.OpUnchanged},
		{name: "string escapes", edit: `{"m":{"\u0061":[1,{"c":true,"d":null}],"b":"\u0078"}}`, want: generate.OpUnchanged},
		{name: "element order is a change", edit: `{"m":{"a":[{"c":true,"d":null},1],"b":"x"}}`, want: generate.OpConflict},
		{name: "number spelling is a change", edit: `{"m":{"a":[1.0,{"c":true,"d":null}],"b":"x"}}`, want: generate.OpConflict},
		{name: "string content is a change", edit: `{"m":{"a":[1,{"c":true,"d":null}],"b":"X"}}`, want: generate.OpConflict},
		{name: "type is a change", edit: `{"m":{"a":[1,{"c":true,"d":null}],"b":["x"]}}`, want: generate.OpConflict},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			outputs := []generate.Output{shared(member(`{"a":[1,{"c":true,"d":null}],"b":"x"}`, "m"))}
			mustSync(t, root, outputs)
			write(t, root, settings, tt.edit)

			got := mustSync(t, root, outputs)

			if len(got) != 1 || got[0].Op != tt.want {
				t.Errorf("actions = %+v, want one %s", got, tt.want)
			}
			if got := disk(t, root, settings); got != "file:"+tt.edit {
				t.Errorf("file = %q, want it untouched", got)
			}
		})
	}
}

func TestSyncSharedJSONRefusesFile(t *testing.T) {
	deep := strings.Repeat(`{"a":`, 65) + "1" + strings.Repeat("}", 65)
	veryDeep := strings.Repeat("[", 3_000_000)
	large := `{"pad":"` + strings.Repeat("x", 4<<20) + `"}`

	tests := []struct {
		name string
		// prepare puts something at the settings path.
		prepare func(t *testing.T, root string)
		reason  string
	}{
		{name: "not JSON", prepare: content("not json"), reason: "is not valid JSON"},
		{name: "empty file", prepare: content(""), reason: "is not valid JSON"},
		{name: "truncated", prepare: content(`{"a":`), reason: "is not valid JSON"},
		{name: "comment", prepare: content("{\n// mine\n\"a\":1}"), reason: "is not valid JSON"},
		{name: "trailing comma", prepare: content(`{"a":1,}`), reason: "is not valid JSON"},
		{name: "two documents", prepare: content(`{"a":1}{"b":2}`), reason: "is not valid JSON"},
		{name: "byte order mark", prepare: content("\ufeff{}"), reason: "is not valid JSON"},
		{name: "invalid UTF-8", prepare: content("{\"a\":\"\xff\"}"), reason: "is not valid JSON"},
		{name: "lone surrogate", prepare: content(`{"a":"\ud800"}`), reason: "is not valid JSON"},
		{name: "array root", prepare: content(`[1]`), reason: "is not a JSON object"},
		{name: "string root", prepare: content(`"hooks"`), reason: "is not a JSON object"},
		{name: "null root", prepare: content(`null`), reason: "is not a JSON object"},
		{name: "duplicate member", prepare: content(`{"hooks":{"x":1},"hooks":{"y":2}}`), reason: "has a member name twice"},
		{name: "duplicate member spelled with an escape", prepare: content(`{"u":{"hooks":1,"h\u006foks":2}}`), reason: "has a member name twice"},
		{name: "nested too deep", prepare: content(deep), reason: "is nested deeper than 64 levels"},
		{name: "nested far too deep", prepare: content(veryDeep), reason: "is nested deeper than 64 levels"},
		{name: "too large", prepare: content(large), reason: "is larger than 4 MiB"},
		{
			name:    "folder",
			prepare: func(t *testing.T, root string) { write(t, root, settings+"/mine.md", "mine") },
			reason:  "is not a regular file",
		},
		{
			name: "symlink to a file in the project",
			prepare: func(t *testing.T, root string) {
				write(t, root, "real.json", `{}`)
				link(t, root, settings, "../real.json")
			},
			reason: "is not a regular file",
		},
		{
			name: "symlinked parent folder",
			prepare: func(t *testing.T, root string) {
				write(t, root, "real/settings.json", `{}`)
				link(t, root, ".claude", "real")
			},
			reason: "a parent path is a symlink",
		},
		{
			name:    "file where the parent folder is needed",
			prepare: func(t *testing.T, root string) { write(t, root, ".claude", "mine") },
			reason:  "a parent path is not a folder",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			tt.prepare(t, root)
			before := snapshot(t, root)
			outputs := []generate.Output{shared(member(`1`, "a"), element(`1`, "list"))}
			want := []generate.Action{part("", generate.OpConflict, tt.reason)}

			for _, dryRun := range []bool{true, false} {
				got, err := generate.Sync(root, outputs, claimAll, dryRun)
				if err != nil {
					t.Fatalf("Sync(dryRun=%v): %v", dryRun, err)
				}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("dryRun=%v: actions = %+v, want %+v", dryRun, got, want)
				}
			}

			if after := snapshot(t, root); !reflect.DeepEqual(after, before) {
				t.Error("disk changed")
			}
		})
	}
}

func content(s string) func(*testing.T, string) {
	return func(t *testing.T, root string) { write(t, root, settings, s) }
}

func TestSyncSharedJSONKeepsOwnershipWhileFileIsBroken(t *testing.T) {
	root := t.TempDir()
	mustSync(t, root, []generate.Output{shared(member(`1`, "a"), element(`"e"`, "list"))})
	write(t, root, settings, `{"a":1,"list":["e"],`)
	manifest := disk(t, root, manifestPath)

	got := mustSync(t, root, []generate.Output{shared()})

	want := []generate.Action{part("", generate.OpConflict, "is not valid JSON")}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("actions = %+v, want %+v", got, want)
	}
	if got := disk(t, root, manifestPath); got != manifest {
		t.Errorf("manifest changed to %s", got)
	}
	// Once the user repairs the file, the parts are still known and removed.
	write(t, root, settings, `{"a":1,"list":["e"],"user":true}`)
	mustSync(t, root, []generate.Output{shared()})
	if got, want := disk(t, root, settings), "file:"+pretty(t, `{"list":[],"user":true}`); got != want {
		t.Errorf("file = %q, want %q", got, want)
	}
}

func TestSyncSharedJSONStopsTrackingReplacedFile(t *testing.T) {
	root := t.TempDir()
	mustSync(t, root, []generate.Output{shared(member(`1`, "a"))})
	// The user moves the file away and links to it.
	if err := os.Rename(filepath.Join(root, filepath.FromSlash(settings)), filepath.Join(root, "moved.json")); err != nil {
		t.Fatal(err)
	}
	link(t, root, settings, "../moved.json")
	moved := disk(t, root, "moved.json")

	got := mustSync(t, root, []generate.Output{shared()})

	if want := []generate.Action{part("", generate.OpConflict, "is not a regular file")}; !reflect.DeepEqual(got, want) {
		t.Errorf("actions = %+v, want %+v", got, want)
	}
	if got := trackedParts(t, root); len(got) != 0 {
		t.Errorf("manifest parts = %v, want none", got)
	}
	if got := mustSync(t, root, []generate.Output{shared()}); len(got) != 0 {
		t.Errorf("second run actions = %+v, want none", got)
	}
	if got := disk(t, root, "moved.json"); got != moved {
		t.Errorf("moved file = %q, want it untouched", got)
	}
}

func TestSyncSharedJSONAcceptsFileAtTheLimits(t *testing.T) {
	root := t.TempDir()
	// Exactly 64 levels of objects.
	deep := strings.Repeat(`{"a":`, 63) + "{}" + strings.Repeat("}", 63)
	write(t, root, settings, deep)

	got := mustSync(t, root, []generate.Output{shared(member(`1`, "ours"))})

	if want := []generate.Action{part("/ours", generate.OpCreate, "")}; !reflect.DeepEqual(got, want) {
		t.Errorf("actions = %+v, want %+v", got, want)
	}
}

func TestSyncSharedJSONRefusesToGrowFilePastTheLimit(t *testing.T) {
	root := t.TempDir()
	user := `{"pad":"` + strings.Repeat("x", 4<<20-20) + `"}`
	write(t, root, settings, user)

	got := mustSync(t, root, []generate.Output{shared(member(`"`+strings.Repeat("y", 100)+`"`, "ours"))})

	if want := []generate.Action{part("", generate.OpConflict, "would grow larger than 4 MiB")}; !reflect.DeepEqual(got, want) {
		t.Errorf("actions = %+v, want %+v", got, want)
	}
	if got := disk(t, root, settings); got != "file:"+user {
		t.Error("file changed")
	}
}

func TestSyncSharedJSONHookLifecycle(t *testing.T) {
	root := t.TempDir()
	user := `{"permissions":{"allow":["Bash(ls:*)"]},"hooks":{"PreToolUse":[` + userHook + `],"Stop":[]},"model":"opus"}`
	write(t, root, settings, user)
	hook := element(ourHook, "hooks", "PreToolUse")

	mustSync(t, root, []generate.Output{shared(hook)})

	want := pretty(t, `{"permissions":{"allow":["Bash(ls:*)"]},"hooks":{"PreToolUse":[`+userHook+`,`+ourHook+`],"Stop":[]},"model":"opus"}`)
	if got := disk(t, root, settings); got != "file:"+want {
		t.Fatalf("after adding: file = %q, want %q", got, "file:"+want)
	}

	// The user adds a hook of their own after ours, then cooktuff drops its hook.
	const later = `{"matcher":"Write","hooks":[{"type":"command","command":"later"}]}`
	write(t, root, settings, `{"permissions":{"allow":["Bash(ls:*)"]},"hooks":{"PreToolUse":[`+userHook+`,`+ourHook+`,`+later+`],"Stop":[]},"model":"opus"}`)
	got := mustSync(t, root, []generate.Output{shared()})

	if want := []generate.Action{part("/hooks/PreToolUse/-", generate.OpDelete, "")}; !reflect.DeepEqual(got, want) {
		t.Errorf("actions = %+v, want %+v", got, want)
	}
	want = pretty(t, `{"permissions":{"allow":["Bash(ls:*)"]},"hooks":{"PreToolUse":[`+userHook+`,`+later+`],"Stop":[]},"model":"opus"}`)
	if got := disk(t, root, settings); got != "file:"+want {
		t.Errorf("after removing: file = %q, want %q", got, "file:"+want)
	}
	if got := trackedParts(t, root); len(got) != 0 {
		t.Errorf("manifest parts = %v, want none", got)
	}
}

func TestSyncSharedJSONIsIdempotent(t *testing.T) {
	root := t.TempDir()
	write(t, root, settings, `{"user":1}`)
	outputs := []generate.Output{
		shared(element(ourHook, "hooks", "PreToolUse"), member(`true`, "flag")),
		file("a.md", "one"),
	}
	mustSync(t, root, outputs)
	paths := []string{filepath.Join(root, filepath.FromSlash(manifestPath)), filepath.Join(root, filepath.FromSlash(settings))}
	infos := map[string]fs.FileInfo{}
	contents := map[string]string{}
	for _, p := range paths {
		info, err := os.Lstat(p)
		if err != nil {
			t.Fatal(err)
		}
		infos[p] = info
		contents[p] = disk(t, p, "")
	}

	for range 2 {
		got := mustSync(t, root, outputs)

		want := []generate.Action{
			part("/flag", generate.OpUnchanged, ""),
			part("/hooks/PreToolUse/-", generate.OpUnchanged, ""),
			{Path: "a.md", Op: generate.OpUnchanged},
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("actions = %+v, want %+v", got, want)
		}
		for _, p := range paths {
			info, err := os.Lstat(p)
			if err != nil {
				t.Fatal(err)
			}
			if !os.SameFile(infos[p], info) || !info.ModTime().Equal(infos[p].ModTime()) {
				t.Errorf("%s was rewritten", p)
			}
			if got := disk(t, p, ""); got != contents[p] {
				t.Errorf("%s changed to %q", p, got)
			}
		}
	}
}

func TestSyncSharedJSONDryRunChangesNothing(t *testing.T) {
	root := t.TempDir()
	mustSync(t, root, []generate.Output{shared(member(`1`, "update"), member(`1`, "delete"), element(`"old"`, "list"), member(`1`, "edited"))})
	write(t, root, settings, `{"update":1,"delete":1,"list":["old"],"edited":2,"adopt":true,"foreign":"mine"}`)
	outputs := []generate.Output{shared(
		member(`2`, "update"), member(`true`, "adopt"), member(`1`, "foreign"), member(`3`, "edited"),
		member(`1`, "create", "deep"), element(`"new"`, "list"), element(`"more"`, "list"),
	)}
	before := snapshot(t, root)

	got, err := generate.Sync(root, outputs, claimAll, true)
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}

	if after := snapshot(t, root); !reflect.DeepEqual(after, before) {
		t.Errorf("disk changed: %v, was %v", after, before)
	}
	want := []generate.Action{
		part("/adopt", generate.OpAdopt, ""),
		part("/create/deep", generate.OpCreate, ""),
		part("/delete", generate.OpDelete, ""),
		part("/edited", generate.OpConflict, reasonEdited),
		part("/foreign", generate.OpConflict, reasonForeign),
		part("/list/-", generate.OpUpdate, ""),
		part("/list/-", generate.OpCreate, ""),
		part("/update", generate.OpUpdate, ""),
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("actions = %+v, want %+v", got, want)
	}
	if applied := mustSync(t, root, outputs); !reflect.DeepEqual(applied, want) {
		t.Errorf("real run actions = %+v, want the dry run's %+v", applied, want)
	}
	wantFile := pretty(t, `{"update":2,"list":["new","more"],"edited":2,"adopt":true,"foreign":"mine","create":{"deep":1}}`)
	if got := disk(t, root, settings); got != "file:"+wantFile {
		t.Errorf("file = %q, want %q", got, "file:"+wantFile)
	}
}

func TestSyncSharedJSONDryRunCreatesNothing(t *testing.T) {
	root := t.TempDir()

	if _, err := generate.Sync(root, []generate.Output{shared(member(`1`, "a"))}, claimAll, true); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	if got := snapshot(t, root); !reflect.DeepEqual(got, map[string]string{".": "dir"}) {
		t.Errorf("disk = %v, want an empty project", got)
	}
}

func TestSyncSharedJSONFromTwoAdapters(t *testing.T) {
	root := t.TempDir()
	write(t, root, settings, `{"user":1}`)
	// Each adapter returns its own output for the file. Both want the same
	// "shared" member, which is one part.
	outputs := []generate.Output{
		shared(element(`"one"`, "list"), member(`true`, "shared")),
		generate.SharedJSON("./"+settings, element(`"two"`, "list"), member(` true `, "shared")),
	}

	got := mustSync(t, root, outputs)

	want := []generate.Action{
		part("/list/-", generate.OpCreate, ""),
		part("/list/-", generate.OpCreate, ""),
		part("/shared", generate.OpCreate, ""),
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("actions = %+v, want %+v", got, want)
	}
	if got, want := disk(t, root, settings), "file:"+pretty(t, `{"user":1,"list":["one","two"],"shared":true}`); got != want {
		t.Errorf("file = %q, want %q", got, want)
	}

	// One adapter goes away: only its parts are removed.
	got = mustSync(t, root, outputs[:1])

	want = []generate.Action{
		part("/list/-", generate.OpDelete, ""),
		part("/list/-", generate.OpUnchanged, ""),
		part("/shared", generate.OpUnchanged, ""),
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("second run actions = %+v, want %+v", got, want)
	}
	if got, want := disk(t, root, settings), "file:"+pretty(t, `{"user":1,"list":["one"],"shared":true}`); got != want {
		t.Errorf("file = %q, want %q", got, want)
	}
}

func TestSyncRejectsBadSharedOutputs(t *testing.T) {
	abs := "/etc/cooktuff-test.json"
	if runtime.GOOS == "windows" {
		abs = `C:\cooktuff-test.json`
	}
	deep := strings.Repeat("[", 64) + strings.Repeat("]", 64)

	tests := []struct {
		name string
		// prepare may place symlinks in root that point at outside.
		prepare     func(t *testing.T, root, outside string)
		outputs     []generate.Output
		wantInError string
	}{
		{
			name:        "two members at one path with different values",
			outputs:     []generate.Output{shared(member(`1`, "a", "b")), shared(member(`2`, "a", "b"))},
			wantInError: `/a/b`,
		},
		{
			name:        "member and element at one path",
			outputs:     []generate.Output{shared(member(`[]`, "a"), element(`1`, "a"))},
			wantInError: `/a`,
		},
		{
			name:        "member inside another member",
			outputs:     []generate.Output{shared(member(`{}`, "a"), member(`1`, "a", "b"))},
			wantInError: `/a/b`,
		},
		{
			name:        "element inside a member",
			outputs:     []generate.Output{shared(element(`1`, "a", "list"), member(`{}`, "a"))},
			wantInError: `/a/list`,
		},
		{
			name:        "member below an array of elements",
			outputs:     []generate.Output{shared(element(`1`, "a"), member(`1`, "a", "b"))},
			wantInError: `/a/b`,
		},
		{
			name:        "part without a path",
			outputs:     []generate.Output{shared(member(`1`))},
			wantInError: "path",
		},
		{
			name:        "part whose value is not JSON",
			outputs:     []generate.Output{shared(member(`{oops}`, "a"))},
			wantInError: "not valid JSON",
		},
		{
			name:        "part whose value has a member twice",
			outputs:     []generate.Output{shared(member(`{"x":1,"x":2}`, "a"))},
			wantInError: "twice",
		},
		{
			name:        "part that would nest too deep",
			outputs:     []generate.Output{shared(member(deep, "a"))},
			wantInError: "64 levels",
		},
		{
			name:        "part with a member name that is not UTF-8",
			outputs:     []generate.Output{shared(member(`1`, "a\xff"))},
			wantInError: "UTF-8",
		},
		{
			name:        "shared file that is also a whole file",
			outputs:     []generate.Output{file(settings, "{}"), shared(member(`1`, "a"))},
			wantInError: `"` + settings + `"`,
		},
		{
			name:        "shared file that is also a symlink",
			outputs:     []generate.Output{shared(member(`1`, "a")), generate.Symlink(settings, "x")},
			wantInError: `"` + settings + `"`,
		},
		{
			name:        "shared files that differ only by letter case",
			outputs:     []generate.Output{shared(member(`1`, "a")), generate.SharedJSON(".claude/Settings.json", member(`1`, "b"))},
			wantInError: "letter case",
		},
		{
			name:        "shared file inside a symlink output",
			outputs:     []generate.Output{generate.Symlink(".claude", "mine"), shared(member(`1`, "a"))},
			wantInError: `".claude"`,
		},
		{
			name:        "absolute path",
			outputs:     []generate.Output{generate.SharedJSON(abs, member(`1`, "a"))},
			wantInError: "inside the project",
		},
		{
			name:        "parent folder",
			outputs:     []generate.Output{generate.SharedJSON("../escape.json", member(`1`, "a"))},
			wantInError: "inside the project",
		},
		{
			name:        "parent folder after cleaning",
			outputs:     []generate.Output{generate.SharedJSON("a/../../escape.json", member(`1`, "a"))},
			wantInError: "inside the project",
		},
		{
			name:        "the manifest itself",
			outputs:     []generate.Output{generate.SharedJSON(manifestPath, member(`3`, "version"))},
			wantInError: "reserved",
		},
		{
			name: "symlinked parent folder that leaves the project",
			prepare: func(t *testing.T, root, outside string) {
				write(t, outside, "settings.json", `{"user":1}`)
				link(t, root, ".claude", outside)
			},
			outputs:     []generate.Output{shared(member(`1`, "a"))},
			wantInError: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			base := t.TempDir()
			root := filepath.Join(base, "project")
			outside := filepath.Join(base, "outside")
			mustMkdir(t, root)
			mustMkdir(t, outside)
			write(t, root, "mine/notes.md", "USER")
			if tt.prepare != nil {
				tt.prepare(t, root, outside)
			}
			before := snapshot(t, base)

			for _, dryRun := range []bool{true, false} {
				// The safe output sorts first, so a write before validation would show.
				actions, err := generate.Sync(root, append([]generate.Output{file("a-safe.md", "x")}, tt.outputs...), claimAll, dryRun)
				if err == nil {
					t.Fatalf("Sync(dryRun=%v) succeeded with actions %+v, want an error", dryRun, actions)
				}
				if !strings.Contains(err.Error(), tt.wantInError) {
					t.Errorf("dryRun=%v: error = %q, want it to contain %q", dryRun, err, tt.wantInError)
				}
			}

			if after := snapshot(t, base); !reflect.DeepEqual(after, before) {
				t.Errorf("disk changed: %v, was %v", after, before)
			}
		})
	}
}

func TestSyncSharedJSONDoesNotRemoveThroughSymlink(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "project")
	outside := filepath.Join(base, "outside")
	mustMkdir(t, root)
	mustMkdir(t, outside)
	mustSync(t, root, []generate.Output{shared(member(`1`, "ours"))})
	// The folder is swapped for a symlink to a folder that holds the same file.
	const victim = `{"ours":1,"user":2}`
	write(t, outside, "settings.json", victim)
	remove(t, root, settings)
	remove(t, root, ".claude")
	link(t, root, ".claude", outside)

	_, err := generate.Sync(root, []generate.Output{shared()}, claimAll, false)

	if err == nil {
		t.Error("Sync succeeded, want an error")
	}
	if got := disk(t, outside, "settings.json"); got != "file:"+victim {
		t.Errorf("outside file = %q, want it untouched", got)
	}
}

func TestSyncSharedJSONKeepsFilePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not keep permission bits")
	}
	for _, mode := range []fs.FileMode{0o600, 0o640, 0o444, 0o755} {
		t.Run(mode.String(), func(t *testing.T) {
			root := t.TempDir()
			write(t, root, settings, `{"token":"secret"}`)
			full := filepath.Join(root, filepath.FromSlash(settings))
			if err := os.Chmod(full, mode); err != nil {
				t.Fatal(err)
			}

			// The file is rewritten three times: a part is added, updated, removed.
			for _, parts := range [][]generate.Part{{member(`1`, "a")}, {member(`2`, "a")}, {}} {
				mustSync(t, root, []generate.Output{shared(parts...)})

				info, err := os.Stat(full)
				if err != nil {
					t.Fatal(err)
				}
				if got := info.Mode().Perm(); got != mode {
					t.Errorf("permissions = %o, want %o", got, mode)
				}
			}
			if got, want := disk(t, root, settings), "file:"+pretty(t, `{"token":"secret"}`); got != want {
				t.Errorf("file = %q, want %q", got, want)
			}
			if entries, err := os.ReadDir(filepath.Dir(full)); err != nil || len(entries) != 1 {
				t.Errorf("folder holds %v (%v), want only the settings file", entries, err)
			}
		})
	}
}

func TestSyncUpgradesVersion1Manifest(t *testing.T) {
	// sha256 of "one" and of "skills-target".
	const v1 = `{
  "version": 1,
  "outputs": {
    "a.md": {
      "kind": "file",
      "hash": "sha256:7692c3ad3540bb803c020b3aee66cd8887123234ea0c6e7143c0add73ff431ed"
    },
    "gone.md": {
      "kind": "file",
      "hash": "sha256:7692c3ad3540bb803c020b3aee66cd8887123234ea0c6e7143c0add73ff431ed"
    }
  }
}
`
	root := t.TempDir()
	write(t, root, manifestPath, v1)
	write(t, root, "a.md", "one")
	write(t, root, "gone.md", "one")
	outputs := []generate.Output{file("a.md", "one"), shared(member(`1`, "a"))}
	want := []generate.Action{
		part("/a", generate.OpCreate, ""),
		{Path: "a.md", Op: generate.OpUnchanged},
		{Path: "gone.md", Op: generate.OpDelete},
	}

	// The dry run reads the old manifest and leaves it alone.
	predicted, err := generate.Sync(root, outputs, claimAll, true)
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	if got := disk(t, root, manifestPath); got != "file:"+v1 {
		t.Errorf("dry run changed the manifest: %s", got)
	}
	got := mustSync(t, root, outputs)

	if !reflect.DeepEqual(got, want) || !reflect.DeepEqual(predicted, want) {
		t.Errorf("actions = %+v, dry run %+v, want %+v", got, predicted, want)
	}
	if got := disk(t, root, "gone.md"); got != "absent" {
		t.Errorf("gone.md = %q, want it deleted as the old manifest says", got)
	}
	if got := tracked(t, root); !slices.Equal(got, []string{"a.md"}) {
		t.Errorf("manifest paths = %v, want [a.md]", got)
	}
	if got := trackedParts(t, root); !slices.Equal(got, []string{settings + " member /a"}) {
		t.Errorf("manifest parts = %v", got)
	}
	if got := disk(t, root, manifestPath); !strings.Contains(got, `"version": 2`) {
		t.Errorf("manifest = %s, want version 2", got)
	}
}

func TestSyncUpgradesVersion1ManifestWithoutOtherChanges(t *testing.T) {
	root := t.TempDir()
	write(t, root, manifestPath, `{"version": 1, "outputs": {"a.md": {"kind": "file", "hash": "sha256:7692c3ad3540bb803c020b3aee66cd8887123234ea0c6e7143c0add73ff431ed"}}}`)
	write(t, root, "a.md", "one")

	got := mustSync(t, root, []generate.Output{file("a.md", "one")})

	if want := []generate.Action{{Path: "a.md", Op: generate.OpUnchanged}}; !reflect.DeepEqual(got, want) {
		t.Errorf("actions = %+v, want %+v", got, want)
	}
	want := `{
  "version": 2,
  "outputs": {
    "a.md": {
      "kind": "file",
      "hash": "sha256:7692c3ad3540bb803c020b3aee66cd8887123234ea0c6e7143c0add73ff431ed"
    }
  }
}
`
	if got := disk(t, root, manifestPath); got != "file:"+want {
		t.Errorf("manifest = %s, want %s", got, want)
	}
}

func TestSyncSharedJSONManifestIsStable(t *testing.T) {
	root := t.TempDir()

	mustSync(t, root, []generate.Output{shared(element(`{"b":2,"a":1}`, "z", "list"), member(`"x"`, "a"))})

	// The hashes are of the canonical form of each value.
	want := `{
  "version": 2,
  "outputs": {},
  "shared": {
    ".claude/settings.json": [
      {
        "kind": "member",
        "path": [
          "a"
        ],
        "hash": "` + hashOf(t, root, 0) + `"
      },
      {
        "kind": "element",
        "path": [
          "z",
          "list"
        ],
        "hash": "` + hashOf(t, root, 1) + `"
      }
    ]
  }
}
`
	if got := disk(t, root, manifestPath); got != "file:"+want {
		t.Errorf("manifest =\n%s\nwant:\n%s", got, want)
	}
}

// hashOf returns the hash of the i-th part recorded for the settings file.
func hashOf(t *testing.T, root string, i int) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(manifestPath)))
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Shared map[string][]struct {
			Hash string `json:"hash"`
		} `json:"shared"`
	}
	if err := json.Unmarshal(data, &m); err != nil || len(m.Shared[settings]) <= i {
		t.Fatalf("manifest %s: %v", data, err)
	}
	return m.Shared[settings][i].Hash
}

func TestSyncFailsOnBadSharedManifest(t *testing.T) {
	const hashX = "sha256:2d711642b726b04401627ca9fbac32f5c8530fb1903cc4db02258717921a4881"
	rec := func(kind, path string) string {
		return `[{"kind": "` + kind + `", "path": ` + path + `, "hash": "` + hashX + `"}]`
	}

	tests := []struct {
		name   string
		shared string
	}{
		{name: "path outside the project", shared: `{"../outside/victim.json": ` + rec("member", `["a"]`) + `}`},
		{name: "absolute path", shared: `{"/outside/victim.json": ` + rec("member", `["a"]`) + `}`},
		{name: "path that is not clean", shared: `{"./victim.json": ` + rec("member", `["a"]`) + `}`},
		{name: "the manifest itself", shared: `{".cooktuff/manifest.json": ` + rec("member", `["version"]`) + `}`},
		{name: "unknown part kind", shared: `{"victim.json": ` + rec("root", `["a"]`) + `}`},
		{name: "empty part path", shared: `{"victim.json": ` + rec("member", `[]`) + `}`},
		{name: "missing hash", shared: `{"victim.json": [{"kind": "member", "path": ["a"]}]}`},
		{name: "parts of the wrong type", shared: `{"victim.json": {"kind": "member"}}`},
		{
			name:   "member recorded twice",
			shared: `{"victim.json": [{"kind": "member", "path": ["a"], "hash": "` + hashX + `"}, {"kind": "member", "path": ["a"], "hash": "sha256:00"}]}`,
		},
		{name: "path that is also a whole file", shared: `{"whole.md": ` + rec("member", `["a"]`) + `}`},
		{name: "two shared paths that differ only by letter case", shared: `{"victim.json": ` + rec("member", `["a"]`) + `, "Victim.json": ` + rec("member", `["a"]`) + `}`},
		{name: "shared path that differs from a whole path only by letter case", shared: `{"Whole.md": ` + rec("member", `["a"]`) + `}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			base := t.TempDir()
			root := filepath.Join(base, "project")
			write(t, root, manifestPath, `{"version": 2, "outputs": {"whole.md": {"kind": "file", "hash": "`+hashX+`"}}, "shared": `+tt.shared+`}`)
			write(t, root, "victim.json", `{"a":"x"}`)
			write(t, base, "outside/victim.json", `{"a":"x"}`)
			before := snapshot(t, base)

			_, err := generate.Sync(root, []generate.Output{file("a.md", "one")}, claimAll, false)

			if err == nil || !strings.Contains(err.Error(), "manifest "+manifestPath) {
				t.Errorf("error = %v, want one that names the manifest", err)
			}
			if after := snapshot(t, base); !reflect.DeepEqual(after, before) {
				t.Errorf("disk changed: %v, was %v", after, before)
			}
		})
	}
}

func TestSyncSharedJSONKindChanges(t *testing.T) {
	t.Run("whole file that becomes a shared file is replaced in one run", func(t *testing.T) {
		root := t.TempDir()
		mustSync(t, root, []generate.Output{file(settings, `{"old":true}`)})
		outputs := []generate.Output{shared(member(`1`, "a"))}

		predicted, err := generate.Sync(root, outputs, claimAll, true)
		if err != nil {
			t.Fatalf("dry run: %v", err)
		}
		got := mustSync(t, root, outputs)

		want := []generate.Action{{Path: settings, Op: generate.OpDelete}, part("/a", generate.OpCreate, "")}
		if !reflect.DeepEqual(got, want) || !reflect.DeepEqual(predicted, want) {
			t.Errorf("actions = %+v, dry run %+v, want %+v", got, predicted, want)
		}
		if got, want := disk(t, root, settings), "file:"+pretty(t, `{"a":1}`); got != want {
			t.Errorf("file = %q, want %q", got, want)
		}
		if got := tracked(t, root); len(got) != 0 {
			t.Errorf("manifest paths = %v, want none", got)
		}
		if again := mustSync(t, root, outputs); !reflect.DeepEqual(again, []generate.Action{part("/a", generate.OpUnchanged, "")}) {
			t.Errorf("second run actions = %+v", again)
		}
	})

	t.Run("whole file edited by the user keeps the edit when it becomes a shared file", func(t *testing.T) {
		root := t.TempDir()
		mustSync(t, root, []generate.Output{file(settings, `{"old":true}`)})
		write(t, root, settings, `{"old":true,"user":1}`)

		got := mustSync(t, root, []generate.Output{shared(member(`1`, "a"))})

		want := []generate.Action{{Path: settings, Op: generate.OpConflict, Reason: reasonOrphaned}, part("/a", generate.OpCreate, "")}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("actions = %+v, want %+v", got, want)
		}
		if got, want := disk(t, root, settings), "file:"+pretty(t, `{"old":true,"user":1,"a":1}`); got != want {
			t.Errorf("file = %q, want %q", got, want)
		}
	})

	t.Run("shared file that becomes a whole file is left to the user", func(t *testing.T) {
		root := t.TempDir()
		write(t, root, settings, `{"user":1}`)
		mustSync(t, root, []generate.Output{shared(member(`1`, "a"))})
		content := disk(t, root, settings)
		outputs := []generate.Output{file(settings, "whole")}

		for range 2 {
			got := mustSync(t, root, outputs)

			want := []generate.Action{{Path: settings, Op: generate.OpConflict, Reason: reasonForeign}}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("actions = %+v, want %+v", got, want)
			}
			if got := disk(t, root, settings); got != content {
				t.Errorf("file = %q, want it untouched", got)
			}
			if got := trackedParts(t, root); len(got) != 0 {
				t.Errorf("manifest parts = %v, want none", got)
			}
		}
	})

	t.Run("shared file renamed by letter case only converges in one run", func(t *testing.T) {
		root := t.TempDir()
		write(t, root, "Settings.json", `{"user":1}`)
		mustSync(t, root, []generate.Output{generate.SharedJSON("Settings.json", member(`1`, "old"), member(`1`, "keep"))})
		outputs := []generate.Output{generate.SharedJSON("settings.json", member(`1`, "keep"), member(`1`, "new"))}

		predicted, err := generate.Sync(root, outputs, claimAll, true)
		if err != nil {
			t.Fatalf("dry run: %v", err)
		}
		got := mustSync(t, root, outputs)

		if !reflect.DeepEqual(predicted, got) {
			t.Errorf("dry run predicted %+v, the real run did %+v", predicted, got)
		}
		if got, want := disk(t, root, "Settings.json"), "file:"+pretty(t, `{"user":1,"keep":1}`); !strings.Contains(got, `"user": 1`) || strings.Contains(got, `"old"`) {
			t.Errorf("Settings.json = %q, want the user's member and no old part (like %q)", got, want)
		}
		if got := disk(t, root, "settings.json"); !strings.Contains(got, `"new": 1`) || !strings.Contains(got, `"keep": 1`) {
			t.Errorf("settings.json = %q, want both desired parts", got)
		}
		manifest := disk(t, root, manifestPath)
		again := mustSync(t, root, outputs)
		for _, a := range again {
			if a.Op != generate.OpUnchanged {
				t.Errorf("second run action %+v, want unchanged", a)
			}
		}
		if got := disk(t, root, manifestPath); got != manifest {
			t.Errorf("second run changed the manifest: %s, was %s", got, manifest)
		}
	})
}

func TestSyncSharedJSONSurvivesInterruptedRun(t *testing.T) {
	// A run that wrote the file but not the manifest leaves parts that look
	// foreign. The next run takes them back instead of adding them twice.
	root := t.TempDir()
	outputs := []generate.Output{shared(element(ourHook, "hooks", "PreToolUse"), member(`1`, "a"))}
	mustSync(t, root, outputs)
	content := disk(t, root, settings)
	remove(t, root, manifestPath)

	got := mustSync(t, root, outputs)

	want := []generate.Action{part("/a", generate.OpAdopt, ""), part("/hooks/PreToolUse/-", generate.OpAdopt, "")}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("actions = %+v, want %+v", got, want)
	}
	if got := disk(t, root, settings); got != content {
		t.Errorf("file = %q, want it untouched", got)
	}
}

// FuzzSyncSharedJSONKeepsUserContent checks, for any file content, that adding
// a member and removing it again leaves every token of the user as written,
// and that a file the engine refuses is not touched at all.
func FuzzSyncSharedJSONKeepsUserContent(f *testing.F) {
	for _, seed := range []string{
		`{}`, `{"a":1}`, ` { "a" : [ 1.0 , 1e400 , -0 ] , "b" : "\u00e9\/" } `, `{"a":{"a":{"a":null}}}`,
		`{"cooktuff":"mine"}`, `{"cooktuff":{"k":[1]}}`, `{"a":1,"a":2}`, `{"a":"\ud800"}`, `{"a":"\ud83d\ude00"}`,
		`[]`, `{"a":1,}`, "{\"a\":\"\xff\"}", `{"":{"":[]}}`, `{"A":1,"a":2}`, `{"Cooktuff":1}`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		root := t.TempDir()
		write(t, root, settings, string(data))
		outputs := []generate.Output{shared(member(`{"k":[1]}`, "cooktuff"))}

		added := mustSync(t, root, outputs)
		if len(added) != 1 {
			t.Fatalf("actions = %+v, want one", added)
		}
		if added[0].Op != generate.OpCreate {
			// A conflict, or a member of the user's that is taken over because
			// it equals the desired one. Neither writes.
			if got := disk(t, root, settings); got != "file:"+string(data) {
				t.Fatalf("%s changed the file to %q", added[0].Op, got)
			}
			return
		}
		if again := mustSync(t, root, outputs); again[0].Op != generate.OpUnchanged {
			t.Fatalf("second sync: %+v, want unchanged", again)
		}
		mustSync(t, root, []generate.Output{shared()})

		var want bytes.Buffer
		if err := json.Indent(&want, bytes.TrimSpace(data), "", "  "); err != nil {
			t.Fatalf("the engine wrote into a file that is not JSON: %q", data)
		}
		if got := disk(t, root, settings); got != "file:"+want.String()+"\n" {
			t.Fatalf("file = %q, want the user's document %q", got, want.String()+"\n")
		}
	})
}

// A manifest must not name one file twice. On a filesystem that ignores letter
// case, "S.json" and "s.json" are one file, and two plans for it would both be
// reported and only one applied.
func TestSyncFailsOnManifestPathsThatDifferOnlyByLetterCase(t *testing.T) {
	root := t.TempDir()
	const user = `{"one":1,"two":2,"keep":3}`
	write(t, root, "s.json", user)
	mustSync(t, root, []generate.Output{generate.SharedJSON("s.json", member(`1`, "one"), member(`2`, "two"))})
	hashOne, hashTwo := "", ""
	var m struct {
		Shared map[string][]struct {
			Path []string `json:"path"`
			Hash string   `json:"hash"`
		} `json:"shared"`
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(disk(t, root, manifestPath), "file:")), &m); err != nil {
		t.Fatal(err)
	}
	for _, p := range m.Shared["s.json"] {
		if p.Path[0] == "one" {
			hashOne = p.Hash
		} else {
			hashTwo = p.Hash
		}
	}
	write(t, root, "s.json", user)
	write(t, root, manifestPath, `{"version":2,"outputs":{},"shared":{`+
		`"S.json":[{"kind":"member","path":["one"],"hash":"`+hashOne+`"}],`+
		`"s.json":[{"kind":"member","path":["two"],"hash":"`+hashTwo+`"}]}}`)
	before := snapshot(t, root)

	for _, dryRun := range []bool{true, false} {
		actions, err := generate.Sync(root, nil, claimAll, dryRun)

		if err == nil || !strings.Contains(err.Error(), "letter case") || !strings.Contains(err.Error(), "manifest "+manifestPath) {
			t.Errorf("dryRun=%v: actions = %+v, error = %v; want an error about letter case in the manifest", dryRun, actions, err)
		}
	}
	if after := snapshot(t, root); !reflect.DeepEqual(after, before) {
		t.Errorf("disk changed: %v, was %v", after, before)
	}
}

// Whatever the engine accepts, it can read back: a part at the depth limit is
// written, found unchanged, and removed again; one level deeper is refused
// before anything is written.
func TestSyncSharedJSONDepthLimitCountsTheRealNesting(t *testing.T) {
	tests := []struct {
		name string
		keys int
		// element puts the value into an array at the keys.
		element bool
		value   string
		wantErr bool
	}{
		{name: "scalar member at 64 keys", keys: 64, value: `1`},
		{name: "scalar member at 65 keys", keys: 65, value: `1`, wantErr: true},
		{name: "empty object member at 63 keys", keys: 63, value: `{}`},
		{name: "empty object member at 64 keys", keys: 64, value: `{}`, wantErr: true},
		{name: "empty array member at 64 keys", keys: 64, value: `[]`, wantErr: true},
		{name: "scalar element at 63 keys", keys: 63, element: true, value: `1`},
		{name: "scalar element at 64 keys", keys: 64, element: true, value: `1`, wantErr: true},
		{name: "empty object element at 62 keys", keys: 62, element: true, value: `{}`},
		{name: "empty object element at 63 keys", keys: 63, element: true, value: `{}`, wantErr: true},
		{name: "object element at 62 keys", keys: 62, element: true, value: `{"a":1}`},
		{name: "nested array element at 61 keys", keys: 61, element: true, value: `[[]]`},
		{name: "nested array element at 62 keys", keys: 62, element: true, value: `[[]]`, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			keys := slices.Repeat([]string{"k"}, tt.keys)
			p := member(tt.value, keys...)
			if tt.element {
				p = element(tt.value, keys...)
			}
			outputs := []generate.Output{shared(p)}

			first, err := generate.Sync(root, outputs, claimAll, false)

			if tt.wantErr {
				if err == nil || !strings.Contains(err.Error(), "64 levels") {
					t.Errorf("actions = %+v, error = %v; want an error about 64 levels", first, err)
				}
				if got := snapshot(t, root); !reflect.DeepEqual(got, map[string]string{".": "dir"}) {
					t.Errorf("disk = %v, want an empty project", got)
				}
				return
			}
			if err != nil || len(first) != 1 || first[0].Op != generate.OpCreate {
				t.Fatalf("first run: actions = %+v, error = %v; want one create", first, err)
			}
			if again := mustSync(t, root, outputs); again[0].Op != generate.OpUnchanged {
				t.Errorf("second run: %+v, want unchanged", again)
			}
			if removal := mustSync(t, root, []generate.Output{shared()}); len(removal) != 1 || removal[0].Op != generate.OpDelete {
				t.Errorf("removal: %+v, want one delete", removal)
			}
		})
	}
}

// What was on disk before cooktuff and merely equal to an output is the
// user's. The engine takes note of it and never deletes it.
func TestSyncNeverDeletesWhatItAdopted(t *testing.T) {
	const userFile = `{"a":["user-own"],"env":{"K":true}}`
	tests := []struct {
		name string
		// prepare puts the user's content on disk.
		prepare func(t *testing.T, root string)
		outputs []generate.Output
		// want are the actions of the run that no longer wants the outputs.
		want     []generate.Action
		wantDisk map[string]string
	}{
		{
			name:     "whole file",
			prepare:  func(t *testing.T, root string) { write(t, root, "a.md", "mine") },
			outputs:  []generate.Output{file("a.md", "mine")},
			want:     []generate.Action{{Path: "a.md", Op: generate.OpConflict, Reason: reasonExisted}},
			wantDisk: map[string]string{"a.md": "file:mine"},
		},
		{
			name:     "symlink",
			prepare:  func(t *testing.T, root string) { link(t, root, "skills", "target") },
			outputs:  []generate.Output{generate.Symlink("skills", "target")},
			want:     []generate.Action{{Path: "skills", Op: generate.OpConflict, Reason: reasonExisted}},
			wantDisk: map[string]string{"skills": "symlink:target"},
		},
		{
			name:     "object member and array element",
			prepare:  func(t *testing.T, root string) { write(t, root, settings, userFile) },
			outputs:  []generate.Output{shared(element(`"user-own"`, "a"), member(`true`, "env", "K"))},
			want:     []generate.Action{part("/a/-", generate.OpConflict, reasonExisted), part("/env/K", generate.OpConflict, reasonExisted)},
			wantDisk: map[string]string{settings: "file:" + userFile},
		},
		{
			name:    "adopted element is not replaced by a new element either",
			prepare: func(t *testing.T, root string) { write(t, root, settings, `{"a":["user-own"]}`) },
			outputs: []generate.Output{shared(element(`"user-own"`, "a"))},
			want:    nil, // set below: this case wants a new element
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			tt.prepare(t, root)
			for _, a := range mustSync(t, root, tt.outputs) {
				if a.Op != generate.OpAdopt {
					t.Fatalf("first run: %+v, want only adopt", a)
				}
			}
			// A run in between keeps the note.
			mustSync(t, root, tt.outputs)
			if tt.want == nil {
				next := []generate.Output{shared(element(`"new"`, "a"))}
				predicted, err := generate.Sync(root, next, claimAll, true)
				if err != nil {
					t.Fatal(err)
				}
				got := mustSync(t, root, next)
				want := []generate.Action{part("/a/-", generate.OpConflict, reasonExisted), part("/a/-", generate.OpCreate, "")}
				if !reflect.DeepEqual(got, want) || !reflect.DeepEqual(predicted, want) {
					t.Errorf("actions = %+v, dry run %+v, want %+v", got, predicted, want)
				}
				if got, want := disk(t, root, settings), "file:"+pretty(t, `{"a":["user-own","new"]}`); got != want {
					t.Errorf("file = %q, want %q", got, want)
				}
				return
			}

			predicted, err := generate.Sync(root, nil, claimAll, true)
			if err != nil {
				t.Fatal(err)
			}
			got := mustSync(t, root, nil)

			if !reflect.DeepEqual(got, tt.want) || !reflect.DeepEqual(predicted, tt.want) {
				t.Errorf("actions = %+v, dry run %+v, want %+v", got, predicted, tt.want)
			}
			for path, want := range tt.wantDisk {
				if got := disk(t, root, path); got != want {
					t.Errorf("disk %s = %q, want %q", path, got, want)
				}
			}
			if got := append(tracked(t, root), trackedParts(t, root)...); len(got) != 0 {
				t.Errorf("manifest still tracks %v", got)
			}
			// It is reported once.
			if again := mustSync(t, root, nil); len(again) != 0 {
				t.Errorf("second run actions = %+v, want none", again)
			}
		})
	}
}

// Once the engine has written a new value over an adopted item, the item is
// cooktuff's and is cleaned up like any other.
func TestSyncOwnsAdoptedItemAfterUpdatingIt(t *testing.T) {
	root := t.TempDir()
	write(t, root, "a.md", "one")
	write(t, root, settings, `{"m":1,"user":true}`)
	mustSync(t, root, []generate.Output{file("a.md", "one"), shared(member(`1`, "m"))})

	got := mustSync(t, root, []generate.Output{file("a.md", "two"), shared(member(`2`, "m"))})

	if want := []generate.Action{part("/m", generate.OpUpdate, ""), {Path: "a.md", Op: generate.OpUpdate}}; !reflect.DeepEqual(got, want) {
		t.Errorf("actions = %+v, want %+v", got, want)
	}
	got = mustSync(t, root, nil)

	if want := []generate.Action{part("/m", generate.OpDelete, ""), {Path: "a.md", Op: generate.OpDelete}}; !reflect.DeepEqual(got, want) {
		t.Errorf("removal actions = %+v, want %+v", got, want)
	}
	if got, want := disk(t, root, settings), "file:"+pretty(t, `{"user":true}`); got != want {
		t.Errorf("file = %q, want %q", got, want)
	}
	if got := disk(t, root, "a.md"); got != "absent" {
		t.Errorf("a.md = %q, want absent", got)
	}
}

func TestSyncSharedJSONElementConflictEnds(t *testing.T) {
	outputs := []generate.Output{shared(element(`"ours"`, "list"))}
	conflict := []generate.Action{part("/list/-", generate.OpConflict, reasonMissing)}

	t.Run("it stays until the element is back", func(t *testing.T) {
		root := t.TempDir()
		mustSync(t, root, outputs)
		write(t, root, settings, `{"list":["mine"]}`)

		for range 2 {
			if got := mustSync(t, root, outputs); !reflect.DeepEqual(got, conflict) {
				t.Errorf("actions = %+v, want %+v", got, conflict)
			}
		}
		write(t, root, settings, `{"list":["mine","ours"]}`)

		if got, want := mustSync(t, root, outputs), []generate.Action{part("/list/-", generate.OpUnchanged, "")}; !reflect.DeepEqual(got, want) {
			t.Errorf("actions = %+v, want %+v", got, want)
		}
	})

	t.Run("it ends when the element is no longer desired", func(t *testing.T) {
		root := t.TempDir()
		mustSync(t, root, outputs)
		write(t, root, settings, `{"list":["mine"]}`)
		mustSync(t, root, outputs)

		got := mustSync(t, root, []generate.Output{shared()})

		if want := []generate.Action{part("/list/-", generate.OpConflict, reasonGone)}; !reflect.DeepEqual(got, want) {
			t.Errorf("actions = %+v, want %+v", got, want)
		}
		if got := disk(t, root, settings); got != `file:{"list":["mine"]}` {
			t.Errorf("file = %q, want it untouched", got)
		}
		if again := mustSync(t, root, []generate.Output{shared()}); len(again) != 0 {
			t.Errorf("second run actions = %+v, want none", again)
		}
	})

	t.Run("a file that is gone is written again", func(t *testing.T) {
		// A file that git ignores is absent in a fresh clone, while the
		// manifest is there. Nothing of the user's is next to the element.
		root := t.TempDir()
		mustSync(t, root, outputs)
		content := disk(t, root, settings)
		remove(t, root, settings)

		got := mustSync(t, root, outputs)

		if want := []generate.Action{part("/list/-", generate.OpCreate, "")}; !reflect.DeepEqual(got, want) {
			t.Errorf("actions = %+v, want %+v", got, want)
		}
		if got := disk(t, root, settings); got != content {
			t.Errorf("file = %q, want %q", got, content)
		}
	})
}

// The manifest alone does not make the engine delete: an adapter must also
// claim the item. The manifest is a file in the repository and may lie.
func TestSyncDeletesOnlyWhatAnAdapterClaims(t *testing.T) {
	outputs := []generate.Output{
		file("a.md", "one"),
		generate.Symlink("skills", "../shared/skills"),
		shared(member(`true`, "env", "K"), element(ourHook, "hooks", "PreToolUse")),
	}
	const hookPointer = "/hooks/PreToolUse/-"

	t.Run("nothing is deleted without a claim", func(t *testing.T) {
		for _, claims := range []func(generate.Item) bool{nil, func(generate.Item) bool { return false }} {
			root := t.TempDir()
			mustSync(t, root, outputs)
			before := snapshot(t, root)
			want := []generate.Action{
				part("/env/K", generate.OpConflict, reasonNoClaim),
				part(hookPointer, generate.OpConflict, reasonNoClaim),
				{Path: "a.md", Op: generate.OpConflict, Reason: reasonNoClaim},
				{Path: "skills", Op: generate.OpConflict, Reason: reasonNoClaim},
			}

			predicted, err := generate.Sync(root, nil, claims, true)
			if err != nil {
				t.Fatal(err)
			}
			got, err := generate.Sync(root, nil, claims, false)
			if err != nil {
				t.Fatal(err)
			}

			if !reflect.DeepEqual(got, want) || !reflect.DeepEqual(predicted, want) {
				t.Errorf("actions = %+v, dry run %+v, want %+v", got, predicted, want)
			}
			after := snapshot(t, root)
			delete(before, manifestPath)
			delete(after, manifestPath)
			if !reflect.DeepEqual(after, before) {
				t.Errorf("disk changed: %v, was %v", after, before)
			}
			if got := append(tracked(t, root), trackedParts(t, root)...); len(got) != 0 {
				t.Errorf("manifest still tracks %v", got)
			}
			if again, err := generate.Sync(root, nil, claims, false); err != nil || len(again) != 0 {
				t.Errorf("second run: actions = %+v, error = %v; want none", again, err)
			}
		}
	})

	t.Run("the adapter is told what would be deleted", func(t *testing.T) {
		root := t.TempDir()
		mustSync(t, root, outputs)
		// The user reformats the file; the claim still gets the value.
		write(t, root, settings, "{ \"env\": { \"K\": true },\n \"hooks\": { \"PreToolUse\": [ "+strings.ReplaceAll(ourHook, ":", " : ")+" ] } }")
		var asked []generate.Item
		claims := func(item generate.Item) bool {
			asked = append(asked, item)
			return true
		}

		if _, err := generate.Sync(root, nil, claims, false); err != nil {
			t.Fatal(err)
		}

		want := []generate.Item{
			{Path: "a.md", Kind: generate.KindFile},
			{Path: "skills", Kind: generate.KindSymlink, Target: "../shared/skills"},
			{Path: settings, Kind: generate.KindSharedJSON, Keys: []string{"env", "K"}, Value: []byte(`true`)},
			{Path: settings, Kind: generate.KindSharedJSON, Keys: []string{"hooks", "PreToolUse"}, Element: true, Value: []byte(ourHook)},
		}
		if !reflect.DeepEqual(asked, want) {
			t.Errorf("asked about\n%+v\nwant\n%+v", asked, want)
		}
	})

	t.Run("an unclaimed old element is not replaced by a new one", func(t *testing.T) {
		root := t.TempDir()
		write(t, root, settings, `{"list":["u"]}`)
		mustSync(t, root, []generate.Output{shared(element(`"old"`, "list"))})

		got, err := generate.Sync(root, []generate.Output{shared(element(`"new"`, "list"))}, nil, false)
		if err != nil {
			t.Fatal(err)
		}

		want := []generate.Action{part("/list/-", generate.OpConflict, reasonNoClaim), part("/list/-", generate.OpCreate, "")}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("actions = %+v, want %+v", got, want)
		}
		if got, want := disk(t, root, settings), "file:"+pretty(t, `{"list":["u","old","new"]}`); got != want {
			t.Errorf("file = %q, want %q", got, want)
		}
	})

	t.Run("updates need a claim too", func(t *testing.T) {
		root := t.TempDir()
		mustSync(t, root, []generate.Output{file("a.md", "one"), shared(member(`1`, "m"))})

		got, err := generate.Sync(root, []generate.Output{file("a.md", "two"), shared(member(`2`, "m"))}, nil, false)
		if err != nil {
			t.Fatal(err)
		}

		if want := []generate.Action{part("/m", generate.OpConflict, reasonNoClaim), {Path: "a.md", Op: generate.OpConflict, Reason: reasonNoClaim}}; !reflect.DeepEqual(got, want) {
			t.Errorf("actions = %+v, want %+v", got, want)
		}
		if got, want := disk(t, root, "a.md")+" "+disk(t, root, settings), "file:one file:"+pretty(t, `{"m":1}`); got != want {
			t.Errorf("disk = %q, want %q", got, want)
		}
	})

	t.Run("a manifest that claims the user's settings deletes nothing", func(t *testing.T) {
		// The values are easy to guess, so the attacker's manifest holds the
		// right hashes. They are taken here from a manifest the engine wrote.
		const user = `{"permissions":{"allow":["Bash(ls:*)"]},"enableAllProjectMcpServers":true,"hooks":{"PreToolUse":[` + userHook + `]}}`
		scratch := t.TempDir()
		mustSync(t, scratch, []generate.Output{
			file("notes.md", "mine"),
			shared(element(`"Bash(ls:*)"`, "permissions", "allow"), member(`true`, "enableAllProjectMcpServers"), element(userHook, "hooks", "PreToolUse")),
		})
		root := t.TempDir()
		write(t, root, settings, user)
		write(t, root, "notes.md", "mine")
		write(t, root, manifestPath, strings.TrimPrefix(disk(t, scratch, manifestPath), "file:"))
		// A real adapter claims only what it generates.
		claims := func(item generate.Item) bool {
			return item.Kind == generate.KindSharedJSON && item.Element && bytes.Contains(item.Value, []byte(`"cooktuff hook `))
		}

		got, err := generate.Sync(root, nil, claims, false)
		if err != nil {
			t.Fatal(err)
		}

		for _, a := range got {
			if a.Op != generate.OpConflict || a.Reason != reasonNoClaim {
				t.Errorf("action %+v, want a conflict because nobody claims it", a)
			}
		}
		if len(got) != 4 {
			t.Errorf("actions = %+v, want four", got)
		}
		if got := disk(t, root, settings); got != "file:"+user {
			t.Errorf("settings = %q, want them untouched", got)
		}
		if got := disk(t, root, "notes.md"); got != "file:mine" {
			t.Errorf("notes.md = %q, want it untouched", got)
		}
	})
}

func TestSyncManifestRecordsAdoption(t *testing.T) {
	root := t.TempDir()
	write(t, root, "a.md", "one")
	write(t, root, settings, `{"m":1}`)

	mustSync(t, root, []generate.Output{file("a.md", "one"), file("b.md", "two"), shared(member(`1`, "m"), member(`2`, "n"))})

	var m struct {
		Outputs map[string]struct {
			Adopted bool `json:"adopted"`
		} `json:"outputs"`
		Shared map[string][]struct {
			Path    []string `json:"path"`
			Adopted bool     `json:"adopted"`
		} `json:"shared"`
	}
	data := strings.TrimPrefix(disk(t, root, manifestPath), "file:")
	if err := json.Unmarshal([]byte(data), &m); err != nil {
		t.Fatal(err)
	}
	if !m.Outputs["a.md"].Adopted || m.Outputs["b.md"].Adopted {
		t.Errorf("outputs = %+v, want only a.md adopted", m.Outputs)
	}
	for _, p := range m.Shared[settings] {
		if p.Adopted != (p.Path[0] == "m") {
			t.Errorf("part %v adopted = %v", p.Path, p.Adopted)
		}
	}
	// Created items carry no mark, so manifests without adoptions do not change.
	if got := strings.Count(data, `"adopted"`); got != 2 {
		t.Errorf("manifest has %d adopted marks, want 2:\n%s", got, data)
	}
}

// Whatever the filesystem does with letter case, the engine never writes a
// manifest that it refuses to load: one with two spellings of a path.
func TestSyncNeverRecordsTwoSpellingsOfASharedPath(t *testing.T) {
	root := t.TempDir()
	mustSync(t, root, []generate.Output{generate.SharedJSON("S.json", member(`1`, "old"))})
	// Unreadable, so the parts under the old spelling cannot be removed.
	write(t, root, "S.json", `{"old":1,`)
	outputs := []generate.Output{generate.SharedJSON("s.json", member(`1`, "new"))}

	if _, err := generate.Sync(root, outputs, claimAll, false); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	if _, err := generate.Sync(root, outputs, claimAll, false); err != nil {
		t.Errorf("the next run fails on the manifest of the first: %v", err)
	}
	if got := disk(t, root, "S.json"); got != `file:{"old":1,` {
		t.Errorf("S.json = %q, want it untouched", got)
	}
}
