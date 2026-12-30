package cli_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/zoldecklabs/cooktuff/internal/cli"
	"github.com/zoldecklabs/cooktuff/internal/config"
	"github.com/zoldecklabs/cooktuff/internal/generate"
)

type fakeAdapter struct {
	name    string
	outputs []generate.Output
	err     error
	// gotRoot records the project root the adapter was called with.
	gotRoot *string
	// claims decides what the adapter claims; nil claims everything.
	claims func(generate.Item) bool
}

func (f fakeAdapter) Claims(item generate.Item) bool {
	return f.claims == nil || f.claims(item)
}

func (f fakeAdapter) Name() string { return f.name }

func (f fakeAdapter) Outputs(_ config.Config, root string) ([]generate.Output, error) {
	if f.gotRoot != nil {
		*f.gotRoot = root
	}
	return f.outputs, f.err
}

func register(t *testing.T, adapter generate.Adapter) {
	t.Helper()
	t.Cleanup(generate.Register(adapter))
}

// project creates a project that enables the given harnesses TOML list and
// returns its root.
func project(t *testing.T, harnesses string) string {
	t.Helper()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, ".cooktuff", "config.toml"), "harnesses = "+harnesses+"\n")
	return root
}

func runSync(t *testing.T, root string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = cli.Run(append([]string{"sync"}, args...), cli.Env{WorkDir: root, AppDir: t.TempDir()}, &out, &errOut)
	return code, out.String(), errOut.String()
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestSyncCommand(t *testing.T) {
	agent := generate.File(".claude/agents/reviewer.md", []byte("v1\n"), 0o644)
	skills := generate.Symlink(".claude/skills", "../.agents/skills")

	t.Run("fails outside a project", func(t *testing.T) {
		workDir := t.TempDir()

		code, stdout, stderr := runSync(t, workDir)

		want := "cooktuff: sync needs a project: no .cooktuff/config.toml found in " + workDir + " or its parents\n"
		if code != 1 || stdout != "" || stderr != want {
			t.Errorf("code = %d, stdout = %q, stderr = %q; want 1, empty, %q", code, stdout, stderr, want)
		}
	})

	t.Run("says so when there is nothing to do", func(t *testing.T) {
		root := project(t, `[]`)

		code, stdout, stderr := runSync(t, root)

		if code != 0 || stdout != "nothing to do\n" || stderr != "" {
			t.Errorf("code = %d, stdout = %q, stderr = %q; want 0, %q, empty", code, stdout, stderr, "nothing to do\n")
		}
	})

	t.Run("names a harness that has no adapter", func(t *testing.T) {
		root := project(t, `["claude-code", "codex"]`)
		register(t, fakeAdapter{name: config.HarnessClaudeCode, outputs: []generate.Output{agent}})

		code, stdout, stderr := runSync(t, root)

		want := "no adapter yet for codex\ncreate .claude/agents/reviewer.md\nsync: create 1\n"
		if code != 0 || stdout != want || stderr != "" {
			t.Errorf("code = %d, stdout = %q, stderr = %q; want 0, %q, empty", code, stdout, stderr, want)
		}
	})

	t.Run("applies outputs, then changes nothing on a second run", func(t *testing.T) {
		root := project(t, `["claude-code"]`)
		register(t, fakeAdapter{name: config.HarnessClaudeCode, outputs: []generate.Output{agent, skills}})

		code, stdout, stderr := runSync(t, root)

		want := "create .claude/agents/reviewer.md\ncreate .claude/skills\nsync: create 2\n"
		if code != 0 || stdout != want || stderr != "" {
			t.Errorf("code = %d, stdout = %q, stderr = %q; want 0, %q, empty", code, stdout, stderr, want)
		}
		if got := readFile(t, filepath.Join(root, ".claude", "agents", "reviewer.md")); got != "v1\n" {
			t.Errorf("generated file = %q, want %q", got, "v1\n")
		}
		// Windows hands the target back with backslashes.
		if got, err := os.Readlink(filepath.Join(root, ".claude", "skills")); err != nil || filepath.ToSlash(got) != "../.agents/skills" {
			t.Errorf("symlink = %q, %v; want %q", got, err, "../.agents/skills")
		}
		manifest := readFile(t, filepath.Join(root, ".cooktuff", "manifest.json"))

		code, stdout, stderr = runSync(t, root)

		if code != 0 || stdout != "nothing to do\n" || stderr != "" {
			t.Errorf("second run: code = %d, stdout = %q, stderr = %q; want 0, %q, empty", code, stdout, stderr, "nothing to do\n")
		}
		if got := readFile(t, filepath.Join(root, ".cooktuff", "manifest.json")); got != manifest {
			t.Errorf("second run changed the manifest:\n%s\nwas:\n%s", got, manifest)
		}
	})

	t.Run("reports every kind of action and exits 1 on a conflict", func(t *testing.T) {
		root := project(t, `["claude-code"]`)
		first := []generate.Output{
			generate.File("gone.md", []byte("v1\n"), 0o644),
			generate.File("kept.md", []byte("v1\n"), 0o644),
			generate.File("changed.md", []byte("v1\n"), 0o644),
			generate.File("edited.md", []byte("v1\n"), 0o644),
		}
		unregister := generate.Register(fakeAdapter{name: config.HarnessClaudeCode, outputs: first})
		if code, _, stderr := runSync(t, root); code != 0 {
			t.Fatalf("first run: code = %d, stderr = %q", code, stderr)
		}
		unregister()
		writeFile(t, filepath.Join(root, "edited.md"), "mine\n")
		writeFile(t, filepath.Join(root, "foreign.md"), "mine\n")
		writeFile(t, filepath.Join(root, "same.md"), "v1\n")
		register(t, fakeAdapter{name: config.HarnessClaudeCode, outputs: []generate.Output{
			generate.File("kept.md", []byte("v1\n"), 0o644),
			generate.File("changed.md", []byte("v2\n"), 0o644),
			generate.File("edited.md", []byte("v2\n"), 0o644),
			generate.File("foreign.md", []byte("v1\n"), 0o644),
			generate.File("same.md", []byte("v1\n"), 0o644),
			generate.File("new.md", []byte("v1\n"), 0o644),
		}})

		code, stdout, stderr := runSync(t, root)

		want := "update changed.md\n" +
			"conflict edited.md: changed since the last sync\n" +
			"conflict foreign.md: exists and was not created by cooktuff\n" +
			"delete gone.md\n" +
			"create new.md\n" +
			"adopt same.md\n" +
			"sync: create 1, update 1, unchanged 1, adopt 1, delete 1, conflict 2\n"
		if code != 1 || stdout != want || stderr != "" {
			t.Errorf("code = %d, stdout = %q, stderr = %q; want 1, %q, empty", code, stdout, stderr, want)
		}
		for path, want := range map[string]string{"edited.md": "mine\n", "foreign.md": "mine\n", "changed.md": "v2\n", "new.md": "v1\n"} {
			if got := readFile(t, filepath.Join(root, path)); got != want {
				t.Errorf("%s = %q, want %q", path, got, want)
			}
		}
		if _, err := os.Stat(filepath.Join(root, "gone.md")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("gone.md still exists (err = %v)", err)
		}
	})

	t.Run("dry run prints the same lines and changes nothing", func(t *testing.T) {
		root := project(t, `["claude-code"]`)
		register(t, fakeAdapter{name: config.HarnessClaudeCode, outputs: []generate.Output{agent}})

		code, stdout, stderr := runSync(t, root, "--dry-run")

		want := "create .claude/agents/reviewer.md\nsync: create 1\n"
		if code != 0 || stdout != want || stderr != "" {
			t.Errorf("code = %d, stdout = %q, stderr = %q; want 0, %q, empty", code, stdout, stderr, want)
		}
		for _, path := range []string{".claude", filepath.Join(".cooktuff", "manifest.json")} {
			if _, err := os.Lstat(filepath.Join(root, path)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("%s exists after a dry run (err = %v)", path, err)
			}
		}

		code, stdout, _ = runSync(t, root)

		if code != 0 || stdout != want {
			t.Errorf("real run: code = %d, stdout = %q; want 0, %q", code, stdout, want)
		}
	})

	t.Run("dry run exits 1 on a conflict", func(t *testing.T) {
		root := project(t, `["claude-code"]`)
		register(t, fakeAdapter{name: config.HarnessClaudeCode, outputs: []generate.Output{agent}})
		writeFile(t, filepath.Join(root, ".claude", "agents", "reviewer.md"), "mine\n")

		code, stdout, stderr := runSync(t, root, "--dry-run")

		want := "conflict .claude/agents/reviewer.md: exists and was not created by cooktuff\nsync: conflict 1\n"
		if code != 1 || stdout != want || stderr != "" {
			t.Errorf("code = %d, stdout = %q, stderr = %q; want 1, %q, empty", code, stdout, stderr, want)
		}
	})

	t.Run("reports the parts of a shared file and exits 1 on a conflict in one", func(t *testing.T) {
		root := project(t, `["claude-code", "codex"]`)
		settings := filepath.Join(root, ".claude", "settings.json")
		writeFile(t, settings, `{"model":"mine","hooks":{"PreToolUse":[{"matcher":"Edit"}]}}`)
		hook := generate.Element([]byte(`{"matcher":"Bash"}`), "hooks", "PreToolUse")
		// Two adapters add parts to the same file.
		register(t, fakeAdapter{name: config.HarnessClaudeCode, outputs: []generate.Output{
			generate.SharedJSON(".claude/settings.json", hook),
		}})
		register(t, fakeAdapter{name: config.HarnessCodex, outputs: []generate.Output{
			generate.SharedJSON(".claude/settings.json", generate.Member([]byte(`"ours"`), "model"), generate.Member([]byte(`true`), "env", "COOKTUFF")),
		}})
		want := "create .claude/settings.json /env/COOKTUFF\n" +
			"create .claude/settings.json /hooks/PreToolUse/-\n" +
			"conflict .claude/settings.json /model: exists and was not created by cooktuff\n" +
			"sync: create 2, conflict 1\n"

		code, stdout, stderr := runSync(t, root, "--dry-run")

		if code != 1 || stdout != want || stderr != "" {
			t.Errorf("dry run: code = %d, stdout = %q, stderr = %q; want 1, %q, empty", code, stdout, stderr, want)
		}

		code, stdout, stderr = runSync(t, root)

		if code != 1 || stdout != want || stderr != "" {
			t.Errorf("code = %d, stdout = %q, stderr = %q; want 1, %q, empty", code, stdout, stderr, want)
		}
		wantFile := `{
  "model": "mine",
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Edit"
      },
      {
        "matcher": "Bash"
      }
    ]
  },
  "env": {
    "COOKTUFF": true
  }
}
`
		if got := readFile(t, settings); got != wantFile {
			t.Errorf("settings = %q, want %q", got, wantFile)
		}

		code, stdout, stderr = runSync(t, root)

		want = "conflict .claude/settings.json /model: exists and was not created by cooktuff\nsync: unchanged 2, conflict 1\n"
		if code != 1 || stdout != want || stderr != "" {
			t.Errorf("second run: code = %d, stdout = %q, stderr = %q; want 1, %q, empty", code, stdout, stderr, want)
		}
	})

	t.Run("fails on clashing parts of a shared file without writing", func(t *testing.T) {
		root := project(t, `["claude-code"]`)
		register(t, fakeAdapter{name: config.HarnessClaudeCode, outputs: []generate.Output{
			agent,
			generate.SharedJSON(".claude/settings.json", generate.Member([]byte(`1`), "a")),
			generate.SharedJSON(".claude/settings.json", generate.Member([]byte(`2`), "a")),
		}})

		code, stdout, stderr := runSync(t, root)

		want := "cooktuff: output \".claude/settings.json\": part /a is wanted with two different values\n"
		if code != 1 || stdout != "" || stderr != want {
			t.Errorf("code = %d, stdout = %q, stderr = %q; want 1, empty, %q", code, stdout, stderr, want)
		}
		if _, err := os.Lstat(filepath.Join(root, ".claude")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf(".claude exists after a failed run (err = %v)", err)
		}
	})

	t.Run("deletes the outputs of a harness that was disabled, if its adapter claims them", func(t *testing.T) {
		root := project(t, `["claude-code", "codex"]`)
		register(t, fakeAdapter{
			name:    config.HarnessClaudeCode,
			outputs: []generate.Output{agent},
			claims:  func(item generate.Item) bool { return item.Path == agent.Path },
		})
		note := generate.File("note.md", []byte("v1\n"), 0o644)
		stray := generate.File("stray.md", []byte("v1\n"), 0o644)
		register(t, fakeAdapter{
			name:    config.HarnessCodex,
			outputs: []generate.Output{note, stray},
			claims:  func(item generate.Item) bool { return item.Path == "note.md" },
		})
		if code, _, stderr := runSync(t, root); code != 0 {
			t.Fatalf("first run: code = %d, stderr = %q", code, stderr)
		}
		// Codex is disabled. Its adapter is still asked what it generates.
		writeFile(t, filepath.Join(root, ".cooktuff", "config.toml"), "harnesses = [\"claude-code\"]\n")
		want := "delete note.md\n" +
			"conflict stray.md: no adapter claims it; left in place and no longer tracked\n" +
			"sync: unchanged 1, delete 1, conflict 1\n"

		code, stdout, stderr := runSync(t, root, "--dry-run")

		if code != 1 || stdout != want || stderr != "" {
			t.Errorf("dry run: code = %d, stdout = %q, stderr = %q; want 1, %q, empty", code, stdout, stderr, want)
		}

		code, stdout, stderr = runSync(t, root)

		if code != 1 || stdout != want || stderr != "" {
			t.Errorf("code = %d, stdout = %q, stderr = %q; want 1, %q, empty", code, stdout, stderr, want)
		}
		if _, err := os.Stat(filepath.Join(root, "note.md")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("note.md still exists (err = %v)", err)
		}
		if got := readFile(t, filepath.Join(root, "stray.md")); got != "v1\n" {
			t.Errorf("stray.md = %q, want it left", got)
		}

		code, stdout, stderr = runSync(t, root)

		if code != 0 || stdout != "nothing to do\n" || stderr != "" {
			t.Errorf("third run: code = %d, stdout = %q, stderr = %q; want 0, %q, empty", code, stdout, stderr, "nothing to do\n")
		}
	})

	t.Run("leaves what it adopted when it is no longer wanted", func(t *testing.T) {
		root := project(t, `["claude-code"]`)
		writeFile(t, filepath.Join(root, "mine.md"), "v1\n")
		unregister := generate.Register(fakeAdapter{name: config.HarnessClaudeCode, outputs: []generate.Output{generate.File("mine.md", []byte("v1\n"), 0o644)}})
		if code, stdout, stderr := runSync(t, root); code != 0 || stdout != "adopt mine.md\nsync: adopt 1\n" {
			t.Fatalf("first run: code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
		}
		unregister()
		register(t, fakeAdapter{name: config.HarnessClaudeCode})

		code, stdout, stderr := runSync(t, root)

		want := "conflict mine.md: existed before cooktuff; left in place and no longer tracked\nsync: conflict 1\n"
		if code != 1 || stdout != want || stderr != "" {
			t.Errorf("code = %d, stdout = %q, stderr = %q; want 1, %q, empty", code, stdout, stderr, want)
		}
		if got := readFile(t, filepath.Join(root, "mine.md")); got != "v1\n" {
			t.Errorf("mine.md = %q, want it left", got)
		}
	})

	t.Run("uses the project root from a nested folder", func(t *testing.T) {
		root := project(t, `["claude-code"]`)
		nested := filepath.Join(root, "packages", "api")
		if err := os.MkdirAll(nested, 0o755); err != nil {
			t.Fatal(err)
		}
		var gotRoot string
		register(t, fakeAdapter{name: config.HarnessClaudeCode, outputs: []generate.Output{agent}, gotRoot: &gotRoot})

		code, _, stderr := runSync(t, nested)

		if code != 0 || stderr != "" {
			t.Errorf("code = %d, stderr = %q; want 0, empty", code, stderr)
		}
		if gotRoot != root {
			t.Errorf("adapter root = %q, want %q", gotRoot, root)
		}
		if got := readFile(t, filepath.Join(root, ".claude", "agents", "reviewer.md")); got != "v1\n" {
			t.Errorf("generated file = %q, want %q", got, "v1\n")
		}
	})

	t.Run("fails on a corrupt manifest without writing", func(t *testing.T) {
		root := project(t, `["claude-code"]`)
		register(t, fakeAdapter{name: config.HarnessClaudeCode, outputs: []generate.Output{agent}})
		manifest := filepath.Join(root, ".cooktuff", "manifest.json")
		writeFile(t, manifest, "{")

		code, stdout, stderr := runSync(t, root)

		want := "cooktuff: manifest .cooktuff/manifest.json is corrupt: unexpected end of JSON input\n"
		if code != 1 || stdout != "" || stderr != want {
			t.Errorf("code = %d, stdout = %q, stderr = %q; want 1, empty, %q", code, stdout, stderr, want)
		}
		if got := readFile(t, manifest); got != "{" {
			t.Errorf("manifest = %q, want it untouched", got)
		}
		if _, err := os.Lstat(filepath.Join(root, ".claude")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf(".claude exists after a failed sync (err = %v)", err)
		}
	})

	t.Run("fails when an adapter fails", func(t *testing.T) {
		root := project(t, `["codex"]`)
		register(t, fakeAdapter{name: config.HarnessCodex, err: errors.New("boom")})

		code, stdout, stderr := runSync(t, root)

		want := "cooktuff: codex: boom\n"
		if code != 1 || stdout != "" || stderr != want {
			t.Errorf("code = %d, stdout = %q, stderr = %q; want 1, empty, %q", code, stdout, stderr, want)
		}
	})

	t.Run("fails on an invalid config", func(t *testing.T) {
		root := project(t, `["emacs"]`)

		code, stdout, stderr := runSync(t, root)

		want := "cooktuff: config " + filepath.Join(root, ".cooktuff", "config.toml") + ": harnesses: unknown harness \"emacs\" (supported: claude-code, codex)\n"
		if code != 1 || stdout != "" || stderr != want {
			t.Errorf("code = %d, stdout = %q, stderr = %q; want 1, empty, %q", code, stdout, stderr, want)
		}
	})

	t.Run("rejects an unknown argument", func(t *testing.T) {
		root := project(t, `[]`)

		code, stdout, stderr := runSync(t, root, "--force")

		want := "cooktuff: sync: unknown argument \"--force\"\n"
		if code != 2 || stdout != "" || stderr != want {
			t.Errorf("code = %d, stdout = %q, stderr = %q; want 2, empty, %q", code, stdout, stderr, want)
		}
	})
}
