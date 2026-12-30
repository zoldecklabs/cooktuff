package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/rogpeppe/go-internal/testscript"
)

// Versions the fake harnesses print. Both meet every minimum version in the
// compatibility matrix, so doctor has nothing to report about them.
const (
	fakeClaudeVersion = "2.1.300 (Claude Code)"
	fakeCodexVersion  = "codex-cli 0.130.0"
)

// TestMain makes the test binary act as cooktuff, claude, or codex when it
// is run under one of those names. Scripts therefore run the real main, and
// the fake harnesses need no shell, which Windows does not have.
func TestMain(m *testing.M) {
	testscript.Main(m, map[string]func(){
		"cooktuff": main,
		"claude":   func() { fmt.Println(fakeClaudeVersion) },
		"codex":    func() { fmt.Println(fakeCodexVersion) },
	})
}

// TestScripts runs every user flow in testdata/script against the real
// program.
func TestScripts(t *testing.T) {
	// testscript.Main put the folder with the three programs first on PATH.
	// Each program gets a folder of its own here, so a script's PATH can hold
	// cooktuff alone or cooktuff with the harnesses it asks for.
	all, _, _ := strings.Cut(os.Getenv("PATH"), string(filepath.ListSeparator))
	programs := map[string]string{}
	for _, name := range []string{"cooktuff", "claude", "codex"} {
		dir := filepath.Join(t.TempDir(), name)
		if err := copyProgram(all, dir, name); err != nil {
			t.Fatal(err)
		}
		programs[name] = dir
	}

	testscript.Run(t, testscript.Params{
		Dir:                 filepath.Join("testdata", "script"),
		RequireExplicitExec: true,
		RequireUniqueNames:  true,
		Setup:               func(env *testscript.Env) error { return isolate(env, programs["cooktuff"]) },
		Cmds: map[string]func(ts *testscript.TestScript, neg bool, args []string){
			"exitcode":  cmdExitCode,
			"harness":   func(ts *testscript.TestScript, neg bool, args []string) { cmdHarness(ts, neg, args, programs) },
			"linkto":    cmdLinkTo,
			"validjson": cmdValidJSON,
		},
	})
}

// isolate keeps a script away from the developer's machine. The script gets
// its own home and application folders, starts in an empty project folder,
// and finds only cooktuff on PATH, so no installed harness can be seen or run.
func isolate(env *testscript.Env, cooktuffDir string) error {
	home := filepath.Join(env.WorkDir, "home")
	project := filepath.Join(env.WorkDir, "project")
	appData := filepath.Join(home, "AppData", "Roaming")
	xdgConfig := filepath.Join(home, ".config")
	for _, dir := range []string{project, appData, xdgConfig} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create folder: %w", err)
		}
	}

	env.Cd = project
	env.Setenv("CONFIG", filepath.Join(project, ".cooktuff", "config.toml"))
	// Each operating system reads its own variables; setting them all keeps
	// the scripts the same everywhere.
	env.Setenv("HOME", home)
	env.Setenv("USERPROFILE", home)
	env.Setenv("AppData", appData)
	env.Setenv("XDG_CONFIG_HOME", xdgConfig)
	env.Setenv("PATH", cooktuffDir)
	env.Setenv("COOKTUFF_NO_UPDATE_CHECK", "1")
	// Windows programs need SystemRoot to start some system services.
	if root := os.Getenv("SystemRoot"); root != "" {
		env.Setenv("SystemRoot", root)
	}
	return nil
}

// copyProgram copies the named program from the folder from into the new
// folder to.
func copyProgram(from, to, name string) error {
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	data, err := os.ReadFile(filepath.Join(from, name))
	if err != nil {
		return fmt.Errorf("copy %s: %w", name, err)
	}
	if err := os.Mkdir(to, 0o755); err != nil {
		return fmt.Errorf("copy %s: %w", name, err)
	}
	if err := os.WriteFile(filepath.Join(to, name), data, 0o755); err != nil {
		return fmt.Errorf("copy %s: %w", name, err)
	}
	return nil
}

// cmdExitCode is the script command "exitcode N program args...". It runs
// the program like exec and passes when the exit code is exactly N, which
// "! exec" cannot tell: that accepts any failure.
func cmdExitCode(ts *testscript.TestScript, neg bool, args []string) {
	if neg || len(args) < 2 {
		ts.Fatalf("usage: exitcode N program args...")
	}
	want, err := strconv.Atoi(args[0])
	if err != nil {
		ts.Fatalf("exitcode: %q is not a number", args[0])
	}
	got := 0
	if err := ts.Exec(args[1], args[2:]...); err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			ts.Fatalf("exitcode: run %s: %v", args[1], err)
		}
		got = exit.ExitCode()
	}
	if got != want {
		ts.Fatalf("exitcode: %s exited with %d, want %d", strings.Join(args[1:], " "), got, want)
	}
}

// cmdHarness is the script command "harness claude|codex...". It adds the
// fake harness programs to the script's PATH and sets a variable with the
// path of each one: CLAUDE or CODEX.
func cmdHarness(ts *testscript.TestScript, neg bool, args []string, programs map[string]string) {
	if neg || len(args) == 0 {
		ts.Fatalf("usage: harness claude|codex...")
	}
	for _, name := range args {
		if name != "claude" && name != "codex" {
			ts.Fatalf("harness: unknown program %q", name)
		}
		ts.Setenv("PATH", ts.Getenv("PATH")+string(filepath.ListSeparator)+programs[name])
		file := name
		if runtime.GOOS == "windows" {
			file += ".exe"
		}
		ts.Setenv(strings.ToUpper(name), filepath.Join(programs[name], file))
	}
}

// cmdLinkTo is the script command "linkto path target". It passes when path
// is a symbolic link that points at target, compared with forward slashes.
func cmdLinkTo(ts *testscript.TestScript, neg bool, args []string) {
	if len(args) != 2 {
		ts.Fatalf("usage: linkto path target")
	}
	target, err := os.Readlink(ts.MkAbs(args[0]))
	is := err == nil && filepath.ToSlash(target) == args[1]
	if is == neg {
		ts.Fatalf("linkto %s: target = %q, error = %v; want %q, negated = %t", args[0], target, err, args[1], neg)
	}
}

// cmdValidJSON is the script command "validjson file". It passes when file
// holds one JSON value; file may be stdout or stderr.
func cmdValidJSON(ts *testscript.TestScript, neg bool, args []string) {
	if len(args) != 1 {
		ts.Fatalf("usage: validjson file")
	}
	valid := json.Valid([]byte(ts.ReadFile(args[0])))
	if valid == neg {
		ts.Fatalf("validjson %s: valid = %t, negated = %t", args[0], valid, neg)
	}
}
