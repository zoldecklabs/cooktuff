package cli

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/zoldecklabs/cooktuff/internal/config"
	"github.com/zoldecklabs/cooktuff/internal/generate"
)

func init() {
	register(command{
		name:    "sync",
		summary: "Write the files that harnesses read",
		run:     runSync,
	})
}

// noter is an adapter with something to tell the user about what a run
// wrote, for example a step that only they can take in the harness.
type noter interface {
	// Notes returns one line per thing to say, given the actions of the run.
	Notes(actions []generate.Action) []string
}

func runSync(args []string, env Env, stdout, stderr io.Writer) int {
	dryRun := false
	for _, arg := range args {
		if arg != "--dry-run" {
			fmt.Fprintf(stderr, "cooktuff: sync: unknown argument %q\n", arg)
			return exitUsage
		}
		dryRun = true
	}

	paths := config.Paths{
		Global:  config.GlobalFile(env.AppDir),
		Project: config.FindProject(env.WorkDir),
	}
	if paths.Project == "" {
		fmt.Fprintf(stderr, "cooktuff: sync needs a project: no .cooktuff/config.toml found in %s or its parents\n", env.WorkDir)
		return exitError
	}
	cfg, err := config.Load(paths)
	if err != nil {
		fmt.Fprintf(stderr, "cooktuff: %v\n", err)
		return exitError
	}
	// The project config is <root>/.cooktuff/config.toml.
	root := filepath.Dir(filepath.Dir(paths.Project))

	// The always-on adapters take part whatever harnesses are enabled.
	adapters := generate.Always()
	var missing []string
	var noters []noter
	for _, name := range cfg.Harnesses {
		adapter, ok := generate.Lookup(name)
		if !ok {
			missing = append(missing, name)
			continue
		}
		if n, ok := adapter.(noter); ok {
			noters = append(noters, n)
		}
		adapters = append(adapters, adapter)
	}
	var outputs []generate.Output
	wanted := map[string]bool{}
	for _, adapter := range adapters {
		outs, err := adapter.Outputs(cfg, root)
		if err != nil {
			fmt.Fprintf(stderr, "cooktuff: %s: %v\n", adapter.Name(), err)
			return exitError
		}
		outputs = append(outputs, outs...)
		for _, out := range outs {
			wanted[out.Path] = true
		}
	}

	actions, err := generate.Sync(root, outputs, generate.Claimed, dryRun)
	if err != nil {
		fmt.Fprintf(stderr, "cooktuff: %v\n", err)
		return exitError
	}

	for _, name := range missing {
		fmt.Fprintf(stdout, "no adapter yet for %s\n", name)
	}
	counts := map[generate.Op]int{}
	for _, a := range actions {
		counts[a.Op]++
		// A part of a shared file is named after the file.
		target := a.Path
		if a.Part != "" {
			target += " " + a.Part
		}
		switch a.Op {
		case generate.OpUnchanged:
		case generate.OpConflict:
			reason := a.Reason
			// Advice is about an output that is still wanted. One that is
			// not is left alone, and the user has nothing to do.
			if advice := generate.Advice(a.Path); advice != "" && wanted[a.Path] {
				reason += "; " + advice
			}
			fmt.Fprintf(stdout, "%s %s: %s\n", a.Op, target, reason)
		default:
			fmt.Fprintf(stdout, "%s %s\n", a.Op, target)
		}
	}

	if counts[generate.OpUnchanged] == len(actions) {
		fmt.Fprintln(stdout, "nothing to do")
		return exitOK
	}
	var summary []string
	for _, op := range []generate.Op{generate.OpCreate, generate.OpUpdate, generate.OpUnchanged, generate.OpAdopt, generate.OpDelete, generate.OpConflict} {
		if counts[op] > 0 {
			summary = append(summary, fmt.Sprintf("%s %d", op, counts[op]))
		}
	}
	fmt.Fprintf(stdout, "sync: %s\n", strings.Join(summary, ", "))
	if !dryRun {
		for _, n := range noters {
			for _, note := range n.Notes(actions) {
				fmt.Fprintln(stdout, note)
			}
		}
	}
	if counts[generate.OpConflict] > 0 {
		return exitError
	}
	return exitOK
}
