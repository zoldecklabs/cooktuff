package config_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/zoldecklabs/cooktuff/internal/config"
)

func writeFile(t *testing.T, path, content string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoad(t *testing.T) {
	tests := []struct {
		name    string
		global  string
		project string
		want    config.Config
	}{
		{
			name: "no files gives defaults",
			want: config.Config{Version: 1, Harnesses: nil, Memory: config.Memory{Location: "machine"}, Skills: config.Skills{Builtin: true}, Update: config.Update{Check: true}},
		},
		{
			name:   "global only",
			global: "harnesses = [\"codex\"]\n[memory]\nlocation = \"repo\"\n",
			want:   config.Config{Version: 1, Harnesses: []string{"codex"}, Memory: config.Memory{Location: "repo"}, Skills: config.Skills{Builtin: true}, Update: config.Update{Check: true}},
		},
		{
			name:    "project overrides global",
			global:  "harnesses = [\"codex\"]\n[memory]\nlocation = \"repo\"\n",
			project: "version = 1\nharnesses = [\"claude-code\"]\n[memory]\nlocation = \"machine\"\n",
			want:    config.Config{Version: 1, Harnesses: []string{"claude-code"}, Memory: config.Memory{Location: "machine"}, Skills: config.Skills{Builtin: true}, Update: config.Update{Check: true}},
		},
		{
			name:    "project keeps global values it does not set",
			global:  "harnesses = [\"claude-code\", \"codex\"]\n",
			project: "[memory]\nlocation = \"repo\"\n",
			want:    config.Config{Version: 1, Harnesses: []string{"claude-code", "codex"}, Memory: config.Memory{Location: "repo"}, Skills: config.Skills{Builtin: true}, Update: config.Update{Check: true}},
		},
		{
			name:   "update check turned off",
			global: "[update]\ncheck = false\n",
			want:   config.Config{Version: 1, Memory: config.Memory{Location: "machine"}, Skills: config.Skills{Builtin: true}},
		},
		{
			name:    "project turns update check back on",
			global:  "[update]\ncheck = false\n",
			project: "[update]\ncheck = true\n",
			want:    config.Config{Version: 1, Memory: config.Memory{Location: "machine"}, Skills: config.Skills{Builtin: true}, Update: config.Update{Check: true}},
		},
		{
			name:   "built-in skills turned off",
			global: "[skills]\nbuiltin = false\n",
			want:   config.Config{Version: 1, Memory: config.Memory{Location: "machine"}, Update: config.Update{Check: true}},
		},
		{
			name:    "project turns built-in skills back on",
			global:  "[skills]\nbuiltin = false\n",
			project: "[skills]\nbuiltin = true\n",
			want:    config.Config{Version: 1, Memory: config.Memory{Location: "machine"}, Skills: config.Skills{Builtin: true}, Update: config.Update{Check: true}},
		},
		{
			name:    "project keeps built-in skills off when it does not set them",
			global:  "[skills]\nbuiltin = false\n",
			project: "harnesses = [\"codex\"]\n",
			want:    config.Config{Version: 1, Harnesses: []string{"codex"}, Memory: config.Memory{Location: "machine"}, Update: config.Update{Check: true}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			paths := config.Paths{
				Global:  filepath.Join(dir, "app", "config.toml"),
				Project: filepath.Join(dir, "repo", ".cooktuff", "config.toml"),
			}
			if tt.global != "" {
				writeFile(t, paths.Global, tt.global)
			}
			if tt.project != "" {
				writeFile(t, paths.Project, tt.project)
			}

			got, err := config.Load(paths)
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Load() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestLoadWithoutProject(t *testing.T) {
	dir := t.TempDir()
	global := writeFile(t, filepath.Join(dir, "config.toml"), "harnesses = [\"codex\"]\n")

	got, err := config.Load(config.Paths{Global: global})
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if want := []string{"codex"}; !reflect.DeepEqual(got.Harnesses, want) {
		t.Errorf("Harnesses = %v, want %v", got.Harnesses, want)
	}
}

func TestLoadRejectsInvalidConfig(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    string
	}{
		{name: "unknown field", content: "[memory]\nlocaton = \"repo\"\n", want: `unknown field "memory.locaton"`},
		{name: "invalid memory location", content: "[memory]\nlocation = \"cloud\"\n", want: `memory.location: must be "repo" or "machine", got "cloud"`},
		{name: "unknown harness", content: "harnesses = [\"cursor\"]\n", want: `harnesses: unknown harness "cursor" (supported: claude-code, codex)`},
		{name: "unsupported version", content: "version = 2\n", want: "version: unsupported version 2 (this cooktuff supports 1)"},
		{name: "update check is not a boolean", content: "[update]\ncheck = \"no\"\n", want: "parse config"},
		{name: "unknown update field", content: "[update]\nchek = false\n", want: `unknown field "update.chek"`},
		{name: "built-in skills is not a boolean", content: "[skills]\nbuiltin = \"no\"\n", want: "parse config"},
		{name: "unknown skills field", content: "[skills]\nbuiltn = false\n", want: `unknown field "skills.builtn"`},
		{name: "malformed file", content: "harnesses = [\n", want: "parse config"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeFile(t, filepath.Join(t.TempDir(), ".cooktuff", "config.toml"), tt.content)

			_, err := config.Load(config.Paths{Project: path})
			if err == nil {
				t.Fatal("Load() error = nil, want error")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %q, want it to contain %q", err, tt.want)
			}
			if !strings.Contains(err.Error(), path) {
				t.Errorf("error = %q, want it to name the file %q", err, path)
			}
		})
	}
}

func TestFindProject(t *testing.T) {
	root := t.TempDir()
	want := writeFile(t, filepath.Join(root, ".cooktuff", "config.toml"), "")
	nested := filepath.Join(root, "packages", "api")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}

	if got := config.FindProject(nested); got != want {
		t.Errorf("FindProject(nested) = %q, want %q", got, want)
	}
	if got := config.FindProject(root); got != want {
		t.Errorf("FindProject(root) = %q, want %q", got, want)
	}
	if got := config.FindProject(t.TempDir()); got != "" {
		t.Errorf("FindProject(dir without config) = %q, want empty", got)
	}
}
