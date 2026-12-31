package config_test

import (
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/zoldecklabs/cooktuff/internal/config"
)

func TestRender(t *testing.T) {
	t.Run("writes each field under a comment that names the allowed values", func(t *testing.T) {
		cfg := config.Config{Version: 1, Harnesses: []string{"claude-code", "codex"}, Memory: config.Memory{Location: "repo"}, Skills: config.Skills{Builtin: true}}

		got, err := config.Render(cfg)

		want := "# Config file version. Allowed: 1.\n" +
			"version = 1\n" +
			"\n" +
			"# Harnesses that cooktuff sets up. Allowed: \"claude-code\", \"codex\".\n" +
			"harnesses = [\"claude-code\", \"codex\"]\n" +
			"\n" +
			"[memory]\n" +
			"# Where project memory is kept. Allowed: \"repo\" (in this repository), \"machine\" (on this computer only).\n" +
			"location = \"repo\"\n" +
			"\n" +
			"[skills]\n" +
			"# Whether sync writes the skills that cooktuff ships to .agents/skills. Allowed: true, false.\n" +
			"builtin = true\n"
		if err != nil || string(got) != want {
			t.Errorf("Render() = %q, %v; want %q, nil", got, err, want)
		}
	})

	roundTrips := []struct {
		name      string
		harnesses []string
		location  string
		builtin   bool
	}{
		{name: "no harnesses", harnesses: []string{}, location: "machine", builtin: true},
		{name: "one harness", harnesses: []string{"codex"}, location: "repo", builtin: true},
		{name: "every harness", harnesses: []string{"claude-code", "codex"}, location: "machine", builtin: true},
		{name: "built-in skills off", harnesses: []string{"codex"}, location: "machine", builtin: false},
	}
	for _, tt := range roundTrips {
		t.Run("round trip: "+tt.name, func(t *testing.T) {
			rendered, err := config.Render(config.Config{Version: 1, Harnesses: tt.harnesses, Memory: config.Memory{Location: tt.location}, Skills: config.Skills{Builtin: tt.builtin}})
			if err != nil {
				t.Fatal(err)
			}
			project := writeFile(t, filepath.Join(t.TempDir(), ".cooktuff", "config.toml"), string(rendered))
			// The global file sets the opposite values: the rendered file must replace them.
			global := writeFile(t, filepath.Join(t.TempDir(), "config.toml"),
				fmt.Sprintf("harnesses = [\"claude-code\"]\n[memory]\nlocation = \"repo\"\n[skills]\nbuiltin = %t\n", !tt.builtin))

			got, err := config.Load(config.Paths{Global: global, Project: project})

			want := config.Config{Version: 1, Harnesses: tt.harnesses, Memory: config.Memory{Location: tt.location}, Skills: config.Skills{Builtin: tt.builtin}, Update: config.Update{Check: true}}
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("Load() = %+v, %v; want %+v, nil", got, err, want)
			}
		})
	}

	invalid := []struct {
		name    string
		cfg     config.Config
		wantErr string
	}{
		{
			name:    "unsupported version",
			cfg:     config.Config{Version: 2, Memory: config.Memory{Location: "repo"}},
			wantErr: "version: unsupported version 2 (this cooktuff supports 1)",
		},
		{
			name:    "unknown harness",
			cfg:     config.Config{Version: 1, Harnesses: []string{"cursor"}, Memory: config.Memory{Location: "repo"}},
			wantErr: "harnesses: unknown harness \"cursor\" (supported: claude-code, codex)",
		},
		{
			name:    "unknown memory location",
			cfg:     config.Config{Version: 1, Memory: config.Memory{Location: "cloud"}},
			wantErr: "memory.location: must be \"repo\" or \"machine\", got \"cloud\"",
		},
	}
	for _, tt := range invalid {
		t.Run(tt.name, func(t *testing.T) {
			got, err := config.Render(tt.cfg)

			if err == nil || err.Error() != tt.wantErr || got != nil {
				t.Errorf("Render() = %q, %v; want nil, %q", got, err, tt.wantErr)
			}
		})
	}
}

// The command line reports a bad flag value with these checks, so their
// wording must stay the wording of the loader.
func TestChecksUseLoaderWording(t *testing.T) {
	tests := []struct {
		name    string
		content string
		check   error
	}{
		{name: "harness", content: "harnesses = [\"cursor\"]\n", check: config.CheckHarness("cursor")},
		{name: "memory location", content: "[memory]\nlocation = \"cloud\"\n", check: config.CheckMemoryLocation("cloud")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeFile(t, filepath.Join(t.TempDir(), "config.toml"), tt.content)

			_, err := config.Load(config.Paths{Global: path})

			if tt.check == nil || err == nil || !strings.HasSuffix(err.Error(), ": "+tt.check.Error()) {
				t.Errorf("Load() error = %v; want it to end with check error %v", err, tt.check)
			}
		})
	}

	for _, value := range []string{"claude-code", "codex"} {
		if err := config.CheckHarness(value); err != nil {
			t.Errorf("CheckHarness(%q) = %v, want nil", value, err)
		}
	}
	for _, value := range []string{"repo", "machine"} {
		if err := config.CheckMemoryLocation(value); err != nil {
			t.Errorf("CheckMemoryLocation(%q) = %v, want nil", value, err)
		}
	}
}

func TestProjectFile(t *testing.T) {
	root := t.TempDir()
	want := filepath.Join(root, ".cooktuff", "config.toml")

	if got := config.ProjectFile(root); got != want {
		t.Errorf("ProjectFile() = %q, want %q", got, want)
	}
	writeFile(t, want, "")
	if got := config.FindProject(root); got != want {
		t.Errorf("FindProject() = %q, want the ProjectFile path %q", got, want)
	}
}
