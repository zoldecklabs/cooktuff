package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"slices"

	"github.com/zoldecklabs/cooktuff/internal/compat"
	"github.com/zoldecklabs/cooktuff/internal/config"
	"github.com/zoldecklabs/cooktuff/internal/detect"
)

func init() {
	register(command{
		name:    "doctor",
		summary: "Check harness versions and the setup for known problems",
		run:     runDoctor,
	})
}

// Check statuses.
const (
	statusOK   = "ok"
	statusWarn = "warn"
	statusFail = "fail"
)

// doctorCheck is one thing doctor looked at.
type doctorCheck struct {
	// ID names the kind of check.
	ID      string `json:"id"`
	Status  string `json:"status"`
	Message string `json:"message"`
	// Fix is what the user can do about it, or empty.
	Fix string `json:"fix"`
}

type doctorSummary struct {
	OK   int `json:"ok"`
	Warn int `json:"warn"`
	Fail int `json:"fail"`
}

type doctorReport struct {
	Checks  []doctorCheck `json:"checks"`
	Summary doctorSummary `json:"summary"`
}

func runDoctor(args []string, env Env, stdout, stderr io.Writer) int {
	asJSON := false
	for _, arg := range args {
		if arg != "--json" {
			fmt.Fprintf(stderr, "cooktuff: doctor: unknown argument %q\n", arg)
			return exitUsage
		}
		asJSON = true
	}
	if env.HomeDir == "" {
		fmt.Fprint(stderr, "cooktuff: doctor: home folder not found\n")
		return exitError
	}
	paths := config.Paths{
		Global:  config.GlobalFile(env.AppDir),
		Project: config.FindProject(env.WorkDir),
	}
	cfg, err := config.Load(paths)
	if err != nil {
		fmt.Fprintf(stderr, "cooktuff: %v\n", err)
		return exitError
	}
	lookPath, run := env.LookPath, env.RunProgram
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	if run == nil {
		run = runProgram
	}

	report := diagnose(detect.Detect(env.WorkDir, env.HomeDir, cfg, lookPath, run), cfg, paths.Project)

	if asJSON {
		encoder := json.NewEncoder(stdout)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(report); err != nil {
			fmt.Fprintf(stderr, "cooktuff: doctor: write result: %v\n", err)
			return exitError
		}
	} else {
		for _, c := range report.Checks {
			fmt.Fprintf(stdout, "%-4s  %s\n", c.Status, c.Message)
			if c.Fix != "" {
				fmt.Fprintf(stdout, "      fix: %s\n", c.Fix)
			}
		}
		s := report.Summary
		fmt.Fprintf(stdout, "doctor: %d ok, %d warn, %d fail\n", s.OK, s.Warn, s.Fail)
	}
	if report.Summary.Fail > 0 {
		return exitError
	}
	return exitOK
}

// diagnose turns what detection found into checks. projectConfig is the
// project config file, or empty when there is none.
func diagnose(found detect.Result, cfg config.Config, projectConfig string) doctorReport {
	report := doctorReport{Checks: []doctorCheck{}}
	add := func(id, status, message, fix string) {
		report.Checks = append(report.Checks, doctorCheck{ID: id, Status: status, Message: message, Fix: fix})
		switch status {
		case statusOK:
			report.Summary.OK++
		case statusWarn:
			report.Summary.Warn++
		default:
			report.Summary.Fail++
		}
	}

	for _, h := range found.Harnesses {
		if !h.Installed {
			if slices.Contains(cfg.Harnesses, h.Name) {
				add("harness_installed", statusFail,
					fmt.Sprintf("%s: enabled in the config but the program %s is not installed", h.Name, h.Program),
					fmt.Sprintf("install %s, or remove %s from harnesses in the config", h.Program, h.Name))
			}
			continue
		}
		add("harness_installed", statusOK, fmt.Sprintf("%s: installed at %s", h.Name, h.Path), "")

		if h.Version == "" {
			add("harness_version", statusWarn, fmt.Sprintf("%s: version not read: %s", h.Name, h.VersionError), "")
			continue
		}
		installed, ok := compat.ParseVersion(h.Version)
		if !ok {
			add("harness_version", statusWarn, fmt.Sprintf("%s: version not understood: %q", h.Name, h.Version), "")
			continue
		}
		tooOld := false
		for _, f := range compat.Features(h.Name) {
			// The matrix test keeps every recorded version parseable.
			needed, known := compat.ParseVersion(f.MinVersion)
			if !known || !installed.Less(needed) {
				continue
			}
			tooOld = true
			add("feature_version", statusFail,
				fmt.Sprintf("%s: %s needs version %s or later, installed is %s", h.Name, f.Description, needed, installed),
				"update "+h.Name)
		}
		if !tooOld {
			add("harness_version", statusOK, fmt.Sprintf("%s: version %s meets every known minimum version", h.Name, installed), "")
		}
	}

	for _, c := range found.Clashes {
		// A harness that is enabled but not installed is already a failure above.
		if c.Kind != detect.ClashHarnessNotInstalled {
			add("clash", statusWarn, c.Message, "")
		}
	}
	for _, p := range found.Problems {
		add("problem", statusWarn, p, "")
	}

	if projectConfig == "" {
		add("project_config", statusWarn, "no project config found", "run cooktuff init")
	} else {
		add("project_config", statusOK, "project config: "+projectConfig, "")
	}
	return report
}
