package detect_test

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/zoldecklabs/cooktuff/internal/config"
	"github.com/zoldecklabs/cooktuff/internal/detect"
)

// write creates files below root. A name that ends in "/" makes a folder.
func write(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if strings.HasSuffix(name, "/") {
			if err := os.MkdirAll(path, 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// symlink creates a symbolic link. It skips the test where the system cannot
// make one, such as Windows without the privilege.
func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink("target", filepath.Join(t.TempDir(), "probe")); err != nil {
		t.Skipf("symbolic links are not available: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func noPrograms(string) (string, error) { return "", exec.ErrNotFound }

func noRun(string, ...string) (string, error) { return "", errors.New("unexpected run") }

// installed returns a lookup that finds the named programs in /bin.
func installed(programs ...string) detect.LookPathFunc {
	return func(program string) (string, error) {
		for _, p := range programs {
			if p == program {
				return "/bin/" + program, nil
			}
		}
		return "", exec.ErrNotFound
	}
}

// detectIn runs detection on a project and a home folder with no programs.
func detectIn(project, home string) detect.Result {
	return detect.Detect(project, home, config.Default(), noPrograms, noRun)
}

func check(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s =\n  %+v\nwant\n  %+v", what, got, want)
	}
}

func TestDetectProject(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string
		want  string // relative to the temporary root
	}{
		{
			name:  "folder that holds the cooktuff config wins over a nearer git folder",
			files: map[string]string{".cooktuff/config.toml": "", "a/.git/": "", "a/b/": ""},
			want:  ".",
		},
		{
			name:  "nearest git folder when there is no cooktuff config",
			files: map[string]string{".git/": "", "a/.git/": "", "a/b/": ""},
			want:  "a",
		},
		{
			name:  "git worktree marker file counts as a git folder",
			files: map[string]string{"a/.git": "gitdir: elsewhere\n", "a/b/": ""},
			want:  "a",
		},
		{
			name:  "working folder when nothing is found",
			files: map[string]string{"a/b/": ""},
			want:  "a/b",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			write(t, root, tt.files)
			home := t.TempDir()

			got := detectIn(filepath.Join(root, "a", "b"), home)

			check(t, "project", got.Project, filepath.Join(root, filepath.FromSlash(tt.want)))
			check(t, "home", got.Home, home)
		})
	}
}

func TestDetectHarnesses(t *testing.T) {
	type output struct {
		text string
		err  error
	}
	tests := []struct {
		name     string
		programs []string
		outputs  map[string]output
		want     []detect.Harness
	}{
		{
			name: "nothing installed",
			want: []detect.Harness{
				{Name: "claude-code", Program: "claude"},
				{Name: "codex", Program: "codex"},
			},
		},
		{
			name:     "installed with versions",
			programs: []string{"claude", "codex"},
			outputs: map[string]output{
				"/bin/claude": {text: "2.1.0 (Claude Code)\n"},
				"/bin/codex":  {text: "codex-cli 0.50.0\nextra line\n"},
			},
			want: []detect.Harness{
				{Name: "claude-code", Program: "claude", Installed: true, Path: "/bin/claude", Version: "2.1.0 (Claude Code)"},
				{Name: "codex", Program: "codex", Installed: true, Path: "/bin/codex", Version: "codex-cli 0.50.0"},
			},
		},
		{
			name:     "version command fails or prints nothing",
			programs: []string{"claude", "codex"},
			outputs: map[string]output{
				"/bin/claude": {err: errors.New("exit status 1")},
				"/bin/codex":  {text: " \n"},
			},
			want: []detect.Harness{
				{Name: "claude-code", Program: "claude", Installed: true, Path: "/bin/claude", VersionError: "exit status 1"},
				{Name: "codex", Program: "codex", Installed: true, Path: "/bin/codex", VersionError: "no version reported"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			run := func(program string, args ...string) (string, error) {
				if !reflect.DeepEqual(args, []string{"--version"}) {
					t.Errorf("run %s with %q, want [--version]", program, args)
				}
				out, ok := tt.outputs[program]
				if !ok {
					t.Errorf("unexpected run of %s", program)
				}
				return out.text, out.err
			}

			got := detect.Detect(t.TempDir(), t.TempDir(), config.Default(), installed(tt.programs...), run)

			check(t, "harnesses", got.Harnesses, tt.want)
		})
	}
}

func TestDetectInstructions(t *testing.T) {
	project, home := t.TempDir(), t.TempDir()
	write(t, project, map[string]string{
		".git/AGENTS.md":            "",
		"AGENTS.md":                 "",
		"CLAUDE.md":                 "",
		"packages/api/AGENTS.md":    "",
		"packages/web/CLAUDE.md":    "",
		"packages/web/README.md":    "",
		"node_modules/x/AGENTS.md":  "",
		"vendor/x/CLAUDE.md":        "",
		".hidden/AGENTS.md":         "",
		"packages/.cache/AGENTS.md": "",
	})
	write(t, home, map[string]string{".claude/CLAUDE.md": "", ".codex/AGENTS.md": ""})

	got := detectIn(project, home)

	check(t, "instructions", got.Instructions, []detect.Instruction{
		{Path: filepath.Join(project, "AGENTS.md"), Scope: "project"},
		{Path: filepath.Join(project, "CLAUDE.md"), Scope: "project"},
		{Path: filepath.Join(project, "packages", "api", "AGENTS.md"), Scope: "project", Nested: true},
		{Path: filepath.Join(project, "packages", "web", "CLAUDE.md"), Scope: "project", Nested: true},
		{Path: filepath.Join(home, ".claude", "CLAUDE.md"), Scope: "home"},
		{Path: filepath.Join(home, ".codex", "AGENTS.md"), Scope: "home"},
	})
}

func TestDetectSkills(t *testing.T) {
	project, home := t.TempDir(), t.TempDir()
	write(t, project, map[string]string{
		".agents/skills/review/SKILL.md": "",
		".agents/skills/commit/SKILL.md": "",
		".agents/skills/notes/README.md": "",
		".agents/skills/loose.md":        "",
	})
	symlink(t, filepath.Join("..", ".agents", "skills"), filepath.Join(project, ".claude", "skills"))
	write(t, home, map[string]string{".claude/skills/": ""})

	got := detectIn(project, home)

	check(t, "skills", got.Skills, []detect.SkillsDir{
		{Path: filepath.Join(project, ".agents", "skills"), Scope: "project", Exists: true, Skills: []string{"commit", "review"}},
		{
			Path: filepath.Join(project, ".claude", "skills"), Scope: "project", Exists: true,
			Symlink: true, Target: filepath.Join("..", ".agents", "skills"), Skills: []string{"commit", "review"},
		},
		{Path: filepath.Join(home, ".agents", "skills"), Scope: "home", Skills: []string{}},
		{Path: filepath.Join(home, ".claude", "skills"), Scope: "home", Exists: true, Skills: []string{}},
	})
}

func TestDetectAgents(t *testing.T) {
	project, home := t.TempDir(), t.TempDir()
	write(t, project, map[string]string{
		".claude/agents/reviewer.md": "",
		".claude/agents/builder.md":  "",
		".claude/agents/.DS_Store":   "",
		".claude/agents/drafts/x.md": "",
		".codex/agents/":             "",
	})
	write(t, home, map[string]string{".codex/agents/planner.toml": ""})

	got := detectIn(project, home)

	check(t, "agents", got.Agents, []detect.AgentsDir{
		{Path: filepath.Join(project, ".claude", "agents"), Scope: "project", Exists: true, Files: []string{"builder.md", "reviewer.md"}},
		{Path: filepath.Join(project, ".codex", "agents"), Scope: "project", Exists: true, Files: []string{}},
		{Path: filepath.Join(home, ".claude", "agents"), Scope: "home", Files: []string{}},
		{Path: filepath.Join(home, ".codex", "agents"), Scope: "home", Exists: true, Files: []string{"planner.toml"}},
	})
}

func TestDetectHooksAndMCPServers(t *testing.T) {
	project, home := t.TempDir(), t.TempDir()
	write(t, project, map[string]string{
		".claude/settings.json":       `{"hooks": {"Stop": []}}`,
		".claude/settings.local.json": `{"permissions": {}}`,
		".codex/hooks.json":           `{}`,
		".codex/config.toml":          "model = \"x\"\n[mcp_servers.linear]\ncommand = \"linear\"\n",
		".mcp.json":                   `{"mcpServers": {"github": {}, "context7": {}}}`,
	})
	write(t, home, map[string]string{
		".codex/config.toml": "[hooks]\n[mcp_servers.docs]\ncommand = \"docs\"\n[mcp_servers.browser]\ncommand = \"b\"\n",
	})

	got := detectIn(project, home)

	check(t, "hooks", got.Hooks, []detect.HookFile{
		{Path: filepath.Join(project, ".claude", "settings.json"), Scope: "project", Exists: true, Hooks: true},
		{Path: filepath.Join(project, ".claude", "settings.local.json"), Scope: "project", Exists: true},
		{Path: filepath.Join(home, ".claude", "settings.json"), Scope: "home"},
		{Path: filepath.Join(project, ".codex", "hooks.json"), Scope: "project", Exists: true, Hooks: true},
		{Path: filepath.Join(project, ".codex", "config.toml"), Scope: "project", Exists: true},
		{Path: filepath.Join(home, ".codex", "config.toml"), Scope: "home", Exists: true, Hooks: true},
	})
	check(t, "mcp servers", got.MCPServers, []detect.MCPServer{
		{Name: "context7", Path: filepath.Join(project, ".mcp.json"), Scope: "project"},
		{Name: "github", Path: filepath.Join(project, ".mcp.json"), Scope: "project"},
		{Name: "linear", Path: filepath.Join(project, ".codex", "config.toml"), Scope: "project"},
		{Name: "browser", Path: filepath.Join(home, ".codex", "config.toml"), Scope: "home"},
		{Name: "docs", Path: filepath.Join(home, ".codex", "config.toml"), Scope: "home"},
	})
	check(t, "problems", got.Problems, []string{})
}

func TestDetectMonorepo(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string
		want  []detect.Monorepo
	}{
		{name: "none", files: map[string]string{"go.mod": ""}, want: []detect.Monorepo{}},
		{name: "go.work", files: map[string]string{"go.work": ""}, want: []detect.Monorepo{{Kind: "go-work", File: "go.work"}}},
		{
			name:  "pnpm workspace",
			files: map[string]string{"pnpm-workspace.yaml": ""},
			want:  []detect.Monorepo{{Kind: "pnpm-workspace", File: "pnpm-workspace.yaml"}},
		},
		{
			name:  "package.json with workspaces",
			files: map[string]string{"package.json": `{"workspaces": ["packages/*"]}`},
			want:  []detect.Monorepo{{Kind: "package-json-workspaces", File: "package.json"}},
		},
		{name: "package.json without workspaces", files: map[string]string{"package.json": `{"name": "x"}`}, want: []detect.Monorepo{}},
		{name: "turbo.json", files: map[string]string{"turbo.json": "{}"}, want: []detect.Monorepo{{Kind: "turborepo", File: "turbo.json"}}},
		{name: "nx.json", files: map[string]string{"nx.json": "{}"}, want: []detect.Monorepo{{Kind: "nx", File: "nx.json"}}},
		{
			name:  "Cargo.toml with workspace table",
			files: map[string]string{"Cargo.toml": "[workspace]\nmembers = [\"a\"]\n"},
			want:  []detect.Monorepo{{Kind: "cargo-workspace", File: "Cargo.toml"}},
		},
		{name: "Cargo.toml without workspace table", files: map[string]string{"Cargo.toml": "[package]\nname = \"x\"\n"}, want: []detect.Monorepo{}},
		{
			name:  "several at once keep a fixed order",
			files: map[string]string{"turbo.json": "{}", "pnpm-workspace.yaml": "", "package.json": `{"workspaces": []}`},
			want: []detect.Monorepo{
				{Kind: "pnpm-workspace", File: "pnpm-workspace.yaml"},
				{Kind: "package-json-workspaces", File: "package.json"},
				{Kind: "turborepo", File: "turbo.json"},
			},
		},
		{name: "only at the project root", files: map[string]string{"sub/go.work": ""}, want: []detect.Monorepo{}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			project := t.TempDir()
			write(t, project, tt.files)

			got := detectIn(project, t.TempDir())

			check(t, "monorepo", got.Monorepo, tt.want)
			check(t, "problems", got.Problems, []string{})
		})
	}
}

func TestDetectClashes(t *testing.T) {
	const (
		instructions = "CLAUDE.md and AGENTS.md both exist at the project root: Claude Code reads AGENTS.md only when there is no CLAUDE.md."
		skills       = ".agents/skills and .claude/skills both exist and .claude/skills is not a symlink to .agents/skills: skills are duplicated or split between the two."
	)
	tests := []struct {
		name      string
		files     map[string]string
		links     map[string]string // link (relative to project) -> target
		harnesses []string
		programs  []string
		want      []detect.Clash
	}{
		{name: "nothing clashes", files: map[string]string{"AGENTS.md": "", ".agents/skills/a/SKILL.md": ""}, want: []detect.Clash{}},
		{
			name:  "both instruction files at the root",
			files: map[string]string{"AGENTS.md": "a", "CLAUDE.md": "c"},
			want:  []detect.Clash{{Kind: "duplicate_instructions", Message: instructions}},
		},
		{
			name:  "one instruction file is a symlink to the other",
			files: map[string]string{"AGENTS.md": "a"},
			links: map[string]string{"CLAUDE.md": "AGENTS.md"},
			want:  []detect.Clash{},
		},
		{
			name:  "instruction files only clash at the root",
			files: map[string]string{"AGENTS.md": "", "sub/CLAUDE.md": ""},
			want:  []detect.Clash{},
		},
		{
			name:  "two separate skills folders",
			files: map[string]string{".agents/skills/a/SKILL.md": "", ".claude/skills/b/SKILL.md": ""},
			want:  []detect.Clash{{Kind: "split_skills", Message: skills}},
		},
		{
			name:  "claude skills is a symlink to agents skills",
			files: map[string]string{".agents/skills/a/SKILL.md": ""},
			links: map[string]string{".claude/skills": "../.agents/skills"},
			want:  []detect.Clash{},
		},
		{
			name:  "claude skills is a symlink to somewhere else",
			files: map[string]string{".agents/skills/a/SKILL.md": "", "other/b/SKILL.md": ""},
			links: map[string]string{".claude/skills": "../other"},
			want:  []detect.Clash{{Kind: "split_skills", Message: skills}},
		},
		{
			name:      "configured harness is not installed",
			harnesses: []string{"claude-code", "codex"},
			programs:  []string{"claude"},
			want: []detect.Clash{{
				Kind:    "harness_not_installed",
				Message: "codex is listed in the cooktuff config but the program codex is not installed.",
			}},
		},
		{
			name:     "installed harness that is not configured is fine",
			programs: []string{"claude"},
			want:     []detect.Clash{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			project := t.TempDir()
			write(t, project, tt.files)
			for link, target := range tt.links {
				symlink(t, filepath.FromSlash(target), filepath.Join(project, filepath.FromSlash(link)))
			}
			cfg := config.Default()
			cfg.Harnesses = tt.harnesses
			run := func(string, ...string) (string, error) { return "1.0.0\n", nil }

			got := detect.Detect(project, t.TempDir(), cfg, installed(tt.programs...), run)

			check(t, "clashes", got.Clashes, tt.want)
		})
	}
}

func TestDetectReportsUnreadableFilesAndContinues(t *testing.T) {
	project, home := t.TempDir(), t.TempDir()
	write(t, project, map[string]string{
		"AGENTS.md":             "",
		".claude/settings.json": `{"hooks": `,
		".mcp.json":             `[]`,
		".codex/config.toml":    "mcp_servers = \n",
		"package.json":          `{`,
		"Cargo.toml":            "[workspace\n",
	})
	write(t, home, map[string]string{".claude/settings.json": `{"hooks": {}}`})

	got := detectIn(project, home)

	wantFiles := []string{
		filepath.Join(project, ".claude", "settings.json"),
		filepath.Join(project, ".mcp.json"),
		filepath.Join(project, ".codex", "config.toml"),
		filepath.Join(project, "package.json"),
		filepath.Join(project, "Cargo.toml"),
	}
	if len(got.Problems) != len(wantFiles) {
		t.Fatalf("problems = %q, want one for each of %q", got.Problems, wantFiles)
	}
	for i, file := range wantFiles {
		prefix := "could not read " + file + ": "
		reason := strings.TrimPrefix(got.Problems[i], prefix)
		if reason == got.Problems[i] || reason == "" || strings.Contains(reason, "\n") {
			t.Errorf("problem %d = %q, want %q followed by a one-line reason", i, got.Problems[i], prefix)
		}
	}

	check(t, "instructions", got.Instructions, []detect.Instruction{{Path: filepath.Join(project, "AGENTS.md"), Scope: "project"}})
	check(t, "malformed settings file", got.Hooks[0], detect.HookFile{Path: wantFiles[0], Scope: "project", Exists: true})
	check(t, "home settings file", got.Hooks[2], detect.HookFile{Path: filepath.Join(home, ".claude", "settings.json"), Scope: "home", Exists: true, Hooks: true})
	check(t, "mcp servers", got.MCPServers, []detect.MCPServer{})
	check(t, "monorepo", got.Monorepo, []detect.Monorepo{})
}

func TestDetectEmptyResultHasNoNullInJSON(t *testing.T) {
	got := detectIn(t.TempDir(), t.TempDir())

	data, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), ":null") {
		t.Errorf("JSON contains null: %s", data)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"project", "home", "harnesses", "instructions", "skills", "agents", "hooks", "mcp_servers", "monorepo", "clashes", "problems"} {
		if _, ok := keys[key]; !ok {
			t.Errorf("JSON has no %q key: %s", key, data)
		}
	}
}

func TestProjectRoot(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{".git/": "", "a/b/": ""})

	check(t, "project root", detect.ProjectRoot(filepath.Join(root, "a", "b")), root)
}

func TestInstalled(t *testing.T) {
	tests := []struct {
		name     string
		programs []string
		want     []string
	}{
		{name: "nothing installed", want: []string{}},
		{name: "claude only", programs: []string{"claude"}, want: []string{"claude-code"}},
		{name: "codex only", programs: []string{"codex"}, want: []string{"codex"}},
		{name: "both, in a fixed order", programs: []string{"codex", "claude"}, want: []string{"claude-code", "codex"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lookPath := func(program string) (string, error) {
				for _, p := range tt.programs {
					if p == program {
						return "/bin/" + program, nil
					}
				}
				return "", exec.ErrNotFound
			}

			got := detect.Installed(lookPath)

			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Installed() = %#v, want %#v", got, tt.want)
			}
		})
	}
}
