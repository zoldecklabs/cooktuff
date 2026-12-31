package cli_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zoldecklabs/cooktuff/internal/cli"
)

func TestConfigCommand(t *testing.T) {
	t.Run("defaults when no file exists", func(t *testing.T) {
		env := cli.Env{WorkDir: t.TempDir(), AppDir: t.TempDir()}
		var stdout, stderr bytes.Buffer

		code := cli.Run([]string{"config"}, env, &stdout, &stderr)

		want := "version: 1\nharnesses: none\nmemory.location: machine\nupdate.check: true\nskills.builtin: true\n\n" +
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

		want := "version: 1\nharnesses: claude-code, codex\nmemory.location: repo\nupdate.check: true\nskills.builtin: true\n\n" +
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

func TestConfigCommandShowsBuiltinSkills(t *testing.T) {
	tests := []struct {
		name    string
		global  string
		project string
		want    string
	}{
		{name: "on by default", want: "skills.builtin: true\n"},
		{name: "off in the global config", global: "[skills]\nbuiltin = false\n", want: "skills.builtin: false\n"},
		{name: "project turns them back on", global: "[skills]\nbuiltin = false\n", project: "[skills]\nbuiltin = true\n", want: "skills.builtin: true\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := cli.Env{WorkDir: t.TempDir(), AppDir: t.TempDir()}
			if tt.global != "" {
				writeFile(t, filepath.Join(env.AppDir, "config.toml"), tt.global)
			}
			if tt.project != "" {
				writeFile(t, filepath.Join(env.WorkDir, ".cooktuff", "config.toml"), tt.project)
			}
			var stdout, stderr bytes.Buffer

			code := cli.Run([]string{"config"}, env, &stdout, &stderr)

			// The field is the last one before the blank line and the file paths.
			if code != 0 || !strings.Contains(stdout.String(), "update.check: true\n"+tt.want+"\nglobal config: ") || stderr.String() != "" {
				t.Errorf("code = %d, stdout = %q, stderr = %q; want 0, the line %q after update.check, empty", code, stdout.String(), stderr.String(), tt.want)
			}
		})
	}

	t.Run("a value that is not a boolean fails and names the file", func(t *testing.T) {
		env := cli.Env{WorkDir: t.TempDir(), AppDir: t.TempDir()}
		global := filepath.Join(env.AppDir, "config.toml")
		writeFile(t, global, "[skills]\nbuiltin = \"no\"\n")
		var stdout, stderr bytes.Buffer

		code := cli.Run([]string{"config"}, env, &stdout, &stderr)

		if want := "cooktuff: parse config " + global + ": "; code != 1 || stdout.String() != "" || !strings.HasPrefix(stderr.String(), want) {
			t.Errorf("code = %d, stdout = %q, stderr = %q; want 1, empty, an error that starts with %q", code, stdout.String(), stderr.String(), want)
		}
	})
}
