package cli_test

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zoldecklabs/cooktuff/internal/cli"
)

const howToUpdate = "  curl -fsSL https://raw.githubusercontent.com/zoldecklabs/cooktuff/main/install.sh | sh\n" +
	"  go install github.com/zoldecklabs/cooktuff/cmd/cooktuff@latest\n"

// releaseAPI is a fake GitHub API that counts the requests it receives.
type releaseAPI struct {
	*httptest.Server
	status   int
	body     string
	requests int
}

func newReleaseAPI(t *testing.T, status int, body string) *releaseAPI {
	t.Helper()
	a := &releaseAPI{status: status, body: body}
	a.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		a.requests++
		w.WriteHeader(a.status)
		_, _ = w.Write([]byte(a.body))
	}))
	t.Cleanup(a.Close)
	return a
}

// updateEnv returns an environment where the passive check is allowed:
// a released version, a terminal on stderr, and no opt-out.
func updateEnv(t *testing.T, a *releaseAPI, version string) cli.Env {
	t.Helper()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	return cli.Env{
		WorkDir: t.TempDir(),
		AppDir:  t.TempDir(),
		Update: &cli.Update{
			Version:          version,
			Client:           a.Client(),
			BaseURL:          a.URL,
			Now:              func() time.Time { return now },
			Getenv:           func(string) string { return "" },
			StderrIsTerminal: true,
		},
	}
}

func TestUpdateCommand(t *testing.T) {
	tests := []struct {
		name       string
		version    string
		status     int
		body       string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{
			name:       "up to date",
			version:    "0.3.1",
			body:       `[{"tag_name": "v0.3.1", "body": "notes"}, {"tag_name": "v0.3.0", "body": "old"}]`,
			wantStdout: "cooktuff v0.3.1 is up to date\n",
		},
		{
			name:       "no release published",
			version:    "0.3.1",
			body:       `[]`,
			wantStdout: "cooktuff v0.3.1 is up to date\n",
		},
		{
			name:    "one newer release",
			version: "0.3.1",
			body:    `[{"tag_name": "v0.4.0", "body": "## Added\r\n\r\n- update check\r\n"}, {"tag_name": "v0.3.1", "body": "old"}]`,
			wantStdout: "v0.4.0\n\n## Added\n\n- update check\n\n" +
				"To update cooktuff from v0.3.1 to v0.4.0, run one of:\n" + howToUpdate,
		},
		{
			name:    "several newer releases, oldest first",
			version: "0.9.0",
			body: `[{"tag_name": "v1.0.0", "body": "one"}, {"tag_name": "v0.10.0", "body": "ten"},` +
				` {"tag_name": "v0.9.1", "body": ""}, {"tag_name": "v0.9.0", "body": "nine"}, {"tag_name": "v0.2.0", "body": "two"}]`,
			wantStdout: "v0.9.1\n\nv0.10.0\n\nten\n\nv1.0.0\n\none\n\n" +
				"To update cooktuff from v0.9.0 to v1.0.0, run one of:\n" + howToUpdate,
		},
		{
			name:    "drafts and prereleases are skipped",
			version: "0.3.1",
			body: `[{"tag_name": "v0.6.0", "body": "draft", "draft": true},` +
				` {"tag_name": "v0.5.0-rc.1", "body": "candidate", "prerelease": true}, {"tag_name": "v0.3.1", "body": "current"}]`,
			wantStdout: "cooktuff v0.3.1 is up to date\n",
		},
		{
			name:    "notes cannot drive the terminal",
			version: "0.3.1",
			body:    `[{"tag_name": "v0.4.0", "body": "\u001b[2J\u001b]0;title\u0007safe\u0008\ttext\u001b[31m"}]`,
			wantStdout: "v0.4.0\n\nsafe\ttext\n\n" +
				"To update cooktuff from v0.3.1 to v0.4.0, run one of:\n" + howToUpdate,
		},
		{
			name:       "local build",
			version:    "dev",
			body:       `[{"tag_name": "v0.4.0", "body": "notes"}, {"tag_name": "v0.3.1", "body": "old"}]`,
			wantStdout: "cooktuff dev is a local build, so its version cannot be compared\nlatest release: v0.4.0\n",
		},
		{
			name:       "local build with no release published",
			version:    "dev",
			body:       `[]`,
			wantStdout: "cooktuff dev is a local build, so its version cannot be compared\nlatest release: none\n",
		},
		{
			name:       "API failure",
			version:    "0.3.1",
			status:     http.StatusInternalServerError,
			wantCode:   1,
			wantStderr: "cooktuff: check for updates: ask GitHub for releases: unexpected answer 500 Internal Server Error\n",
		},
		{
			name:       "rate limit",
			version:    "0.3.1",
			status:     http.StatusTooManyRequests,
			wantCode:   1,
			wantStderr: "cooktuff: check for updates: ask GitHub for releases: rate limit reached (429 Too Many Requests), try again later\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status := tt.status
			if status == 0 {
				status = http.StatusOK
			}
			a := newReleaseAPI(t, status, tt.body)
			var stdout, stderr bytes.Buffer

			code := cli.Run([]string{"update"}, updateEnv(t, a, tt.version), &stdout, &stderr)

			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d", code, tt.wantCode)
			}
			if got := stdout.String(); got != tt.wantStdout {
				t.Errorf("stdout = %q, want %q", got, tt.wantStdout)
			}
			if got := stderr.String(); got != tt.wantStderr {
				t.Errorf("stderr = %q, want %q", got, tt.wantStderr)
			}
			if a.requests != 1 {
				t.Errorf("requests = %d, want 1", a.requests)
			}
		})
	}
}

func TestUpdateCommandNetworkFailure(t *testing.T) {
	a := newReleaseAPI(t, http.StatusOK, `[]`)
	env := updateEnv(t, a, "0.3.1")
	a.Close()
	var stdout, stderr bytes.Buffer

	code := cli.Run([]string{"update"}, env, &stdout, &stderr)

	if code != 1 || stdout.String() != "" || !strings.HasPrefix(stderr.String(), "cooktuff: check for updates: ask GitHub for releases: ") {
		t.Errorf("code = %d, stdout = %q, stderr = %q; want 1, empty, the cause", code, stdout.String(), stderr.String())
	}
}

func TestUpdateCommandIgnoresAndRefreshesCache(t *testing.T) {
	a := newReleaseAPI(t, http.StatusOK, `[{"tag_name": "v0.3.1"}]`)
	env := updateEnv(t, a, "0.3.1")
	var stdout, stderr bytes.Buffer
	cli.Run([]string{"config"}, env, &stdout, &stderr)
	a.body = `[{"tag_name": "v0.4.0"}]`

	stdout.Reset()
	cli.Run([]string{"update"}, env, &stdout, &stderr)
	if a.requests != 2 || !strings.HasPrefix(stdout.String(), "v0.4.0\n") {
		t.Fatalf("update: requests = %d, stdout = %q; want 2 and the v0.4.0 notes", a.requests, stdout.String())
	}

	stderr.Reset()
	cli.Run([]string{"config"}, env, &stdout, &stderr)
	want := "cooktuff v0.4.0 is available (you have v0.3.1); run cooktuff update\n"
	if a.requests != 2 || stderr.String() != want {
		t.Errorf("next command: requests = %d, stderr = %q; want 2, %q", a.requests, stderr.String(), want)
	}
}

func TestUpdateCommandWithoutSetup(t *testing.T) {
	var stdout, stderr bytes.Buffer

	code := cli.Run([]string{"update"}, cli.Env{WorkDir: t.TempDir(), AppDir: t.TempDir()}, &stdout, &stderr)

	want := "cooktuff: check for updates: not available in this build\n"
	if code != 1 || stdout.String() != "" || stderr.String() != want {
		t.Errorf("code = %d, stdout = %q, stderr = %q; want 1, empty, %q", code, stdout.String(), stderr.String(), want)
	}
}

func TestUpdateNotice(t *testing.T) {
	const newer = `[{"tag_name": "v0.4.0", "body": "notes"}, {"tag_name": "v0.3.1", "body": "old"}]`
	const notice = "cooktuff v0.4.0 is available (you have v0.3.1); run cooktuff update\n"
	tests := []struct {
		name string
		args []string
		// setup changes the environment before the command runs.
		setup        func(t *testing.T, env *cli.Env, a *releaseAPI)
		wantCode     int
		wantNotice   bool
		wantRequests int
	}{
		{name: "newer release", args: []string{"config"}, wantNotice: true, wantRequests: 1},
		{
			name:         "up to date",
			args:         []string{"config"},
			setup:        func(_ *testing.T, _ *cli.Env, a *releaseAPI) { a.body = `[{"tag_name": "v0.3.1"}]` },
			wantRequests: 1,
		},
		{
			name:         "failed request is silent",
			args:         []string{"config"},
			setup:        func(_ *testing.T, _ *cli.Env, a *releaseAPI) { a.status = http.StatusInternalServerError },
			wantRequests: 1,
		},
		{
			name:         "unreachable network is silent",
			args:         []string{"config"},
			setup:        func(_ *testing.T, _ *cli.Env, a *releaseAPI) { a.Close() },
			wantRequests: 0,
		},
		{
			name:  "local build",
			args:  []string{"config"},
			setup: func(_ *testing.T, env *cli.Env, _ *releaseAPI) { env.Update.Version = "dev" },
		},
		{
			name:  "version that is not valid",
			args:  []string{"config"},
			setup: func(_ *testing.T, env *cli.Env, _ *releaseAPI) { env.Update.Version = "main-abc123" },
		},
		{
			name: "environment variable set",
			args: []string{"config"},
			setup: func(_ *testing.T, env *cli.Env, _ *releaseAPI) {
				env.Update.Getenv = func(key string) string {
					if key == "COOKTUFF_NO_UPDATE_CHECK" {
						return "1"
					}
					return ""
				}
			},
		},
		{
			name:  "stderr is not a terminal",
			args:  []string{"config"},
			setup: func(_ *testing.T, env *cli.Env, _ *releaseAPI) { env.Update.StderrIsTerminal = false },
		},
		{
			name: "global config turns the check off",
			args: []string{"config"},
			setup: func(t *testing.T, env *cli.Env, _ *releaseAPI) {
				writeFile(t, filepath.Join(env.AppDir, "config.toml"), "[update]\ncheck = false\n")
			},
		},
		{
			name: "project config turns the check off",
			args: []string{"config"},
			setup: func(t *testing.T, env *cli.Env, _ *releaseAPI) {
				writeFile(t, filepath.Join(env.WorkDir, ".cooktuff", "config.toml"), "[update]\ncheck = false\n")
			},
		},
		{name: "version command", args: []string{"version"}},
		{name: "version flag", args: []string{"--version"}},
		{name: "help command", args: []string{"help"}},
		{name: "help flag", args: []string{"--help"}},
		{name: "short help flag", args: []string{"-h"}},
		{
			name:         "update command prints no notice",
			args:         []string{"update"},
			wantRequests: 1,
		},
		{
			name:     "failed command",
			args:     []string{"bake"},
			wantCode: 2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := newReleaseAPI(t, http.StatusOK, newer)
			env := updateEnv(t, a, "0.3.1")
			if tt.setup != nil {
				tt.setup(t, &env, a)
			}
			var stdout, stderr bytes.Buffer

			code := cli.Run(tt.args, env, &stdout, &stderr)

			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d", code, tt.wantCode)
			}
			switch got := stderr.String(); {
			case tt.wantNotice && got != notice:
				t.Errorf("stderr = %q, want %q", got, notice)
			case !tt.wantNotice && strings.Contains(got, "is available"):
				t.Errorf("stderr = %q, want no notice", got)
			case !tt.wantNotice && tt.wantCode == 0 && got != "":
				t.Errorf("stderr = %q, want empty", got)
			}
			if strings.Contains(stdout.String(), "is available") {
				t.Errorf("stdout = %q, want no notice", stdout.String())
			}
			if a.requests != tt.wantRequests {
				t.Errorf("requests = %d, want %d", a.requests, tt.wantRequests)
			}
		})
	}
}

func TestUpdateNoticeUsesCache(t *testing.T) {
	a := newReleaseAPI(t, http.StatusOK, `[{"tag_name": "v0.4.0"}]`)
	env := updateEnv(t, a, "0.3.1")
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	env.Update.Now = func() time.Time { return now }
	const notice = "cooktuff v0.4.0 is available (you have v0.3.1); run cooktuff update\n"

	steps := []struct {
		name         string
		advance      time.Duration
		wantRequests int
	}{
		{name: "first run asks", wantRequests: 1},
		{name: "within 24 hours uses the cache", advance: 23 * time.Hour, wantRequests: 1},
		{name: "after 24 hours asks again", advance: time.Hour, wantRequests: 2},
	}
	for _, step := range steps {
		now = now.Add(step.advance)
		var stdout, stderr bytes.Buffer

		code := cli.Run([]string{"config"}, env, &stdout, &stderr)

		if code != 0 || stderr.String() != notice || a.requests != step.wantRequests {
			t.Errorf("%s: code = %d, stderr = %q, requests = %d; want 0, %q, %d",
				step.name, code, stderr.String(), a.requests, notice, step.wantRequests)
		}
	}
}

func TestConfigCommandShowsUpdateCheckOff(t *testing.T) {
	env := cli.Env{WorkDir: t.TempDir(), AppDir: t.TempDir()}
	global := filepath.Join(env.AppDir, "config.toml")
	writeFile(t, global, "[update]\ncheck = false\n")
	var stdout, stderr bytes.Buffer

	code := cli.Run([]string{"config"}, env, &stdout, &stderr)

	want := "version: 1\nharnesses: none\nmemory.location: machine\nupdate.check: false\nskills.builtin: true\n\n" +
		"global config: " + global + "\nproject config: none\n"
	if code != 0 || stdout.String() != want || stderr.String() != "" {
		t.Errorf("code = %d, stdout = %q, stderr = %q; want 0, %q, empty", code, stdout.String(), stderr.String(), want)
	}
}
