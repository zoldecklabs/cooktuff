package cli_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zoldecklabs/cooktuff/internal/cli"
)

// detectEnv returns an environment with empty folders and no programs.
func detectEnv(t *testing.T) cli.Env {
	t.Helper()
	return cli.Env{
		WorkDir: t.TempDir(),
		AppDir:  t.TempDir(),
		HomeDir: t.TempDir(),
		LookPath: func(string) (string, error) {
			return "", exec.ErrNotFound
		},
		RunProgram: func(program string, _ ...string) (string, error) {
			return "", errors.New("unexpected run of " + program)
		},
	}
}

// populate fills the environment with one of everything detect reports.
func populate(t *testing.T, env *cli.Env) {
	t.Helper()
	project, home := env.WorkDir, env.HomeDir
	for name, content := range map[string]string{
		".cooktuff/config.toml":          "harnesses = [\"claude-code\", \"codex\"]\n",
		"AGENTS.md":                      "a",
		"CLAUDE.md":                      "c",
		"packages/api/AGENTS.md":         "",
		".agents/skills/commit/SKILL.md": "",
		".agents/skills/review/SKILL.md": "",
		".claude/skills/deploy/SKILL.md": "",
		".claude/agents/reviewer.md":     "",
		".claude/settings.json":          `{"hooks": {}}`,
		".claude/settings.local.json":    `{`,
		".mcp.json":                      `{"mcpServers": {"github": {}, "context7": {}}}`,
		"go.work":                        "",
	} {
		writeFile(t, filepath.Join(project, filepath.FromSlash(name)), content)
	}
	for name, content := range map[string]string{
		".claude/CLAUDE.md":           "",
		".claude/skills/notes/README": "",
		".codex/agents/planner.toml":  "",
		".codex/config.toml":          "[hooks]\n[mcp_servers.docs]\ncommand = \"docs\"\n",
	} {
		writeFile(t, filepath.Join(home, filepath.FromSlash(name)), content)
	}
	env.LookPath = func(program string) (string, error) {
		if program == "claude" {
			return "/bin/claude", nil
		}
		return "", exec.ErrNotFound
	}
	env.RunProgram = func(string, ...string) (string, error) {
		return "2.1.0 (Claude Code)\n", nil
	}
}

// snapshot records every path below the roots: a file with its mode, size
// and modification time, a folder with its mode only. A write inside a folder
// shows as a new, changed, or missing path. The folder's own time is left
// out because Windows updates it late: it can still change after the test
// has finished writing its files, with no write in between.
func snapshot(t *testing.T, roots ...string) map[string]string {
	t.Helper()
	seen := map[string]string{}
	for _, root := range roots {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			seen[path] = info.Mode().String()
			if !d.IsDir() {
				seen[path] += " " + info.ModTime().String() + " " + strings.Repeat("x", int(info.Size()))
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return seen
}

func TestDetectCommandPlain(t *testing.T) {
	t.Run("nothing found", func(t *testing.T) {
		env := detectEnv(t)
		var stdout, stderr bytes.Buffer

		code := cli.Run([]string{"detect"}, env, &stdout, &stderr)

		want := "project: " + env.WorkDir + "\nhome: " + env.HomeDir + "\n\n" +
			"Harnesses\n  claude-code: not installed\n  codex: not installed\n\n" +
			"Instructions\n  none\n\n" +
			"Skills\n  none\n\n" +
			"Agents\n  none\n\n" +
			"Hooks\n  none\n\n" +
			"MCP servers\n  none\n\n" +
			"Monorepo\n  none\n\n" +
			"Clashes\n  none\n"
		if code != 0 || stdout.String() != want || stderr.String() != "" {
			t.Errorf("code = %d, stderr = %q, stdout =\n%s\nwant 0, empty,\n%s", code, stderr.String(), stdout.String(), want)
		}
	})

	t.Run("everything found, with clashes, still exits 0 and writes nothing", func(t *testing.T) {
		env := detectEnv(t)
		populate(t, &env)
		before := snapshot(t, env.WorkDir, env.HomeDir, env.AppDir)
		var stdout, stderr bytes.Buffer

		code := cli.Run([]string{"detect"}, env, &stdout, &stderr)

		want := "project: " + env.WorkDir + "\nhome: " + env.HomeDir + "\n\n" +
			"Harnesses\n" +
			"  claude-code: installed, version 2.1.0 (Claude Code), /bin/claude\n" +
			"  codex: not installed\n\n" +
			"Instructions\n" +
			"  AGENTS.md\n" +
			"  CLAUDE.md\n" +
			"  " + filepath.Join("packages", "api", "AGENTS.md") + "\n" +
			"  " + filepath.Join("~", ".claude", "CLAUDE.md") + "\n\n" +
			"Skills\n" +
			"  " + filepath.Join(".agents", "skills") + ": commit, review\n" +
			"  " + filepath.Join(".claude", "skills") + ": deploy\n" +
			"  " + filepath.Join("~", ".claude", "skills") + ": no skills\n\n" +
			"Agents\n" +
			"  " + filepath.Join(".claude", "agents") + ": reviewer.md\n" +
			"  " + filepath.Join("~", ".codex", "agents") + ": planner.toml\n\n" +
			"Hooks\n" +
			"  " + filepath.Join(".claude", "settings.json") + "\n" +
			"  " + filepath.Join("~", ".codex", "config.toml") + "\n\n" +
			"MCP servers\n" +
			"  .mcp.json: context7, github\n" +
			"  " + filepath.Join("~", ".codex", "config.toml") + ": docs\n\n" +
			"Monorepo\n" +
			"  go-work (go.work)\n\n" +
			"Clashes\n" +
			"  CLAUDE.md and AGENTS.md both exist at the project root: Claude Code reads AGENTS.md only when there is no CLAUDE.md.\n" +
			"  .agents/skills and .claude/skills both exist and .claude/skills is not a symlink to .agents/skills: skills are duplicated or split between the two.\n" +
			"  codex is listed in the cooktuff config but the program codex is not installed.\n\n" +
			"Problems\n" +
			"  could not read " + filepath.Join(env.WorkDir, ".claude", "settings.local.json") + ": unexpected end of JSON input\n"
		if code != 0 || stdout.String() != want || stderr.String() != "" {
			t.Errorf("code = %d, stderr = %q, stdout =\n%s\nwant 0, empty,\n%s", code, stderr.String(), stdout.String(), want)
		}
		if after := snapshot(t, env.WorkDir, env.HomeDir, env.AppDir); !maps.Equal(before, after) {
			t.Errorf("detect changed files:\nbefore %v\nafter  %v", before, after)
		}
	})

	t.Run("symlinked skills folder and failing version command", func(t *testing.T) {
		env := detectEnv(t)
		writeFile(t, filepath.Join(env.WorkDir, ".agents", "skills", "commit", "SKILL.md"), "")
		if err := os.Mkdir(filepath.Join(env.WorkDir, ".claude"), 0o755); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join("..", ".agents", "skills")
		// Windows needs a privilege to make a symbolic link.
		if err := os.Symlink("target", filepath.Join(t.TempDir(), "probe")); err != nil {
			t.Skipf("symbolic links are not available: %v", err)
		}
		if err := os.Symlink(target, filepath.Join(env.WorkDir, ".claude", "skills")); err != nil {
			t.Fatal(err)
		}
		env.LookPath = func(program string) (string, error) { return "/bin/" + program, nil }
		env.RunProgram = func(string, ...string) (string, error) { return "", errors.New("exit status 1") }
		var stdout, stderr bytes.Buffer

		code := cli.Run([]string{"detect"}, env, &stdout, &stderr)

		for _, want := range []string{
			"  claude-code: installed, version unknown (exit status 1), /bin/claude\n",
			"  codex: installed, version unknown (exit status 1), /bin/codex\n",
			"  " + filepath.Join(".claude", "skills") + ": symlink to " + target + ", commit\n",
			"Clashes\n  none\n",
		} {
			if !strings.Contains(stdout.String(), want) {
				t.Errorf("stdout has no %q:\n%s", want, stdout.String())
			}
		}
		if code != 0 || stderr.String() != "" {
			t.Errorf("code = %d, stderr = %q; want 0, empty", code, stderr.String())
		}
	})
}

func TestDetectCommandJSON(t *testing.T) {
	t.Run("nothing found has empty arrays, never null", func(t *testing.T) {
		env := detectEnv(t)
		var stdout, stderr bytes.Buffer

		code := cli.Run([]string{"detect", "--json"}, env, &stdout, &stderr)

		if code != 0 || stderr.String() != "" {
			t.Errorf("code = %d, stderr = %q; want 0, empty", code, stderr.String())
		}
		if strings.Contains(stdout.String(), ": null") {
			t.Errorf("stdout contains null:\n%s", stdout.String())
		}
		var got map[string]json.RawMessage
		if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
			t.Fatalf("stdout is not one JSON object: %v\n%s", err, stdout.String())
		}
		for _, key := range []string{"instructions", "mcp_servers", "monorepo", "clashes", "problems"} {
			if string(got[key]) != "[]" {
				t.Errorf("%s = %s, want []", key, got[key])
			}
		}
	})

	t.Run("same data as the plain report", func(t *testing.T) {
		env := detectEnv(t)
		populate(t, &env)
		var stdout, stderr bytes.Buffer

		code := cli.Run([]string{"detect", "--json"}, env, &stdout, &stderr)

		if code != 0 || stderr.String() != "" {
			t.Errorf("code = %d, stderr = %q; want 0, empty", code, stderr.String())
		}
		var got struct {
			Project   string `json:"project"`
			Home      string `json:"home"`
			Harnesses []struct {
				Name      string `json:"name"`
				Installed bool   `json:"installed"`
				Version   string `json:"version"`
			} `json:"harnesses"`
			Skills []struct {
				Path   string   `json:"path"`
				Exists bool     `json:"exists"`
				Skills []string `json:"skills"`
			} `json:"skills"`
			MCPServers []struct {
				Name  string `json:"name"`
				Scope string `json:"scope"`
			} `json:"mcp_servers"`
			Monorepo []struct {
				Kind string `json:"kind"`
			} `json:"monorepo"`
			Clashes []struct {
				Kind string `json:"kind"`
			} `json:"clashes"`
			Problems []string `json:"problems"`
		}
		if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
			t.Fatalf("stdout is not JSON: %v\n%s", err, stdout.String())
		}
		if got.Project != env.WorkDir || got.Home != env.HomeDir {
			t.Errorf("project, home = %q, %q; want %q, %q", got.Project, got.Home, env.WorkDir, env.HomeDir)
		}
		if len(got.Harnesses) != 2 || got.Harnesses[0].Name != "claude-code" || !got.Harnesses[0].Installed ||
			got.Harnesses[0].Version != "2.1.0 (Claude Code)" || got.Harnesses[1].Name != "codex" || got.Harnesses[1].Installed {
			t.Errorf("harnesses = %+v", got.Harnesses)
		}
		if len(got.Skills) != 4 || got.Skills[0].Path != filepath.Join(env.WorkDir, ".agents", "skills") ||
			strings.Join(got.Skills[0].Skills, ",") != "commit,review" || got.Skills[2].Exists {
			t.Errorf("skills = %+v", got.Skills)
		}
		if len(got.MCPServers) != 3 || got.MCPServers[0].Name != "context7" || got.MCPServers[2].Scope != "home" {
			t.Errorf("mcp_servers = %+v", got.MCPServers)
		}
		if len(got.Monorepo) != 1 || got.Monorepo[0].Kind != "go-work" {
			t.Errorf("monorepo = %+v", got.Monorepo)
		}
		if len(got.Clashes) != 3 || got.Clashes[0].Kind != "duplicate_instructions" ||
			got.Clashes[1].Kind != "split_skills" || got.Clashes[2].Kind != "harness_not_installed" {
			t.Errorf("clashes = %+v", got.Clashes)
		}
		if len(got.Problems) != 1 || !strings.HasPrefix(got.Problems[0], "could not read ") {
			t.Errorf("problems = %q", got.Problems)
		}
	})
}

func TestDetectCommandFailures(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		prepare    func(t *testing.T, env *cli.Env)
		wantCode   int
		wantStderr func(env cli.Env) string
	}{
		{
			name:     "unknown argument",
			args:     []string{"detect", "--yaml"},
			wantCode: 2,
			wantStderr: func(cli.Env) string {
				return "cooktuff: detect: unknown argument \"--yaml\"\n"
			},
		},
		{
			name:     "invalid cooktuff config",
			args:     []string{"detect"},
			wantCode: 1,
			prepare: func(t *testing.T, env *cli.Env) {
				writeFile(t, filepath.Join(env.AppDir, "config.toml"), "harnesses = [\"cursor\"]\n")
			},
			wantStderr: func(env cli.Env) string {
				return "cooktuff: config " + filepath.Join(env.AppDir, "config.toml") +
					": harnesses: unknown harness \"cursor\" (supported: claude-code, codex)\n"
			},
		},
		{
			name:     "home folder unknown",
			args:     []string{"detect", "--json"},
			wantCode: 1,
			prepare:  func(_ *testing.T, env *cli.Env) { env.HomeDir = "" },
			wantStderr: func(cli.Env) string {
				return "cooktuff: detect: home folder not found\n"
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := detectEnv(t)
			if tt.prepare != nil {
				tt.prepare(t, &env)
			}
			var stdout, stderr bytes.Buffer

			code := cli.Run(tt.args, env, &stdout, &stderr)

			if want := tt.wantStderr(env); code != tt.wantCode || stdout.String() != "" || stderr.String() != want {
				t.Errorf("code = %d, stdout = %q, stderr = %q; want %d, empty, %q", code, stdout.String(), stderr.String(), tt.wantCode, want)
			}
		})
	}
}
