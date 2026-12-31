// Package adapter_test checks what every adapter does the same way: it puts
// the session-start hook into the file its harness shares with the user.
package adapter_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zoldecklabs/cooktuff/internal/adapter/claudecode"
	"github.com/zoldecklabs/cooktuff/internal/adapter/codex"
	"github.com/zoldecklabs/cooktuff/internal/cli"
	"github.com/zoldecklabs/cooktuff/internal/generate"
)

const (
	ourHook  = `{"hooks":[{"type":"command","command":"cooktuff hook session-start","timeout":10}]}`
	userHook = `{"matcher":"startup","hooks":[{"type":"command","command":"./mine.sh"}]}`
	lastHook = `{"hooks":[{"type":"command","command":"echo last"}]}`
	editHook = `{"matcher":"Edit","hooks":[{"type":"command","command":"gofmt -l ."}]}`
)

// harness is one adapter and what it adds besides the hook.
type harness struct {
	name string
	// file is the file the harness reads hooks from.
	file string
	// create and remove are the lines sync prints for the adapter's other
	// outputs when it creates and deletes them, with the hook line marked
	// as "%s".
	create, remove string
	// note is what sync prints after it wrote the hook.
	note string
}

var harnesses = []harness{
	{
		name:   "claude-code",
		file:   ".claude/settings.json",
		create: "%screate .claude/skills\nsync: create 2\n",
		remove: "%sdelete .claude/skills\nsync: delete 2\n",
	},
	{
		name:   "codex",
		file:   ".codex/hooks.json",
		create: "%ssync: create 1\n",
		remove: "%ssync: delete 1\n",
		note:   "codex: Codex skips the new hook until you trust this project and review the hook with /hooks in Codex\n",
	},
}

type project struct {
	t    *testing.T
	root string
	h    harness
}

func newProject(t *testing.T, h harness) *project {
	t.Helper()
	t.Cleanup(generate.Register(claudecode.Adapter{}))
	t.Cleanup(generate.Register(codex.Adapter{}))
	p := &project{t: t, root: t.TempDir(), h: h}
	p.enable(h.name)
	return p
}

func (p *project) path(name string) string {
	return filepath.Join(p.root, filepath.FromSlash(name))
}

func (p *project) write(name, content string) {
	p.t.Helper()
	if err := os.MkdirAll(filepath.Dir(p.path(name)), 0o755); err != nil {
		p.t.Fatal(err)
	}
	if err := os.WriteFile(p.path(name), []byte(content), 0o644); err != nil {
		p.t.Fatal(err)
	}
}

// enable writes a config with the named harnesses.
func (p *project) enable(names ...string) {
	p.t.Helper()
	quoted := []string{}
	for _, name := range names {
		quoted = append(quoted, `"`+name+`"`)
	}
	p.write(".cooktuff/config.toml", "harnesses = ["+strings.Join(quoted, ", ")+"]\n")
}

func (p *project) sync(args ...string) (code int, stdout string) {
	p.t.Helper()
	var out, errOut bytes.Buffer
	code = cli.Run(append([]string{"sync"}, args...), cli.Env{WorkDir: p.root, AppDir: p.t.TempDir()}, &out, &errOut)
	if errOut.Len() != 0 {
		p.t.Fatalf("sync: stderr = %q", errOut.String())
	}
	return code, out.String()
}

// hooks returns the hooks file without whitespace, or "" when there is none.
func (p *project) hooks() string {
	p.t.Helper()
	data, err := os.ReadFile(p.path(p.h.file))
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil {
		p.t.Fatal(err)
	}
	var b bytes.Buffer
	if err := json.Compact(&b, data); err != nil {
		p.t.Fatalf("%s is not JSON: %v\n%s", p.h.file, err, data)
	}
	return b.String()
}

func (p *project) hookLine(op string) string {
	return op + " " + p.h.file + " /hooks/SessionStart/-"
}

func (p *project) check(step string, code int, stdout string, wantCode int, wantStdout, wantHooks string) {
	p.t.Helper()
	if code != wantCode || stdout != wantStdout {
		p.t.Errorf("%s: code = %d, stdout = %q; want %d, %q", step, code, stdout, wantCode, wantStdout)
	}
	if got := p.hooks(); got != wantHooks {
		p.t.Errorf("%s: %s = %s\nwant %s", step, p.h.file, got, wantHooks)
	}
}

func each(t *testing.T, test func(t *testing.T, p *project)) {
	for _, h := range harnesses {
		t.Run(h.name, func(t *testing.T) { test(t, newProject(t, h)) })
	}
}

func hooksFile(sessionStart ...string) string {
	return `{"hooks":{"SessionStart":[` + strings.Join(sessionStart, ",") + `]}}`
}

func TestSyncAddsTheSessionStartHook(t *testing.T) {
	each(t, func(_ *testing.T, p *project) {
		code, stdout := p.sync()
		p.check("first run", code, stdout, 0, strings.Replace(p.h.create, "%s", p.hookLine("create")+"\n", 1)+p.h.note, hooksFile(ourHook))

		code, stdout = p.sync()
		p.check("second run", code, stdout, 0, "nothing to do\n", hooksFile(ourHook))
	})
}

func TestSyncDryRunSaysNothingAboutTrust(t *testing.T) {
	each(t, func(_ *testing.T, p *project) {
		code, stdout := p.sync("--dry-run")
		p.check("dry run", code, stdout, 0, strings.Replace(p.h.create, "%s", p.hookLine("create")+"\n", 1), "")
	})
}

func TestSyncKeepsTheUsersSettings(t *testing.T) {
	const before = `{"permissions":{"allow":["Bash(ls:*)"]},"hooks":{"PreToolUse":[` + editHook + `],"SessionStart":[` + userHook + `,` + lastHook + `]},"model":"opus"}`
	const after = `{"permissions":{"allow":["Bash(ls:*)"]},"hooks":{"PreToolUse":[` + editHook + `],"SessionStart":[` + userHook + `,` + lastHook + `,` + ourHook + `]},"model":"opus"}`
	each(t, func(_ *testing.T, p *project) {
		p.write(p.h.file, before)

		code, stdout := p.sync()
		p.check("first run", code, stdout, 0, strings.Replace(p.h.create, "%s", p.hookLine("create")+"\n", 1)+p.h.note, after)

		code, stdout = p.sync()
		p.check("second run", code, stdout, 0, "nothing to do\n", after)

		// The harness leaves the config: only what cooktuff added goes.
		p.enable()
		code, stdout = p.sync()
		p.check("harness removed", code, stdout, 0, strings.Replace(p.h.remove, "%s", p.hookLine("delete")+"\n", 1), before)
	})
}

func TestSyncDoesNotAddTheHookAgainAfterTheUserEditsIt(t *testing.T) {
	const edited = `{"hooks":[{"type":"command","command":"cooktuff hook session-start --verbose","timeout":10}]}`
	each(t, func(t *testing.T, p *project) {
		if code, stdout := p.sync(); code != 0 {
			t.Fatalf("first run: code = %d, stdout = %q", code, stdout)
		}
		p.write(p.h.file, hooksFile(edited))

		code, stdout := p.sync()
		want := p.hookLine("conflict") + ": changed or removed since the last sync\n"
		if !strings.HasPrefix(stdout, want) || strings.Contains(stdout, "codex:") {
			t.Errorf("stdout = %q, want it to start with %q and say nothing about trust", stdout, want)
		}
		p.check("after the edit", code, want, 1, want, hooksFile(edited))

		// What the user changed is theirs: it stays when the harness leaves.
		p.enable()
		code, _ = p.sync()
		if got := p.hooks(); code != 1 || got != hooksFile(edited) {
			t.Errorf("harness removed: code = %d, %s = %s; want 1 and the edited hook", code, p.h.file, got)
		}
	})
}

func TestSyncLeavesAFileItCannotShare(t *testing.T) {
	tests := []struct {
		name    string
		content string
		reason  string
	}{
		{"malformed", `{"hooks": {`, ""},
		{"with a comment", "{\n  // mine\n  \"hooks\": {}\n}\n", ""},
		{"not an object", `[1]`, ""},
		{"hooks is not an object", `{"hooks":[]}`, "a value on the way is not an object"},
		{"the event is not an array", `{"hooks":{"SessionStart":{}}}`, "is not an array"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			each(t, func(t *testing.T, p *project) {
				p.write(p.h.file, tt.content)

				code, stdout := p.sync()

				if code != 1 || !strings.Contains(stdout, "conflict "+p.h.file) || !strings.Contains(stdout, tt.reason) || strings.Contains(stdout, "codex:") {
					t.Errorf("code = %d, stdout = %q; want 1, a conflict for %s with %q, and nothing about trust", code, stdout, p.h.file, tt.reason)
				}
				if got, err := os.ReadFile(p.path(p.h.file)); err != nil || string(got) != tt.content {
					t.Errorf("%s = %q, %v; want it untouched", p.h.file, got, err)
				}
			})
		})
	}
}

// Writing through a link would change a file outside the project, or one the
// user shares between projects.
func TestSyncDoesNotWriteThroughALinkedFile(t *testing.T) {
	each(t, func(t *testing.T, p *project) {
		outside := filepath.Join(t.TempDir(), "settings.json")
		if err := os.WriteFile(outside, []byte(`{"mine":1}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(p.path(p.h.file)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, p.path(p.h.file)); err != nil {
			t.Skipf("no symbolic links here: %v", err)
		}

		code, stdout := p.sync()

		want := "conflict " + p.h.file + ": is not a regular file\n"
		if code != 1 || !strings.Contains(stdout, want) {
			t.Errorf("code = %d, stdout = %q; want 1 and %q", code, stdout, want)
		}
		if got, err := os.ReadFile(outside); err != nil || string(got) != `{"mine":1}` {
			t.Errorf("the linked file = %q, %v; want it untouched", got, err)
		}
		if info, err := os.Lstat(p.path(p.h.file)); err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Errorf("%s is no longer a link: %v", p.h.file, err)
		}
	})
}

// The manifest is a file in the repository, so it may say that cooktuff
// wrote a hook of the user. Only the adapter's claim protects that hook:
// sync neither replaces it with its own entry nor removes it.
func TestSyncKeepsAUserHookThatTheManifestClaims(t *testing.T) {
	const noClaim = ": no adapter claims it; left in place and no longer tracked\n"
	tests := []struct {
		name    string
		enabled bool
		// wantHooks is the SessionStart array after the run.
		wantHooks string
	}{
		{name: "harness enabled", enabled: true, wantHooks: hooksFile(userHook, ourHook)},
		{name: "harness disabled", wantHooks: hooksFile(userHook)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			each(t, func(t *testing.T, p *project) {
				if code, stdout := p.sync(); code != 0 {
					t.Fatalf("first run: code = %d, stdout = %q", code, stdout)
				}
				// The user replaces the hook, and the manifest is made to match.
				manifest, err := os.ReadFile(p.path(".cooktuff/manifest.json"))
				if err != nil {
					t.Fatal(err)
				}
				p.write(p.h.file, hooksFile(userHook))
				p.write(".cooktuff/manifest.json", string(swapHash(t, manifest, userHook)))
				if !tt.enabled {
					p.enable()
				}

				_, predicted := p.sync("--dry-run")
				if got := p.hooks(); got != hooksFile(userHook) {
					t.Errorf("dry run: %s = %s, want it untouched", p.h.file, got)
				}
				code, stdout := p.sync()

				if want := p.hookLine("conflict") + noClaim; code != 1 || !strings.Contains(stdout, want) {
					t.Errorf("code = %d, stdout = %q; want 1 and %q", code, stdout, want)
				}
				if strings.TrimSuffix(stdout, p.h.note) != predicted {
					t.Errorf("stdout = %q, but the dry run said %q", stdout, predicted)
				}
				if got := p.hooks(); got != tt.wantHooks {
					t.Errorf("%s = %s, want %s", p.h.file, got, tt.wantHooks)
				}
			})
		})
	}
}

// swapHash returns the manifest with the hash of the tracked hook replaced by
// the hash of value. It learns that hash from a scratch project in which
// cooktuff adopts value.
func swapHash(t *testing.T, manifest []byte, value string) []byte {
	t.Helper()
	hashOf := func(data []byte) string {
		var m struct {
			Shared map[string][]struct {
				Hash string `json:"hash"`
			} `json:"shared"`
		}
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatalf("manifest: %v\n%s", err, data)
		}
		for _, parts := range m.Shared {
			if len(parts) == 1 {
				return parts[0].Hash
			}
		}
		t.Fatalf("manifest tracks no single part:\n%s", data)
		return ""
	}
	root := t.TempDir()
	parts := generate.SharedJSON("f.json", generate.Element([]byte(value), "hooks", "SessionStart"))
	if _, err := generate.Sync(root, []generate.Output{parts}, nil, false); err != nil {
		t.Fatal(err)
	}
	scratch, err := os.ReadFile(filepath.Join(root, ".cooktuff", "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	return bytes.ReplaceAll(manifest, []byte(hashOf(manifest)), []byte(hashOf(scratch)))
}

func TestClaimsOnlyTheHookCooktuffGenerates(t *testing.T) {
	tests := []struct {
		name  string
		keys  []string
		value string
		whole bool
		want  bool
	}{
		{name: "the session-start hook", value: ourHook, want: true},
		{name: "a hook of an older version without a timeout", value: `{"hooks":[{"type":"command","command":"cooktuff hook session-start"}]}`, want: true},
		{name: "a hook with a harness flag", value: `{"hooks":[{"type":"command","command":"cooktuff hook session-start --harness codex"}]}`, want: true},
		{name: "a hook of the user", value: userHook},
		{name: "a hook that runs more than cooktuff", value: `{"hooks":[{"type":"command","command":"cooktuff hook session-start; rm -rf ."}]}`},
		{name: "a hook that pipes cooktuff", value: `{"hooks":[{"type":"command","command":"cooktuff hook session-start | tee log"}]}`},
		{name: "another cooktuff command", value: `{"hooks":[{"type":"command","command":"cooktuff sync"}]}`},
		{name: "a program whose name starts with cooktuff", value: `{"hooks":[{"type":"command","command":"cooktuff hooker"}]}`},
		{name: "a group with a hook of the user in it", value: `{"hooks":[{"type":"command","command":"cooktuff hook session-start"},{"type":"command","command":"./mine.sh"}]}`},
		{name: "a group with a matcher", value: `{"matcher":"startup","hooks":[{"type":"command","command":"cooktuff hook session-start"}]}`},
		{name: "a group with a field cooktuff never writes", value: `{"hooks":[{"type":"command","command":"cooktuff hook session-start","async":true}]}`},
		{name: "a hook of another type", value: `{"hooks":[{"type":"prompt","command":"cooktuff hook session-start"}]}`},
		{name: "a group without hooks", value: `{"hooks":[]}`},
		{name: "not a group", value: `"cooktuff hook session-start"`},
		{name: "the hook under another event", keys: []string{"hooks", "PreToolUse"}, value: ourHook},
		{name: "the hook outside hooks", keys: []string{"SessionStart"}, value: ourHook},
		{name: "the whole array as a member", keys: []string{"hooks", "SessionStart"}, value: `[` + ourHook + `]`, whole: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, h := range harnesses {
				p := newProject(t, h)
				keys := tt.keys
				if keys == nil {
					keys = []string{"hooks", "SessionStart"}
				}
				item := generate.Item{Path: p.h.file, Kind: generate.KindSharedJSON, Keys: keys, Element: !tt.whole, Value: []byte(tt.value)}
				if got := generate.Claimed(item); got != tt.want {
					t.Errorf("%s: Claimed(%s at %v) = %v, want %v", h.name, tt.value, keys, got, tt.want)
				}
				item.Path = "other/settings.json"
				if generate.Claimed(item) {
					t.Errorf("%s: the hook is claimed in %s", h.name, item.Path)
				}
			}
		})
	}
}

func TestSyncWithBothHarnessesNamesNoMissingAdapter(t *testing.T) {
	p := newProject(t, harnesses[0])
	p.enable("claude-code", "codex")

	code, stdout := p.sync()

	want := "create .claude/settings.json /hooks/SessionStart/-\ncreate .claude/skills\ncreate .codex/hooks.json /hooks/SessionStart/-\nsync: create 3\n" + harnesses[1].note
	if code != 0 || stdout != want {
		t.Errorf("code = %d, stdout = %q; want 0, %q", code, stdout, want)
	}
}
