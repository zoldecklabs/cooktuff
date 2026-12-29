// Command cooktuff sets up a working environment for coding agents.
package main

import (
	"fmt"
	"os"

	"github.com/zoldecklabs/cooktuff/internal/cli"
	"github.com/zoldecklabs/cooktuff/internal/config"
)

func main() {
	os.Exit(run())
}

func run() int {
	workDir, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(os.Stderr, "cooktuff: find working folder: %v\n", err)
		return 1
	}
	appDir, err := config.AppDir()
	if err != nil {
		fmt.Fprintf(os.Stderr, "cooktuff: %v\n", err)
		return 1
	}
	// Only detect needs the home folder, and it reports when there is none.
	homeDir, _ := os.UserHomeDir()
	return cli.Run(os.Args[1:], cli.Env{WorkDir: workDir, AppDir: appDir, HomeDir: homeDir}, os.Stdout, os.Stderr)
}
