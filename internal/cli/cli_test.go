package cli_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/zoldecklabs/cooktuff/internal/cli"
	"github.com/zoldecklabs/cooktuff/internal/version"
)

func TestRun(t *testing.T) {
	usage := "Usage: cooktuff <command>\n\nCommands:\n  config    Show the effective configuration and where it comes from\n  detect    Report installed harnesses and existing setup\n  doctor    Check harness versions and the setup for known problems\n  init      Create the project configuration\n  sync      Write the files that harnesses read\n  update    Show newer releases and how to update\n  version   Print the version\n"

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
