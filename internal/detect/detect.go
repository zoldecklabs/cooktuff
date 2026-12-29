// Package detect reports which coding-agent harnesses are installed and how
// they are configured. It only reads; it never changes a file.
package detect

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/zoldecklabs/cooktuff/internal/config"
)

// Scopes say where a detected item lives.
const (
	ScopeProject = "project"
	ScopeHome    = "home"
)

// Clash kinds.
const (
	ClashDuplicateInstructions = "duplicate_instructions"
	ClashSplitSkills           = "split_skills"
	ClashHarnessNotInstalled   = "harness_not_installed"
)

// LookPathFunc finds a program on PATH and returns its path.
type LookPathFunc func(program string) (string, error)

// RunFunc runs a program and returns what it printed.
type RunFunc func(program string, args ...string) (string, error)

// Result is everything detection found. Its slices are never nil, so they
// encode as JSON arrays.
type Result struct {
	// Project is the project root that was inspected.
	Project string `json:"project"`
	// Home is the user's home folder.
	Home         string        `json:"home"`
	Harnesses    []Harness     `json:"harnesses"`
	Instructions []Instruction `json:"instructions"`
	Skills       []SkillsDir   `json:"skills"`
	Agents       []AgentsDir   `json:"agents"`
	Hooks        []HookFile    `json:"hooks"`
	MCPServers   []MCPServer   `json:"mcp_servers"`
	Monorepo     []Monorepo    `json:"monorepo"`
	Clashes      []Clash       `json:"clashes"`
	// Problems lists files that exist but could not be read or parsed.
	Problems []string `json:"problems"`
}

// Harness is a coding agent and its installed program.
type Harness struct {
	// Name is the harness name used in the cooktuff config.
	Name      string `json:"name"`
	Program   string `json:"program"`
	Installed bool   `json:"installed"`
	Path      string `json:"path"`
	Version   string `json:"version"`
	// VersionError says why an installed program reported no version.
	VersionError string `json:"version_error"`
}

// Instruction is an instructions file that exists.
type Instruction struct {
	Path  string `json:"path"`
	Scope string `json:"scope"`
	// Nested is true for a project file below the project root.
	Nested bool `json:"nested"`
}

// SkillsDir is a folder where a harness looks for skills.
type SkillsDir struct {
	Path    string `json:"path"`
	Scope   string `json:"scope"`
	Exists  bool   `json:"exists"`
	Symlink bool   `json:"symlink"`
	// Target is where the symlink points, as written in the link.
	Target string   `json:"target"`
	Skills []string `json:"skills"`
}

// AgentsDir is a folder where a harness looks for agent definitions.
type AgentsDir struct {
	Path   string   `json:"path"`
	Scope  string   `json:"scope"`
	Exists bool     `json:"exists"`
	Files  []string `json:"files"`
}

// HookFile is a file that can configure hooks.
type HookFile struct {
	Path   string `json:"path"`
	Scope  string `json:"scope"`
	Exists bool   `json:"exists"`
	Hooks  bool   `json:"hooks"`
}

// MCPServer is a configured MCP server and the file that names it.
type MCPServer struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	Scope string `json:"scope"`
}

// Monorepo is a monorepo marker found at the project root.
type Monorepo struct {
	Kind string `json:"kind"`
	File string `json:"file"`
}

// Clash is a setup that makes harnesses behave in a surprising way.
type Clash struct {
	Kind    string `json:"kind"`
	Message string `json:"message"`
}

var harnessPrograms = []struct{ name, program string }{
	{config.HarnessClaudeCode, "claude"},
	{config.HarnessCodex, "codex"},
}

// Detect inspects the project that contains workDir and the home folder.
// The project root is the folder that holds the cooktuff project config,
// else the nearest folder with .git, else workDir.
func Detect(workDir, homeDir string, cfg config.Config, lookPath LookPathFunc, run RunFunc) Result {
	r := Result{
		Project:      ProjectRoot(workDir),
		Home:         homeDir,
		Harnesses:    harnesses(lookPath, run),
		Instructions: []Instruction{},
		Skills:       []SkillsDir{},
		Agents:       []AgentsDir{},
		Hooks:        []HookFile{},
		MCPServers:   []MCPServer{},
		Monorepo:     []Monorepo{},
		Clashes:      []Clash{},
		Problems:     []string{},
	}
	r.instructions()
	for _, root := range r.roots() {
		for _, name := range []string{".agents", ".claude"} {
			r.Skills = append(r.Skills, skillsDir(filepath.Join(root.dir, name, "skills"), root.scope))
		}
	}
	for _, root := range r.roots() {
		for _, name := range []string{".claude", ".codex"} {
			r.Agents = append(r.Agents, agentsDir(filepath.Join(root.dir, name, "agents"), root.scope))
		}
	}
	r.hooksAndMCPServers()
	r.monorepo()
	r.clashes(cfg)
	return r
}

type root struct{ dir, scope string }

func (r *Result) roots() []root {
	return []root{{r.Project, ScopeProject}, {r.Home, ScopeHome}}
}

// ProjectRoot returns the root of the project that contains workDir: the
// folder that holds the cooktuff project config, else the nearest folder with
// .git, else workDir.
func ProjectRoot(workDir string) string {
	if file := config.FindProject(workDir); file != "" {
		return filepath.Dir(filepath.Dir(file))
	}
	for dir := workDir; ; {
		// A worktree has a .git file instead of a folder.
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return workDir
		}
		dir = parent
	}
}

// Installed returns the names of the harnesses whose program lookPath finds,
// in the order detection reports them.
func Installed(lookPath LookPathFunc) []string {
	names := []string{}
	for _, hp := range harnessPrograms {
		if _, err := lookPath(hp.program); err == nil {
			names = append(names, hp.name)
		}
	}
	return names
}

func harnesses(lookPath LookPathFunc, run RunFunc) []Harness {
	list := make([]Harness, 0, len(harnessPrograms))
	for _, hp := range harnessPrograms {
		h := Harness{Name: hp.name, Program: hp.program}
		if path, err := lookPath(hp.program); err == nil {
			h.Installed, h.Path = true, path
			h.Version, h.VersionError = version(path, run)
		}
		list = append(list, h)
	}
	return list
}

func version(path string, run RunFunc) (version, problem string) {
	out, err := run(path, "--version")
	if err != nil {
		return "", err.Error()
	}
	line, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
	if line = strings.TrimSpace(line); line == "" {
		return "", "no version reported"
	}
	return line, ""
}

func isInstructions(name string) bool {
	return name == "AGENTS.md" || name == "CLAUDE.md"
}

func (r *Result) instructions() {
	for _, name := range []string{"AGENTS.md", "CLAUDE.md"} {
		if path := filepath.Join(r.Project, name); isFile(path) {
			r.Instructions = append(r.Instructions, Instruction{Path: path, Scope: ScopeProject})
		}
	}
	// A folder that cannot be read is skipped: it is not a harness file.
	_ = filepath.WalkDir(r.Project, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if path != r.Project && (strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor") {
				return fs.SkipDir
			}
			return nil
		}
		if isInstructions(d.Name()) && filepath.Dir(path) != r.Project {
			r.Instructions = append(r.Instructions, Instruction{Path: path, Scope: ScopeProject, Nested: true})
		}
		return nil
	})
	for _, rel := range []string{filepath.Join(".claude", "CLAUDE.md"), filepath.Join(".codex", "AGENTS.md")} {
		if path := filepath.Join(r.Home, rel); isFile(path) {
			r.Instructions = append(r.Instructions, Instruction{Path: path, Scope: ScopeHome})
		}
	}
}

func skillsDir(path, scope string) SkillsDir {
	s := SkillsDir{Path: path, Scope: scope, Skills: []string{}}
	info, err := os.Lstat(path)
	if err != nil {
		return s
	}
	s.Exists = true
	if info.Mode()&fs.ModeSymlink != 0 {
		s.Symlink = true
		s.Target, _ = os.Readlink(path)
	}
	entries, _ := os.ReadDir(path)
	for _, entry := range entries {
		if isFile(filepath.Join(path, entry.Name(), "SKILL.md")) {
			s.Skills = append(s.Skills, entry.Name())
		}
	}
	return s
}

func agentsDir(path, scope string) AgentsDir {
	a := AgentsDir{Path: path, Scope: scope, Files: []string{}}
	entries, err := os.ReadDir(path)
	if err != nil {
		return a
	}
	a.Exists = true
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, ".") && isFile(filepath.Join(path, name)) {
			a.Files = append(a.Files, name)
		}
	}
	return a
}

func (r *Result) hooksAndMCPServers() {
	for _, f := range []root{
		{filepath.Join(r.Project, ".claude", "settings.json"), ScopeProject},
		{filepath.Join(r.Project, ".claude", "settings.local.json"), ScopeProject},
		{filepath.Join(r.Home, ".claude", "settings.json"), ScopeHome},
	} {
		settings, exists := parse[map[string]json.RawMessage](r, f.dir, json.Unmarshal)
		_, hooks := settings["hooks"]
		r.Hooks = append(r.Hooks, HookFile{Path: f.dir, Scope: f.scope, Exists: exists, Hooks: hooks})
	}
	hooksFile := filepath.Join(r.Project, ".codex", "hooks.json")
	r.Hooks = append(r.Hooks, HookFile{Path: hooksFile, Scope: ScopeProject, Exists: isFile(hooksFile), Hooks: isFile(hooksFile)})

	mcpFile := filepath.Join(r.Project, ".mcp.json")
	mcp, _ := parse[struct {
		Servers map[string]json.RawMessage `json:"mcpServers"`
	}](r, mcpFile, json.Unmarshal)
	r.addServers(mcp.Servers, mcpFile, ScopeProject)

	for _, root := range r.roots() {
		path := filepath.Join(root.dir, ".codex", "config.toml")
		table, exists := parse[map[string]any](r, path, toml.Unmarshal)
		_, hooks := table["hooks"]
		r.Hooks = append(r.Hooks, HookFile{Path: path, Scope: root.scope, Exists: exists, Hooks: hooks})
		servers, _ := table["mcp_servers"].(map[string]any)
		r.addServers(servers, path, root.scope)
	}
}

func (r *Result) monorepo() {
	add := func(kind, file string) {
		r.Monorepo = append(r.Monorepo, Monorepo{Kind: kind, File: file})
	}
	path := func(file string) string { return filepath.Join(r.Project, file) }

	if isFile(path("go.work")) {
		add("go-work", "go.work")
	}
	if isFile(path("pnpm-workspace.yaml")) {
		add("pnpm-workspace", "pnpm-workspace.yaml")
	}
	pkg, _ := parse[map[string]json.RawMessage](r, path("package.json"), json.Unmarshal)
	if _, ok := pkg["workspaces"]; ok {
		add("package-json-workspaces", "package.json")
	}
	if isFile(path("turbo.json")) {
		add("turborepo", "turbo.json")
	}
	if isFile(path("nx.json")) {
		add("nx", "nx.json")
	}
	cargo, _ := parse[map[string]any](r, path("Cargo.toml"), toml.Unmarshal)
	if _, ok := cargo["workspace"]; ok {
		add("cargo-workspace", "Cargo.toml")
	}
}

func (r *Result) clashes(cfg config.Config) {
	add := func(kind, message string) {
		r.Clashes = append(r.Clashes, Clash{Kind: kind, Message: message})
	}

	// A symlink between the two is one file under two names, so nothing is hidden.
	agents, agentsErr := os.Stat(filepath.Join(r.Project, "AGENTS.md"))
	claude, claudeErr := os.Stat(filepath.Join(r.Project, "CLAUDE.md"))
	if agentsErr == nil && claudeErr == nil && !agents.IsDir() && !claude.IsDir() && !os.SameFile(agents, claude) {
		add(ClashDuplicateInstructions, "CLAUDE.md and AGENTS.md both exist at the project root: Claude Code reads AGENTS.md only when there is no CLAUDE.md.")
	}

	agentsSkills := filepath.Join(r.Project, ".agents", "skills")
	claudeSkills := filepath.Join(r.Project, ".claude", "skills")
	if exists(agentsSkills) && exists(claudeSkills) && !sameFolder(agentsSkills, claudeSkills) {
		add(ClashSplitSkills, ".agents/skills and .claude/skills both exist and .claude/skills is not a symlink to .agents/skills: skills are duplicated or split between the two.")
	}

	for _, h := range r.Harnesses {
		if slices.Contains(cfg.Harnesses, h.Name) && !h.Installed {
			add(ClashHarnessNotInstalled, fmt.Sprintf("%s is listed in the cooktuff config but the program %s is not installed.", h.Name, h.Program))
		}
	}
}

func (r *Result) addServers(servers any, path, scope string) {
	var names []string
	switch servers := servers.(type) {
	case map[string]json.RawMessage:
		names = slices.Sorted(maps.Keys(servers))
	case map[string]any:
		names = slices.Sorted(maps.Keys(servers))
	}
	for _, name := range names {
		r.MCPServers = append(r.MCPServers, MCPServer{Name: name, Path: path, Scope: scope})
	}
}

// parse reads a file into a T. A missing file is not a problem; a file that
// cannot be read or parsed is recorded in r.Problems and yields a zero T.
func parse[T any](r *Result, path string, unmarshal func([]byte, any) error) (value T, exists bool) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return value, false
	}
	if err == nil {
		err = unmarshal(data, &value)
	}
	if err != nil {
		// The path is already in the message.
		var pathErr *fs.PathError
		if errors.As(err, &pathErr) {
			err = pathErr.Err
		}
		r.Problems = append(r.Problems, fmt.Sprintf("could not read %s: %v", path, err))
		var zero T
		return zero, true
	}
	return value, true
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func sameFolder(a, b string) bool {
	resolvedA, errA := filepath.EvalSymlinks(a)
	resolvedB, errB := filepath.EvalSymlinks(b)
	return errA == nil && errB == nil && resolvedA == resolvedB
}
