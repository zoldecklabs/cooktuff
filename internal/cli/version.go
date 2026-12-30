package cli

import (
	"fmt"
	"io"

	"github.com/zoldecklabs/cooktuff/internal/version"
)

func init() {
	register(command{
		name:    "version",
		summary: "Print the version",
		run: func(_ []string, _ Env, stdout, _ io.Writer) int {
			fmt.Fprintf(stdout, "cooktuff %s\n", version.Version)
			return exitOK
		},
	})
}
