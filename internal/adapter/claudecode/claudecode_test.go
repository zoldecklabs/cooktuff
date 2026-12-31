package claudecode_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/zoldecklabs/cooktuff/internal/adapter/claudecode"
	"github.com/zoldecklabs/cooktuff/internal/cli"
	"github.com/zoldecklabs/cooktuff/internal/generate"
)

// project returns a project root with a config that enables Claude Code.
func project(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	mkdir(t, filepath.Join(root, ".cooktuff"))
	config := "harnesses = [\"claude-code\"]\n"
	if err := os.WriteFile(filepath.Join(root, ".cooktuff", "config.toml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func mkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func sync(t *testing.T, root string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	t.Cleanup(generate.Register(claudecode.Adapter{}))
	var out, errOut bytes.Buffer
	code = cli.Run(append([]string{"sync"}, args...), cli.Env{WorkDir: root, AppDir: t.TempDir()}, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestSyncLinksClaudeSkillsToSharedSkills(t *testing.T) {
	root := project(t)
	mkdir(t, filepath.Join(root, ".agents", "skills", "demo"))

	code, stdout, stderr := sync(t, root)

	if code != 0 || stderr != "" {
		t.Fatalf("code = %d, stderr = %q, stdout = %q; want 0 and empty stderr", code, stderr, stdout)
	}
	target, err := os.Readlink(filepath.Join(root, ".claude", "skills"))
	if err != nil {
		t.Fatalf(".claude/skills is not a symlink: %v", err)
	}
	// Windows hands the target back with backslashes.
	if want := "../.agents/skills"; filepath.ToSlash(target) != want {
		t.Errorf("link target = %q, want %q", target, want)
	}
	if _, err := os.Stat(filepath.Join(root, ".claude", "skills", "demo")); err != nil {
		t.Errorf("skill is not reachable through the link: %v", err)
	}

	code, stdout, _ = sync(t, root)
	if want := "nothing to do\n"; code != 0 || stdout != want {
		t.Errorf("second run: code = %d, stdout = %q; want 0, %q", code, stdout, want)
	}
}

// Another part of the same sync may create the shared folder, so the link
// does not wait for it.
func TestSyncLinksSkillsBeforeTheSharedFolderExists(t *testing.T) {
	root := project(t)

	code, stdout, stderr := sync(t, root)

	want := "create .claude/settings.json /hooks/SessionStart/-\ncreate .claude/skills\nsync: create 2\n"
	if code != 0 || stdout != want || stderr != "" {
		t.Fatalf("code = %d, stdout = %q, stderr = %q; want 0, %q, empty", code, stdout, stderr, want)
	}
	mkdir(t, filepath.Join(root, ".agents", "skills", "demo"))
	if _, err := os.Stat(filepath.Join(root, ".claude", "skills", "demo")); err != nil {
		t.Errorf("a skill added later is not reachable through the link: %v", err)
	}
	code, stdout, _ = sync(t, root)
	if want := "nothing to do\n"; code != 0 || stdout != want {
		t.Errorf("second run: code = %d, stdout = %q; want 0, %q", code, stdout, want)
	}
}

func TestSyncKeepsAnExistingClaudeSkillsFolder(t *testing.T) {
	root := project(t)
	mkdir(t, filepath.Join(root, ".agents", "skills", "demo"))
	mine := filepath.Join(root, ".claude", "skills", "mine")
	mkdir(t, mine)

	code, _, _ := sync(t, root)

	if code != 1 {
		t.Errorf("code = %d, want 1 for a conflict", code)
	}
	if info, err := os.Stat(mine); err != nil || !info.IsDir() {
		t.Errorf("the user's skill folder was changed: %v", err)
	}
}

func TestClaims(t *testing.T) {
	tests := []struct {
		name string
		item generate.Item
		want bool
	}{
		{name: "the skills link", item: generate.Item{Path: ".claude/skills", Kind: generate.KindSymlink, Target: "../.agents/skills"}, want: true},
		{name: "a link of the user at that path", item: generate.Item{Path: ".claude/skills", Kind: generate.KindSymlink, Target: "../my/skills"}},
		{name: "a file at that path", item: generate.Item{Path: ".claude/skills", Kind: generate.KindFile}},
		{name: "the same link somewhere else", item: generate.Item{Path: "docs/skills", Kind: generate.KindSymlink, Target: "../.agents/skills"}},
		{name: "a setting of the user", item: generate.Item{Path: ".claude/settings.json", Kind: generate.KindSharedJSON, Keys: []string{"permissions", "allow"}, Element: true, Value: []byte(`"Bash(ls:*)"`)}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := (claudecode.Adapter{}).Claims(tt.item); got != tt.want {
				t.Errorf("Claims(%+v) = %v, want %v", tt.item, got, tt.want)
			}
		})
	}
}

func TestSyncRemovesTheLinkWhenClaudeCodeIsDisabled(t *testing.T) {
	root := project(t)
	mkdir(t, filepath.Join(root, ".agents", "skills", "demo"))
	if code, _, stderr := sync(t, root); code != 0 {
		t.Fatalf("first run: code = %d, stderr = %q", code, stderr)
	}
	if err := os.WriteFile(filepath.Join(root, ".cooktuff", "config.toml"), []byte("harnesses = []\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr := sync(t, root)

	want := "delete .claude/settings.json /hooks/SessionStart/-\ndelete .claude/skills\nsync: delete 2\n"
	if code != 0 || stdout != want || stderr != "" {
		t.Errorf("code = %d, stdout = %q, stderr = %q; want 0, %q, empty", code, stdout, stderr, want)
	}
	if _, err := os.Lstat(filepath.Join(root, ".claude", "skills")); !os.IsNotExist(err) {
		t.Errorf(".claude/skills still exists (err = %v)", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".agents", "skills", "demo")); err != nil {
		t.Errorf("the shared skills were touched: %v", err)
	}
}

// A manifest from the repository may say that cooktuff wrote a link of the
// user. The hash of a link is easy to compute, so only the claim protects it:
// sync neither replaces the link while Claude Code is enabled nor deletes it
// when it is not.
func TestSyncKeepsALinkOfTheUserThatTheManifestClaims(t *testing.T) {
	const noClaim = "conflict .claude/skills: no adapter claims it; left in place and no longer tracked\n"
	tests := []struct {
		name      string
		harnesses string
		want      string
		wantAgain string
	}{
		{
			name:      "claude-code enabled",
			harnesses: `["claude-code"]`,
			want:      "create .claude/settings.json /hooks/SessionStart/-\n" + noClaim + "sync: create 1, conflict 1\n",
			wantAgain: "conflict .claude/skills: exists and was not created by cooktuff\nsync: unchanged 1, conflict 1\n",
		},
		{name: "claude-code disabled", harnesses: `[]`, want: noClaim + "sync: conflict 1\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := project(t)
			if err := os.WriteFile(filepath.Join(root, ".cooktuff", "config.toml"), []byte("harnesses = "+tt.harnesses+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			mkdir(t, filepath.Join(root, "my", "skills"))
			mkdir(t, filepath.Join(root, ".claude"))
			if err := os.Symlink(filepath.Join("..", "my", "skills"), filepath.Join(root, ".claude", "skills")); err != nil {
				t.Fatal(err)
			}
			// sha256 of "../my/skills".
			manifest := `{"version": 2, "outputs": {".claude/skills": {"kind": "symlink", "hash": "sha256:59cd7c397c8c3ff578f47daa90e46135f90ca94387afaddb421f872851e7c167"}}}`
			if err := os.WriteFile(filepath.Join(root, ".cooktuff", "manifest.json"), []byte(manifest), 0o644); err != nil {
				t.Fatal(err)
			}
			untouched := func(step string) {
				t.Helper()
				if target, err := os.Readlink(filepath.Join(root, ".claude", "skills")); err != nil || filepath.ToSlash(target) != "../my/skills" {
					t.Errorf("%s: link = %q, %v; want the user's link untouched", step, target, err)
				}
			}

			code, stdout, stderr := sync(t, root, "--dry-run")
			if code != 1 || stdout != tt.want || stderr != "" {
				t.Errorf("dry run: code = %d, stdout = %q, stderr = %q; want 1, %q, empty", code, stdout, stderr, tt.want)
			}
			untouched("dry run")

			code, stdout, stderr = sync(t, root)
			if code != 1 || stdout != tt.want || stderr != "" {
				t.Errorf("code = %d, stdout = %q, stderr = %q; want 1, %q, empty", code, stdout, stderr, tt.want)
			}
			untouched("first run")

			if tt.wantAgain != "" {
				code, stdout, _ = sync(t, root)
				if code != 1 || stdout != tt.wantAgain {
					t.Errorf("second run: code = %d, stdout = %q; want 1, %q", code, stdout, tt.wantAgain)
				}
				untouched("second run")
			}
		})
	}
}
