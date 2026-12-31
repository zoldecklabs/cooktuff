// Command cooktuff sets up a working environment for coding agents.
package main

import (
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/zoldecklabs/cooktuff/internal/adapter/claudecode"
	"github.com/zoldecklabs/cooktuff/internal/cli"
	"github.com/zoldecklabs/cooktuff/internal/config"
	"github.com/zoldecklabs/cooktuff/internal/generate"
	"github.com/zoldecklabs/cooktuff/internal/skills"
	"github.com/zoldecklabs/cooktuff/internal/update"
	"github.com/zoldecklabs/cooktuff/internal/version"
)

func main() {
	os.Exit(run())
}

func run() int {
	generate.Register(claudecode.Adapter{})
	generate.RegisterAlways(skills.Adapter{})

	// A harness runs the hook command at every session start. Whatever is
	// wrong with the surroundings, it must say nothing and not fail, or the
	// session shows an error the user cannot act on.
	isHook := len(os.Args) > 1 && os.Args[1] == "hook"

	workDir, err := os.Getwd()
	if err != nil {
		if isHook {
			return 0
		}
		fmt.Fprintf(os.Stderr, "cooktuff: find working folder: %v\n", err)
		return 1
	}
	appDir, err := config.AppDir()
	if err != nil {
		if isHook {
			return 0
		}
		fmt.Fprintf(os.Stderr, "cooktuff: %v\n", err)
		return 1
	}
	// Only detect needs the home folder, and it reports when there is none.
	homeDir, _ := os.UserHomeDir()
	env := cli.Env{
		WorkDir:         workDir,
		AppDir:          appDir,
		HomeDir:         homeDir,
		Stdin:           os.Stdin,
		StdinIsTerminal: isTerminal(os.Stdin),
		Now:             time.Now,
		Update: &cli.Update{
			Version:          version.Version,
			Client:           http.DefaultClient,
			BaseURL:          update.DefaultBaseURL,
			Now:              time.Now,
			Getenv:           os.Getenv,
			StderrIsTerminal: isTerminal(os.Stderr),
		},
	}
	return cli.Run(os.Args[1:], env, os.Stdout, os.Stderr)
}

// isTerminal reports whether f is a character device. That also holds for
// /dev/null, where a notice is harmless.
func isTerminal(f *os.File) bool {
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}
