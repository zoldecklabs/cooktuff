package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/zoldecklabs/cooktuff/internal/config"
	"github.com/zoldecklabs/cooktuff/internal/detect"
)

func init() {
	register(command{
		name:    "detect",
		summary: "Report installed harnesses and existing setup",
		run:     runDetect,
	})
}

// A harness that hangs on --version must not hang detection.
const programTimeout = 5 * time.Second

func runDetect(args []string, env Env, stdout, stderr io.Writer) int {
	asJSON := false
	for _, arg := range args {
		if arg != "--json" {
			fmt.Fprintf(stderr, "cooktuff: detect: unknown argument %q\n", arg)
			return exitUsage
		}
		asJSON = true
	}
	if env.HomeDir == "" {
		fmt.Fprint(stderr, "cooktuff: detect: home folder not found\n")
		return exitError
	}
	cfg, err := config.Load(config.Paths{
		Global:  config.GlobalFile(env.AppDir),
		Project: config.FindProject(env.WorkDir),
	})
	if err != nil {
		fmt.Fprintf(stderr, "cooktuff: %v\n", err)
		return exitError
	}
	lookPath, run := env.LookPath, env.RunProgram
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	if run == nil {
		run = runProgram
	}

	result := detect.Detect(env.WorkDir, env.HomeDir, cfg, lookPath, run)

	if asJSON {
		encoder := json.NewEncoder(stdout)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(result); err != nil {
			fmt.Fprintf(stderr, "cooktuff: detect: write result: %v\n", err)
			return exitError
		}
		return exitOK
	}
	fmt.Fprint(stdout, detectReport(result))
	return exitOK
}

func runProgram(program string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), programTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, program, args...).Output()
	return string(out), err
}

// detectReport renders the result as plain text.
func detectReport(r detect.Result) string {
	// label shortens a path to how a person names it: relative to the
	// project, or to the home folder as ~.
	label := func(path, scope string) string {
		base, prefix := r.Project, ""
		if scope == detect.ScopeHome {
			base, prefix = r.Home, "~"
		}
		rel, err := filepath.Rel(base, path)
		if err != nil {
			return path
		}
		return filepath.Join(prefix, rel)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "project: %s\nhome: %s\n", r.Project, r.Home)
	section := func(title string, lines []string) {
		if len(lines) == 0 {
			lines = []string{"none"}
		}
		fmt.Fprintf(&b, "\n%s\n  %s\n", title, strings.Join(lines, "\n  "))
	}

	var lines []string
	for _, h := range r.Harnesses {
		switch {
		case !h.Installed:
			lines = append(lines, h.Name+": not installed")
		case h.Version == "":
			lines = append(lines, fmt.Sprintf("%s: installed, version unknown (%s), %s", h.Name, h.VersionError, h.Path))
		default:
			lines = append(lines, fmt.Sprintf("%s: installed, version %s, %s", h.Name, h.Version, h.Path))
		}
	}
	section("Harnesses", lines)

	lines = nil
	for _, i := range r.Instructions {
		lines = append(lines, label(i.Path, i.Scope))
	}
	section("Instructions", lines)

	lines = nil
	for _, s := range r.Skills {
		if !s.Exists {
			continue
		}
		line := label(s.Path, s.Scope) + ": "
		if s.Symlink {
			line += "symlink to " + s.Target + ", "
		}
		if len(s.Skills) == 0 {
			line += "no skills"
		}
		lines = append(lines, line+strings.Join(s.Skills, ", "))
	}
	section("Skills", lines)

	lines = nil
	for _, a := range r.Agents {
		if len(a.Files) > 0 {
			lines = append(lines, label(a.Path, a.Scope)+": "+strings.Join(a.Files, ", "))
		}
	}
	section("Agents", lines)

	lines = nil
	for _, h := range r.Hooks {
		if h.Hooks {
			lines = append(lines, label(h.Path, h.Scope))
		}
	}
	section("Hooks", lines)

	lines = nil
	last := ""
	for _, s := range r.MCPServers {
		if s.Path != last {
			lines = append(lines, label(s.Path, s.Scope)+": "+s.Name)
			last = s.Path
			continue
		}
		lines[len(lines)-1] += ", " + s.Name
	}
	section("MCP servers", lines)

	lines = nil
	for _, m := range r.Monorepo {
		lines = append(lines, fmt.Sprintf("%s (%s)", m.Kind, m.File))
	}
	section("Monorepo", lines)

	lines = nil
	for _, c := range r.Clashes {
		lines = append(lines, c.Message)
	}
	section("Clashes", lines)

	if len(r.Problems) > 0 {
		section("Problems", r.Problems)
	}
	return b.String()
}
