// Package cli implements the cooktuff command line.
package cli

import (
	"fmt"
	"io"

	"github.com/zoldecklabs/cooktuff/internal/version"
)

const usage = `Usage: cooktuff <command>

Commands:
  version   Print the version
`

const (
	exitOK    = 0
	exitUsage = 2
)

// Run executes the command line and returns the process exit code.
func Run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}

	switch args[0] {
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
