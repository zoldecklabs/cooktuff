package cli_test

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"testing"

	"github.com/zoldecklabs/cooktuff/internal/cli"
	"github.com/zoldecklabs/cooktuff/internal/config"
)

// initEnv returns an environment where only the given programs are installed.
func initEnv(t *testing.T, workDir string, installed ...string) cli.Env {
	t.Helper()
	return cli.Env{
		WorkDir: workDir,
		AppDir:  t.TempDir(),
		LookPath: func(program string) (string, error) {
			if slices.Contains(installed, program) {
				return "/bin/" + program, nil
			}
			return "", exec.ErrNotFound
		},
		RunProgram: func(program string, _ ...string) (string, error) {
			return "", errors.New("unexpected run of " + program)
		},
	}
}

func runInit(env cli.Env, args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = cli.Run(append([]string{"init"}, args...), env, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestInitCommand(t *testing.T) {
	created := []struct {
		name          string
		installed     []string
		args          []string
		wantHarnesses []string
		wantMemory    string
		wantReport    string // the lines after "init: created <file>"
	}{
		{
			name:          "no flags enables Claude Code when it is installed, and not Codex",
			installed:     []string{"codex", "claude"},
			wantHarnesses: []string{"claude-code"},
			wantMemory:    "machine",
			wantReport:    "init: harnesses: claude-code (installed)\ninit: memory.location: machine\n",
		},
		{
			name:          "no flags and only Codex installed enables nothing",
			installed:     []string{"codex"},
			wantHarnesses: []string{},
			wantMemory:    "machine",
			wantReport:    "init: harnesses: none (no supported harness is installed)\ninit: memory.location: machine\n",
		},
		{
			name:          "no flags and nothing installed gives an empty list and says so",
			wantHarnesses: []string{},
			wantMemory:    "machine",
			wantReport:    "init: harnesses: none (no supported harness is installed)\ninit: memory.location: machine\n",
		},
		{
			name:          "harness flags replace what is installed and keep their order",
			installed:     []string{"claude"},
			args:          []string{"--harness", "codex", "--harness=claude-code"},
			wantHarnesses: []string{"codex", "claude-code"},
			wantMemory:    "machine",
			wantReport:    "init: harnesses: codex, claude-code\ninit: memory.location: machine\n",
		},
		{
			name:          "a harness given twice is written once",
			args:          []string{"--harness", "codex", "--harness", "codex"},
			wantHarnesses: []string{"codex"},
			wantMemory:    "machine",
			wantReport:    "init: harnesses: codex\ninit: memory.location: machine\n",
		},
		{
			name:          "memory flag",
			installed:     []string{"claude"},
			args:          []string{"--memory", "repo"},
			wantHarnesses: []string{"claude-code"},
			wantMemory:    "repo",
			wantReport:    "init: harnesses: claude-code (installed)\ninit: memory.location: repo\n",
		},
		{
			name:          "memory flag with an equals sign",
			args:          []string{"--memory=machine", "--harness=claude-code"},
			wantHarnesses: []string{"claude-code"},
			wantMemory:    "machine",
			wantReport:    "init: harnesses: claude-code\ninit: memory.location: machine\n",
		},
	}
	for _, tt := range created {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			env := initEnv(t, root, tt.installed...)
			file := filepath.Join(root, ".cooktuff", "config.toml")

			code, stdout, stderr := runInit(env, tt.args...)

			want := "init: created " + file + "\n" + tt.wantReport + "init: next: cooktuff sync\n"
			if code != 0 || stdout != want || stderr != "" {
				t.Errorf("code = %d, stdout = %q, stderr = %q; want 0, %q, empty", code, stdout, stderr, want)
			}
			wantFile, err := config.Render(config.Config{Version: 1, Harnesses: tt.wantHarnesses, Memory: config.Memory{Location: tt.wantMemory}, Skills: config.Skills{Builtin: true}})
			if err != nil {
				t.Fatal(err)
			}
			if got := readFile(t, file); got != string(wantFile) {
				t.Errorf("config file = %q, want %q", got, wantFile)
			}
			// A global file with other values must not show through.
			global := config.GlobalFile(env.AppDir)
			writeFile(t, global, "harnesses = [\"claude-code\", \"codex\"]\n[memory]\nlocation = \"repo\"\n[skills]\nbuiltin = false\n")
			got, err := config.Load(config.Paths{Global: global, Project: file})
			wantCfg := config.Config{Version: 1, Harnesses: tt.wantHarnesses, Memory: config.Memory{Location: tt.wantMemory}, Skills: config.Skills{Builtin: true}, Update: config.Update{Check: true}}
			if err != nil || !reflect.DeepEqual(got, wantCfg) {
				t.Errorf("Load() = %+v, %v; want %+v, nil", got, err, wantCfg)
			}
			// Windows does not keep permission bits: a writable file is
			// always 0666 and a folder 0777.
			fileMode, dirMode := fs.FileMode(0o644), fs.FileMode(0o755)
			if runtime.GOOS == "windows" {
				fileMode, dirMode = 0o666, 0o777
			}
			if info, err := os.Stat(file); err != nil || info.Mode().Perm() != fileMode {
				t.Errorf("config file mode = %v, %v; want %v", info.Mode().Perm(), err, fileMode)
			}
			if info, err := os.Stat(filepath.Dir(file)); err != nil || info.Mode().Perm() != dirMode {
				t.Errorf(".cooktuff mode = %v, %v; want %v", info.Mode().Perm(), err, dirMode)
			}
		})
	}

	t.Run("writes at the nearest git folder, not the working folder", func(t *testing.T) {
		root := t.TempDir()
		workDir := filepath.Join(root, "packages", "api")
		writeFile(t, filepath.Join(root, ".git", "HEAD"), "")
		if err := os.MkdirAll(workDir, 0o755); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(root, ".cooktuff", "config.toml")

		code, stdout, stderr := runInit(initEnv(t, workDir, "claude"))

		want := "init: created " + file + "\ninit: harnesses: claude-code (installed)\ninit: memory.location: machine\ninit: next: cooktuff sync\n"
		if code != 0 || stdout != want || stderr != "" {
			t.Errorf("code = %d, stdout = %q, stderr = %q; want 0, %q, empty", code, stdout, stderr, want)
		}
		if _, err := os.Stat(file); err != nil {
			t.Errorf("config file: %v", err)
		}
		if _, err := os.Stat(filepath.Join(workDir, ".cooktuff")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf(".cooktuff in the working folder: err = %v, want not exist", err)
		}
	})

	t.Run("an existing config is left alone", func(t *testing.T) {
		root := t.TempDir()
		workDir := filepath.Join(root, "packages", "api")
		if err := os.MkdirAll(workDir, 0o755); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(root, ".cooktuff", "config.toml")
		before := "harnesses = [\"codex\"]\n"
		writeFile(t, file, before)

		code, stdout, stderr := runInit(initEnv(t, workDir, "claude"), "--memory", "repo")

		want := "cooktuff: init: " + file + " already exists, nothing changed\n"
		if code != 1 || stdout != "" || stderr != want {
			t.Errorf("code = %d, stdout = %q, stderr = %q; want 1, empty, %q", code, stdout, stderr, want)
		}
		if got := readFile(t, file); got != before {
			t.Errorf("config file = %q, want it unchanged %q", got, before)
		}
	})

	t.Run("a second init changes nothing and says why", func(t *testing.T) {
		root := t.TempDir()
		env := initEnv(t, root, "claude")
		file := filepath.Join(root, ".cooktuff", "config.toml")
		if code, _, stderr := runInit(env); code != 0 {
			t.Fatalf("first init: code = %d, stderr = %q", code, stderr)
		}
		before := readFile(t, file)

		code, stdout, stderr := runInit(env, "--harness", "codex")

		want := "cooktuff: init: " + file + " already exists, nothing changed\n"
		if code != 1 || stdout != "" || stderr != want {
			t.Errorf("code = %d, stdout = %q, stderr = %q; want 1, empty, %q", code, stdout, stderr, want)
		}
		if got := readFile(t, file); got != before {
			t.Errorf("config file = %q, want it unchanged %q", got, before)
		}
	})

	t.Run("sync runs after init in a fresh project", func(t *testing.T) {
		env := initEnv(t, t.TempDir())
		if code, _, stderr := runInit(env); code != 0 {
			t.Fatalf("init: code = %d, stderr = %q", code, stderr)
		}
		var stdout, stderr bytes.Buffer

		code := cli.Run([]string{"sync"}, env, &stdout, &stderr)

		if code != 0 || stdout.String() != "nothing to do\n" || stderr.String() != "" {
			t.Errorf("code = %d, stdout = %q, stderr = %q; want 0, %q, empty", code, stdout.String(), stderr.String(), "nothing to do\n")
		}
	})

	t.Run("a write failure is reported", func(t *testing.T) {
		root := t.TempDir()
		// A file where the folder must go makes the write fail.
		writeFile(t, filepath.Join(root, ".cooktuff"), "")

		code, stdout, stderr := runInit(initEnv(t, root))

		wantPrefix := "cooktuff: init: create folder: "
		if code != 1 || stdout != "" || len(stderr) <= len(wantPrefix) || stderr[:len(wantPrefix)] != wantPrefix {
			t.Errorf("code = %d, stdout = %q, stderr = %q; want 1, empty, prefix %q", code, stdout, stderr, wantPrefix)
		}
	})

	usageErrors := []struct {
		name       string
		args       []string
		wantStderr string
	}{
		{name: "unknown flag", args: []string{"--force"}, wantStderr: "cooktuff: init: unknown argument \"--force\"\n"},
		{name: "unknown flag with a value", args: []string{"--force=yes"}, wantStderr: "cooktuff: init: unknown argument \"--force=yes\"\n"},
		{name: "stray argument", args: []string{"codex"}, wantStderr: "cooktuff: init: unknown argument \"codex\"\n"},
		{name: "harness without a value", args: []string{"--harness"}, wantStderr: "cooktuff: init: --harness needs a value\n"},
		{name: "memory without a value", args: []string{"--harness", "codex", "--memory"}, wantStderr: "cooktuff: init: --memory needs a value\n"},
		{
			name:       "unknown harness",
			args:       []string{"--harness", "codex", "--harness", "cursor"},
			wantStderr: "cooktuff: init: --harness: unknown harness \"cursor\" (supported: claude-code, codex)\n",
		},
		{
			name:       "empty harness",
			args:       []string{"--harness="},
			wantStderr: "cooktuff: init: --harness: unknown harness \"\" (supported: claude-code, codex)\n",
		},
		{
			name:       "unknown memory location",
			args:       []string{"--memory", "cloud"},
			wantStderr: "cooktuff: init: --memory: must be \"repo\" or \"machine\", got \"cloud\"\n",
		},
	}
	for _, tt := range usageErrors {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()

			code, stdout, stderr := runInit(initEnv(t, root, "claude"), tt.args...)

			if code != 2 || stdout != "" || stderr != tt.wantStderr {
				t.Errorf("code = %d, stdout = %q, stderr = %q; want 2, empty, %q", code, stdout, stderr, tt.wantStderr)
			}
			if _, err := os.Stat(filepath.Join(root, ".cooktuff")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf(".cooktuff: err = %v, want not exist", err)
			}
		})
	}
}
