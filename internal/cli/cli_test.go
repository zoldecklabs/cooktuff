package cli_test

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/zoldecklabs/cooktuff/internal/cli"
	"github.com/zoldecklabs/cooktuff/internal/version"
)

// help returns what `cooktuff --help` prints.
func help(t *testing.T) string {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if code := cli.Run([]string{"--help"}, cli.Env{}, &stdout, &stderr); code != 0 || stderr.Len() != 0 {
		t.Fatalf("--help: code = %d, stderr = %q", code, stderr.String())
	}
	return stdout.String()
}

// Commands register themselves, so no test holds the full list. This checks
// the shape every entry must have.
func TestHelpListsCommandsInOrder(t *testing.T) {
	const header = "Usage: cooktuff <command>\n\nCommands:\n"
	usage := help(t)
	if !strings.HasPrefix(usage, header) {
		t.Fatalf("help = %q, want it to start with %q", usage, header)
	}

	entry := regexp.MustCompile(`^  ([a-z]+) +\S.*$`)
	var names []string
	for _, line := range strings.Split(strings.TrimSuffix(strings.TrimPrefix(usage, header), "\n"), "\n") {
		m := entry.FindStringSubmatch(line)
		if m == nil {
			t.Errorf("help line %q is not `  name   summary`", line)
			continue
		}
		if len(line) < 13 || line[11] != ' ' || line[12] == ' ' {
			t.Errorf("help line %q: summaries must line up, starting at the 13th character", line)
		}
		names = append(names, m[1])
	}
	if !slices.IsSorted(names) {
		t.Errorf("commands are not in alphabetical order: %v", names)
	}
	if !slices.Contains(names, "version") {
		t.Errorf("commands = %v, want version among them", names)
	}
}

func TestRun(t *testing.T) {
	usage := help(t)

	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{name: "version command", args: []string{"version"}, wantStdout: "cooktuff " + version.Version + "\n"},
		{name: "version flag", args: []string{"--version"}, wantStdout: "cooktuff " + version.Version + "\n"},
		{name: "help flag", args: []string{"--help"}, wantStdout: usage},
		{name: "no arguments", args: nil, wantCode: 2, wantStderr: usage},
		{
			name:       "unknown command",
			args:       []string{"bake"},
			wantCode:   2,
			wantStderr: "cooktuff: unknown command \"bake\"\n\n" + usage,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer

			code := cli.Run(tt.args, cli.Env{WorkDir: t.TempDir(), AppDir: t.TempDir()}, &stdout, &stderr)

			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d", code, tt.wantCode)
			}
			if got := stdout.String(); got != tt.wantStdout {
				t.Errorf("stdout = %q, want %q", got, tt.wantStdout)
			}
			if got := stderr.String(); got != tt.wantStderr {
				t.Errorf("stderr = %q, want %q", got, tt.wantStderr)
			}
		})
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestConfigCommand(t *testing.T) {
	t.Run("defaults when no file exists", func(t *testing.T) {
		env := cli.Env{WorkDir: t.TempDir(), AppDir: t.TempDir()}
		var stdout, stderr bytes.Buffer

		code := cli.Run([]string{"config"}, env, &stdout, &stderr)

		want := "version: 1\nharnesses: none\nmemory.location: machine\nupdate.check: true\n\n" +
			"global config: " + filepath.Join(env.AppDir, "config.toml") + " (not found)\n" +
			"project config: none\n"
		if code != 0 || stdout.String() != want || stderr.String() != "" {
			t.Errorf("code = %d, stdout = %q, stderr = %q; want 0, %q, empty", code, stdout.String(), stderr.String(), want)
		}
	})

	t.Run("project file found from a nested folder overrides global", func(t *testing.T) {
		root := t.TempDir()
		env := cli.Env{WorkDir: filepath.Join(root, "packages", "api"), AppDir: t.TempDir()}
		global := filepath.Join(env.AppDir, "config.toml")
		project := filepath.Join(root, ".cooktuff", "config.toml")
		writeFile(t, global, "harnesses = [\"codex\"]\n")
		writeFile(t, project, "harnesses = [\"claude-code\", \"codex\"]\n[memory]\nlocation = \"repo\"\n")
		if err := os.MkdirAll(env.WorkDir, 0o755); err != nil {
			t.Fatal(err)
		}
		var stdout, stderr bytes.Buffer

		code := cli.Run([]string{"config"}, env, &stdout, &stderr)

		want := "version: 1\nharnesses: claude-code, codex\nmemory.location: repo\nupdate.check: true\n\n" +
			"global config: " + global + "\n" +
			"project config: " + project + "\n"
		if code != 0 || stdout.String() != want || stderr.String() != "" {
			t.Errorf("code = %d, stdout = %q, stderr = %q; want 0, %q, empty", code, stdout.String(), stderr.String(), want)
		}
	})

	t.Run("invalid config fails and names the field", func(t *testing.T) {
		env := cli.Env{WorkDir: t.TempDir(), AppDir: t.TempDir()}
		global := filepath.Join(env.AppDir, "config.toml")
		writeFile(t, global, "[memory]\nlocation = \"cloud\"\n")
		var stdout, stderr bytes.Buffer

		code := cli.Run([]string{"config"}, env, &stdout, &stderr)

		want := "cooktuff: config " + global + ": memory.location: must be \"repo\" or \"machine\", got \"cloud\"\n"
		if code != 1 || stdout.String() != "" || stderr.String() != want {
			t.Errorf("code = %d, stdout = %q, stderr = %q; want 1, empty, %q", code, stdout.String(), stderr.String(), want)
		}
	})
}
