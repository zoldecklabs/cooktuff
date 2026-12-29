// Command cooktuff sets up a working environment for coding agents.
package main

import (
	"os"

	"github.com/zoldecklabs/cooktuff/internal/cli"
)

func main() {
	os.Exit(cli.Run(os.Args[1:], os.Stdout, os.Stderr))
}
