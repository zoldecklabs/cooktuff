package cli

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/zoldecklabs/cooktuff/internal/config"
	"github.com/zoldecklabs/cooktuff/internal/detect"
)

// enabledByDefault lists the harnesses init turns on when they are installed.
// Codex is accepted in the config, but cooktuff does not set it up yet.
var enabledByDefault = []string{config.HarnessClaudeCode}

func init() {
	register(command{
		name:    "init",
		summary: "Create the project configuration",
		run:     runInit,
	})
}

func runInit(args []string, env Env, stdout, stderr io.Writer) int {
	var harnesses []string
	memory := config.MemoryMachine
	for i := 0; i < len(args); i++ {
		name, value, hasValue := strings.Cut(args[i], "=")
		if name != "--harness" && name != "--memory" {
			fmt.Fprintf(stderr, "cooktuff: init: unknown argument %q\n", args[i])
			return exitUsage
		}
		if !hasValue {
			i++
			if i == len(args) {
				fmt.Fprintf(stderr, "cooktuff: init: %s needs a value\n", name)
				return exitUsage
			}
			value = args[i]
		}

		check := config.CheckHarness
		if name == "--memory" {
			check = config.CheckMemoryLocation
		}
		if err := check(value); err != nil {
			// The check names the config field; the person typed a flag.
			_, reason, _ := strings.Cut(err.Error(), ": ")
			fmt.Fprintf(stderr, "cooktuff: init: %s: %s\n", name, reason)
			return exitUsage
		}
		switch {
		case name == "--memory":
			memory = value
		case !slices.Contains(harnesses, value):
			harnesses = append(harnesses, value)
		}
	}

	file := config.ProjectFile(detect.ProjectRoot(env.WorkDir))
	if _, err := os.Lstat(file); err == nil {
		fmt.Fprintf(stderr, "cooktuff: init: %s already exists, nothing changed\n", file)
		return exitError
	}

	note := ""
	if harnesses == nil {
		lookPath := env.LookPath
		if lookPath == nil {
			lookPath = exec.LookPath
		}
		harnesses = slices.DeleteFunc(detect.Installed(lookPath), func(name string) bool {
			return !slices.Contains(enabledByDefault, name)
		})
		note = " (installed)"
	}

	// The fields that init does not ask about are written with their defaults.
	cfg := config.Default()
	cfg.Harnesses = harnesses
	cfg.Memory.Location = memory
	content, err := config.Render(cfg)
	if err != nil {
		fmt.Fprintf(stderr, "cooktuff: init: %v\n", err)
		return exitError
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		fmt.Fprintf(stderr, "cooktuff: init: create folder: %v\n", err)
		return exitError
	}
	if err := os.WriteFile(file, content, 0o644); err != nil {
		fmt.Fprintf(stderr, "cooktuff: init: write config: %v\n", err)
		return exitError
	}

	list := strings.Join(harnesses, ", ") + note
	if len(harnesses) == 0 {
		list = "none (no supported harness is installed)"
	}
	fmt.Fprintf(stdout, "init: created %s\ninit: harnesses: %s\ninit: memory.location: %s\ninit: next: cooktuff sync\n", file, list, memory)
	return exitOK
}
