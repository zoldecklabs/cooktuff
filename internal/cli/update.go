package cli

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/zoldecklabs/cooktuff/internal/config"
	"github.com/zoldecklabs/cooktuff/internal/update"
)

func init() {
	register(command{
		name:    "update",
		summary: "Show newer releases and how to update",
		run: func(_ []string, env Env, stdout, stderr io.Writer) int {
			return runUpdate(env, stdout, stderr)
		},
	})
}

// noUpdateCheckVar turns the passive update check off when it is not empty.
const noUpdateCheckVar = "COOKTUFF_NO_UPDATE_CHECK"

const (
	// The passive check runs after every command, so it must not be felt.
	noticeTimeout = 2 * time.Second
	updateTimeout = 15 * time.Second
)

const howToUpdate = `  curl -fsSL https://raw.githubusercontent.com/zoldecklabs/cooktuff/main/install.sh | sh
  go install github.com/zoldecklabs/cooktuff/cmd/cooktuff@latest
`

// Update is what the update check needs to know about its surroundings.
type Update struct {
	// Version is the version of the running binary.
	Version string
	// Client sends the requests to the GitHub API at BaseURL.
	Client  *http.Client
	BaseURL string
	Now     func() time.Time
	Getenv  func(string) string
	// StderrIsTerminal is false when stderr is a file or a pipe.
	StderrIsTerminal bool
}

func (u *Update) checker(env Env) update.Checker {
	return update.Checker{Version: u.Version, Client: u.Client, BaseURL: u.BaseURL, Dir: env.AppDir, Now: u.Now}
}

func runUpdate(env Env, stdout, stderr io.Writer) int {
	u := env.Update
	if u == nil {
		fmt.Fprint(stderr, "cooktuff: check for updates: not available in this build\n")
		return exitError
	}
	ctx, cancel := context.WithTimeout(context.Background(), updateTimeout)
	defer cancel()

	releases, err := u.checker(env).Releases(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "cooktuff: check for updates: %v\n", err)
		return exitError
	}

	if !update.Comparable(u.Version) {
		latest := "none"
		if len(releases) > 0 {
			latest = releases[len(releases)-1].Tag
		}
		fmt.Fprintf(stdout, "cooktuff %s is a local build, so its version cannot be compared\nlatest release: %s\n", u.Version, latest)
		return exitOK
	}

	current := displayVersion(u.Version)
	newer := update.Newer(u.Version, releases)
	if len(newer) == 0 {
		fmt.Fprintf(stdout, "cooktuff %s is up to date\n", current)
		return exitOK
	}
	for _, r := range newer {
		fmt.Fprintf(stdout, "%s\n\n", r.Tag)
		// Only the blank lines around the notes are ours; the rest is the
		// published text without what could drive the terminal.
		if notes := strings.Trim(update.Clean(r.Notes), "\n"); notes != "" {
			fmt.Fprintf(stdout, "%s\n\n", notes)
		}
	}
	fmt.Fprintf(stdout, "To update cooktuff from %s to %s, run one of:\n%s", current, newer[len(newer)-1].Tag, howToUpdate)
	return exitOK
}

// noticeUpdate prints one line on stderr when a newer release is known. It
// never fails the command: every problem means no notice.
func noticeUpdate(args []string, code int, env Env, stderr io.Writer) {
	u := env.Update
	if u == nil || code != exitOK || len(args) == 0 || !u.StderrIsTerminal {
		return
	}
	switch args[0] {
	// hook runs inside a harness at every session start: no network, no notice.
	case "update", "version", "--version", "help", "--help", "-h", "hook":
		return
	}
	if u.Getenv(noUpdateCheckVar) != "" || !update.Comparable(u.Version) {
		return
	}
	cfg, err := config.Load(config.Paths{Global: config.GlobalFile(env.AppDir), Project: config.FindProject(env.WorkDir)})
	if err != nil || !cfg.Update.Check {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), noticeTimeout)
	defer cancel()
	if latest := u.checker(env).Available(ctx); latest != "" {
		fmt.Fprintf(stderr, "cooktuff %s is available (you have %s); run cooktuff update\n", latest, displayVersion(u.Version))
	}
}

// displayVersion shows a version the way release tags are written.
func displayVersion(version string) string {
	if strings.HasPrefix(version, "v") {
		return version
	}
	return "v" + version
}
