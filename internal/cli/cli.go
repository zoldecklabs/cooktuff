// Package cli implements the cooktuff command line.
package cli

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"
)

// command is one subcommand. Each command registers itself from its own
// file, so adding one changes no shared code.
type command struct {
	name    string
	summary string
	run     func(args []string, env Env, stdout, stderr io.Writer) int
}

var commands = map[string]command{}

func register(c command) { commands[c.name] = c }

func usage() string {
	var b strings.Builder
	b.WriteString("Usage: cooktuff <command>\n\nCommands:\n")
	for _, name := range slices.Sorted(maps.Keys(commands)) {
		fmt.Fprintf(&b, "  %-9s %s\n", name, commands[name].summary)
	}
	return b.String()
}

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
	// Stdin is the standard input. Nil means there is none.
	Stdin io.Reader
	// StdinIsTerminal is true when a person types the standard input, so
	// no command reads an entry body from it.
	StdinIsTerminal bool
	// Now is the clock that dates memory entries. Nil means time.Now.
	Now func() time.Time
}

// Run executes the command line and returns the process exit code.
func Run(args []string, env Env, stdout, stderr io.Writer) (code int) {
	defer func() { noticeUpdate(args, code, env, stderr) }()

	if len(args) == 0 {
		fmt.Fprint(stderr, usage())
		return exitUsage
	}

	switch args[0] {
	case "--version":
		args = []string{"version"}
	case "help", "--help", "-h":
		fmt.Fprint(stdout, usage())
		return exitOK
	}

	c, ok := commands[args[0]]
	if !ok {
		fmt.Fprintf(stderr, "cooktuff: unknown command %q\n\n%s", args[0], usage())
		return exitUsage
	}
	return c.run(args[1:], env, stdout, stderr)
}
