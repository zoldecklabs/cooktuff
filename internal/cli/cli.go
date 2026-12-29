// Package cli implements the cooktuff command line.
package cli

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/zoldecklabs/cooktuff/internal/config"
	"github.com/zoldecklabs/cooktuff/internal/version"
)

const usage = `Usage: cooktuff <command>

Commands:
  config    Show the effective configuration and where it comes from
  detect    Report installed harnesses and existing setup
  doctor    Check harness versions and the setup for known problems
  init      Create the project configuration
  sync      Write the files that harnesses read
  update    Show newer releases and how to update
  version   Print the version
`

const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2
)

// Env is what the command line needs to know about its surroundings.
type Env struct {
	// WorkDir is the folder the command runs in.
	WorkDir string
	// AppDir is the per-user folder for global config and machine memory.
	AppDir string
	// HomeDir is the user's home folder.
	HomeDir string
	// LookPath finds a program on PATH. Nil means exec.LookPath.
	LookPath func(program string) (string, error)
	// RunProgram runs a program and returns what it printed. Nil means the
	// program is really run.
	RunProgram func(program string, args ...string) (string, error)
	// Update is what the update check needs. Nil turns the check off.
	Update *Update
}

// Run executes the command line and returns the process exit code.
func Run(args []string, env Env, stdout, stderr io.Writer) (code int) {
	defer func() { noticeUpdate(args, code, env, stderr) }()

	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}

	switch args[0] {
	case "config":
		return runConfig(env, stdout, stderr)
	case "detect":
		return runDetect(args[1:], env, stdout, stderr)
	case "doctor":
		return runDoctor(args[1:], env, stdout, stderr)
	case "init":
		return runInit(args[1:], env, stdout, stderr)
	case "sync":
		return runSync(args[1:], env, stdout, stderr)
	case "update":
		return runUpdate(env, stdout, stderr)
	case "version", "--version":
		fmt.Fprintf(stdout, "cooktuff %s\n", version.Version)
		return exitOK
	case "help", "--help", "-h":
		fmt.Fprint(stdout, usage)
		return exitOK
	default:
		fmt.Fprintf(stderr, "cooktuff: unknown command %q\n\n%s", args[0], usage)
		return exitUsage
	}
}

func runConfig(env Env, stdout, stderr io.Writer) int {
	paths := config.Paths{
		Global:  config.GlobalFile(env.AppDir),
		Project: config.FindProject(env.WorkDir),
	}
	cfg, err := config.Load(paths)
	if err != nil {
		fmt.Fprintf(stderr, "cooktuff: %v\n", err)
		return exitError
	}

	harnesses := "none"
	if len(cfg.Harnesses) > 0 {
		harnesses = strings.Join(cfg.Harnesses, ", ")
	}
	global := paths.Global
	if _, err := os.Stat(global); err != nil {
		global += " (not found)"
	}
	project := "none"
	if paths.Project != "" {
		project = paths.Project
	}

	fmt.Fprintf(stdout, "version: %d\nharnesses: %s\nmemory.location: %s\nupdate.check: %t\n\n", cfg.Version, harnesses, cfg.Memory.Location, cfg.Update.Check)
	fmt.Fprintf(stdout, "global config: %s\nproject config: %s\n", global, project)
	return exitOK
}
