package cli_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zoldecklabs/cooktuff/internal/cli"
)

// doctorEnv returns an environment where each named program is installed
// and prints the given text for --version. An empty text makes the program
// fail instead.
func doctorEnv(t *testing.T, programs map[string]string) cli.Env {
	t.Helper()
	env := detectEnv(t)
	env.LookPath = func(program string) (string, error) {
		if _, ok := programs[program]; ok {
			return "/bin/" + program, nil
		}
		return "", exec.ErrNotFound
	}
	env.RunProgram = func(path string, _ ...string) (string, error) {
		out := programs[filepath.Base(path)]
		if out == "" {
			return "", errors.New("exit status 3")
		}
		return out, nil
	}
	return env
}

const bothHarnesses = "harnesses = [\"claude-code\", \"codex\"]\n"

func TestDoctorCommandPlain(t *testing.T) {
	tests := []struct {
		name     string
		programs map[string]string
		// files are written below the project. In want, {config} is the
		// project config file and {settings} is .claude/settings.local.json.
		files    map[string]string
		wantCode int
		want     string
	}{
		{
			name: "no project config and nothing installed",
			want: "warn  no project config found\n" +
				"      fix: run cooktuff init\n" +
				"doctor: 0 ok, 1 warn, 0 fail\n",
		},
		{
			name:     "current harnesses pass",
			programs: map[string]string{"claude": "2.1.358 (Claude Code)\n", "codex": "codex-cli 0.149.1\n"},
			files:    map[string]string{".cooktuff/config.toml": bothHarnesses},
			want: "ok    claude-code: installed at /bin/claude\n" +
				"ok    claude-code: version 2.1.358 meets every known minimum version\n" +
				"ok    codex: installed at /bin/codex\n" +
				"ok    codex: version 0.149.1 meets every known minimum version\n" +
				"ok    project config: {config}\n" +
				"doctor: 5 ok, 0 warn, 0 fail\n",
		},
		{
			name:     "enabled harness is not installed",
			programs: map[string]string{"claude": "2.1.358 (Claude Code)\n"},
			files:    map[string]string{".cooktuff/config.toml": bothHarnesses},
			wantCode: 1,
			want: "ok    claude-code: installed at /bin/claude\n" +
				"ok    claude-code: version 2.1.358 meets every known minimum version\n" +
				"fail  codex: enabled in the config but the program codex is not installed\n" +
				"      fix: install codex, or remove codex from harnesses in the config\n" +
				"ok    project config: {config}\n" +
				"doctor: 3 ok, 0 warn, 1 fail\n",
		},
		{
			name:     "harness that is not enabled and not installed is skipped",
			programs: map[string]string{"claude": "2.1.277 (Claude Code)\n"},
			files:    map[string]string{".cooktuff/config.toml": "harnesses = [\"claude-code\"]\n"},
			want: "ok    claude-code: installed at /bin/claude\n" +
				"ok    claude-code: version 2.1.277 meets every known minimum version\n" +
				"ok    project config: {config}\n" +
				"doctor: 3 ok, 0 warn, 0 fail\n",
		},
		{
			name:     "installed versions are too old",
			programs: map[string]string{"claude": "2.1.276 (Claude Code)\n", "codex": "codex-cli 0.93.9\n"},
			files:    map[string]string{".cooktuff/config.toml": bothHarnesses},
			wantCode: 1,
			want: "ok    claude-code: installed at /bin/claude\n" +
				"fail  claude-code: AGENTS.md as project instructions when there is no CLAUDE.md needs version 2.1.277 or later, installed is 2.1.276\n" +
				"      fix: update claude-code\n" +
				"ok    codex: installed at /bin/codex\n" +
				"fail  codex: skills in .agents/skills needs version 0.94.0 or later, installed is 0.93.9\n" +
				"      fix: update codex\n" +
				"fail  codex: hooks in hooks.json or config.toml needs version 0.124.0 or later, installed is 0.93.9\n" +
				"      fix: update codex\n" +
				"ok    project config: {config}\n" +
				"doctor: 3 ok, 0 warn, 3 fail\n",
		},
		{
			name:     "version cannot be parsed or read",
			programs: map[string]string{"claude": "Claude Code nightly\n", "codex": ""},
			files:    map[string]string{".cooktuff/config.toml": bothHarnesses},
			want: "ok    claude-code: installed at /bin/claude\n" +
				"warn  claude-code: version not understood: \"Claude Code nightly\"\n" +
				"ok    codex: installed at /bin/codex\n" +
				"warn  codex: version not read: exit status 3\n" +
				"ok    project config: {config}\n" +
				"doctor: 3 ok, 2 warn, 0 fail\n",
		},
		{
			name: "clashes and problems are warnings",
			files: map[string]string{
				".cooktuff/config.toml":       "",
				"AGENTS.md":                   "a",
				"CLAUDE.md":                   "c",
				".claude/settings.local.json": "{",
			},
			want: "warn  CLAUDE.md and AGENTS.md both exist at the project root: Claude Code reads AGENTS.md only when there is no CLAUDE.md.\n" +
				"warn  could not read {settings}: unexpected end of JSON input\n" +
				"ok    project config: {config}\n" +
				"doctor: 1 ok, 2 warn, 0 fail\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := doctorEnv(t, tt.programs)
			for name, content := range tt.files {
				writeFile(t, filepath.Join(env.WorkDir, filepath.FromSlash(name)), content)
			}
			before := snapshot(t, env.WorkDir, env.HomeDir, env.AppDir)
			var stdout, stderr bytes.Buffer

			code := cli.Run([]string{"doctor"}, env, &stdout, &stderr)

			want := strings.NewReplacer(
				"{config}", filepath.Join(env.WorkDir, ".cooktuff", "config.toml"),
				"{settings}", filepath.Join(env.WorkDir, ".claude", "settings.local.json"),
			).Replace(tt.want)
			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d", code, tt.wantCode)
			}
			if got := stdout.String(); got != want {
				t.Errorf("stdout:\n%s\nwant:\n%s", got, want)
			}
			if got := stderr.String(); got != "" {
				t.Errorf("stderr = %q, want empty", got)
			}
			if after := snapshot(t, env.WorkDir, env.HomeDir, env.AppDir); !maps.Equal(before, after) {
				t.Errorf("doctor changed files: before %v, after %v", before, after)
			}
		})
	}
}

func TestDoctorCommandJSON(t *testing.T) {
	tests := []struct {
		name     string
		programs map[string]string
		files    map[string]string
		wantCode int
		want     string
	}{
		{
			name: "warning only",
			want: `{
  "checks": [
    {
      "id": "project_config",
      "status": "warn",
      "message": "no project config found",
      "fix": "run cooktuff init"
    }
  ],
  "summary": {
    "ok": 0,
    "warn": 1,
    "fail": 0
  }
}
`,
		},
		{
			name:     "failure",
			programs: map[string]string{"claude": "2.1.276 (Claude Code)\n"},
			files:    map[string]string{".cooktuff/config.toml": bothHarnesses},
			wantCode: 1,
			want: `{
  "checks": [
    {
      "id": "harness_installed",
      "status": "ok",
      "message": "claude-code: installed at /bin/claude",
      "fix": ""
    },
    {
      "id": "feature_version",
      "status": "fail",
      "message": "claude-code: AGENTS.md as project instructions when there is no CLAUDE.md needs version 2.1.277 or later, installed is 2.1.276",
      "fix": "update claude-code"
    },
    {
      "id": "harness_installed",
      "status": "fail",
      "message": "codex: enabled in the config but the program codex is not installed",
      "fix": "install codex, or remove codex from harnesses in the config"
    },
    {
      "id": "project_config",
      "status": "ok",
      "message": "project config: {config}",
      "fix": ""
    }
  ],
  "summary": {
    "ok": 2,
    "warn": 0,
    "fail": 2
  }
}
`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := doctorEnv(t, tt.programs)
			for name, content := range tt.files {
				writeFile(t, filepath.Join(env.WorkDir, filepath.FromSlash(name)), content)
			}
			var stdout, stderr bytes.Buffer

			code := cli.Run([]string{"doctor", "--json"}, env, &stdout, &stderr)

			// The path as JSON writes it, without the quotes.
			path, err := json.Marshal(filepath.Join(env.WorkDir, ".cooktuff", "config.toml"))
			if err != nil {
				t.Fatal(err)
			}
			want := strings.ReplaceAll(tt.want, "{config}", string(path[1:len(path)-1]))
			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d", code, tt.wantCode)
			}
			if got := stdout.String(); got != want {
				t.Errorf("stdout:\n%s\nwant:\n%s", got, want)
			}
			if got := stderr.String(); got != "" {
				t.Errorf("stderr = %q, want empty", got)
			}
		})
	}
}

func TestDoctorCommandFailures(t *testing.T) {
	t.Run("unknown argument", func(t *testing.T) {
		var stdout, stderr bytes.Buffer

		code := cli.Run([]string{"doctor", "--fix"}, doctorEnv(t, nil), &stdout, &stderr)

		want := "cooktuff: doctor: unknown argument \"--fix\"\n"
		if code != 2 || stdout.String() != "" || stderr.String() != want {
			t.Errorf("code = %d, stdout = %q, stderr = %q; want 2, empty, %q", code, stdout.String(), stderr.String(), want)
		}
	})

	t.Run("invalid config", func(t *testing.T) {
		env := doctorEnv(t, nil)
		file := filepath.Join(env.WorkDir, ".cooktuff", "config.toml")
		writeFile(t, file, "harnesses = [\"cursor\"]\n")
		var stdout, stderr bytes.Buffer

		code := cli.Run([]string{"doctor"}, env, &stdout, &stderr)

		want := "cooktuff: config " + file + ": harnesses: unknown harness \"cursor\" (supported: claude-code, codex)\n"
		if code != 1 || stdout.String() != "" || stderr.String() != want {
			t.Errorf("code = %d, stdout = %q, stderr = %q; want 1, empty, %q", code, stdout.String(), stderr.String(), want)
		}
	})

	t.Run("no home folder", func(t *testing.T) {
		env := doctorEnv(t, nil)
		env.HomeDir = ""
		var stdout, stderr bytes.Buffer

		code := cli.Run([]string{"doctor"}, env, &stdout, &stderr)

		want := "cooktuff: doctor: home folder not found\n"
		if code != 1 || stdout.String() != "" || stderr.String() != want {
			t.Errorf("code = %d, stdout = %q, stderr = %q; want 1, empty, %q", code, stdout.String(), stderr.String(), want)
		}
	})
}
