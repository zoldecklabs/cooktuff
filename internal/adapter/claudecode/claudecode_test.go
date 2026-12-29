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

func sync(t *testing.T, root string) (code int, stdout, stderr string) {
	t.Helper()
	t.Cleanup(generate.Register(claudecode.Adapter{}))
	var out, errOut bytes.Buffer
	code = cli.Run([]string{"sync"}, cli.Env{WorkDir: root, AppDir: t.TempDir()}, &out, &errOut)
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
	if want := filepath.Join("..", ".agents", "skills"); target != want {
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

func TestSyncWritesNothingWithoutSharedSkills(t *testing.T) {
	root := project(t)

	code, stdout, stderr := sync(t, root)

	if want := "nothing to do\n"; code != 0 || stdout != want || stderr != "" {
		t.Errorf("code = %d, stdout = %q, stderr = %q; want 0, %q, empty", code, stdout, stderr, want)
	}
	if _, err := os.Lstat(filepath.Join(root, ".claude")); !os.IsNotExist(err) {
		t.Errorf(".claude was created: %v", err)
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
