package cli

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/zoldecklabs/cooktuff/internal/config"
)

func init() {
	register(command{
		name:    "config",
		summary: "Show the effective configuration and where it comes from",
		run: func(_ []string, env Env, stdout, stderr io.Writer) int {
			return runConfig(env, stdout, stderr)
		},
	})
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

	fmt.Fprintf(stdout, "version: %d\nharnesses: %s\nmemory.location: %s\nupdate.check: %t\nskills.builtin: %t\n\n",
		cfg.Version, harnesses, cfg.Memory.Location, cfg.Update.Check, cfg.Skills.Builtin)
	fmt.Fprintf(stdout, "global config: %s\nproject config: %s\n", global, project)
	return exitOK
}
