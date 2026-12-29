package update_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/zoldecklabs/cooktuff/internal/update"
)

// api is a fake GitHub API that counts the requests it receives.
type api struct {
	*httptest.Server
	status    int
	header    http.Header
	body      string
	requests  int
	path      string
	userAgent string
}

func newAPI(t *testing.T, status int, body string) *api {
	t.Helper()
	a := &api{status: status, body: body, header: http.Header{}}
	a.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.requests++
		a.path = r.URL.Path
		a.userAgent = r.Header.Get("User-Agent")
		for key, values := range a.header {
			w.Header()[key] = values
		}
		w.WriteHeader(a.status)
		_, _ = w.Write([]byte(a.body))
	}))
	t.Cleanup(a.Close)
	return a
}

// clock is a settable time source.
type clock struct{ now time.Time }

func (c *clock) Now() time.Time { return c.now }

func newClock() *clock {
	return &clock{now: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
}

func checker(a *api, c *clock, version, dir string) update.Checker {
	return update.Checker{Version: version, Client: a.Client(), BaseURL: a.URL, Dir: dir, Now: c.Now}
}

const releasesJSON = `[
  {"tag_name": "v0.11.0-rc.1", "body": "candidate", "draft": false, "prerelease": true},
  {"tag_name": "v0.12.0", "body": "draft", "draft": true, "prerelease": false},
  {"tag_name": "v0.10.0", "body": "ten", "draft": false, "prerelease": false},
  {"tag_name": "v0.10.1-beta", "body": "unflagged prerelease tag", "draft": false, "prerelease": false},
  {"tag_name": "nightly", "body": "not a version", "draft": false, "prerelease": false},
  {"tag_name": "v0.2.0", "body": "two", "draft": false, "prerelease": false},
  {"tag_name": "v0.9.0", "body": "nine", "draft": false, "prerelease": false}
]`

func TestReleases(t *testing.T) {
	a := newAPI(t, http.StatusOK, releasesJSON)

	got, err := checker(a, newClock(), "0.9.0", t.TempDir()).Releases(context.Background())
	if err != nil {
		t.Fatalf("Releases() error = %v", err)
	}

	want := []update.Release{{Tag: "v0.2.0", Notes: "two"}, {Tag: "v0.9.0", Notes: "nine"}, {Tag: "v0.10.0", Notes: "ten"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Releases() = %+v, want %+v", got, want)
	}
	if a.path != "/repos/zoldecklabs/cooktuff/releases" {
		t.Errorf("request path = %q, want /repos/zoldecklabs/cooktuff/releases", a.path)
	}
	if a.userAgent != "cooktuff/0.9.0" {
		t.Errorf("User-Agent = %q, want cooktuff/0.9.0", a.userAgent)
	}
}

func TestReleasesFailure(t *testing.T) {
	tests := []struct {
		name   string
		status int
		header http.Header
		body   string
		want   string
	}{
		{name: "server error", status: http.StatusInternalServerError, want: "500 Internal Server Error"},
		{
			name:   "rate limit as forbidden",
			status: http.StatusForbidden,
			header: http.Header{"X-Ratelimit-Remaining": {"0"}},
			want:   "rate limit",
		},
		{name: "rate limit as too many requests", status: http.StatusTooManyRequests, want: "rate limit"},
		{name: "forbidden for another reason", status: http.StatusForbidden, want: "403 Forbidden"},
		{name: "malformed answer", status: http.StatusOK, body: "<html>", want: "read releases"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := newAPI(t, tt.status, tt.body)
			a.header = tt.header
			dir := t.TempDir()

			got, err := checker(a, newClock(), "v0.9.0", dir).Releases(context.Background())

			if err == nil {
				t.Fatalf("Releases() = %+v, want error", got)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %q, want it to contain %q", err, tt.want)
			}
			if entries, _ := os.ReadDir(dir); len(entries) != 0 {
				t.Errorf("a failed explicit request wrote %d cache files, want 0", len(entries))
			}
		})
	}
}

func TestReleasesUnreachable(t *testing.T) {
	a := newAPI(t, http.StatusOK, "[]")
	a.Close()

	if _, err := checker(a, newClock(), "v0.9.0", t.TempDir()).Releases(context.Background()); err == nil {
		t.Fatal("Releases() error = nil, want error")
	}
}

func TestNewer(t *testing.T) {
	all := []update.Release{{Tag: "v0.9.0"}, {Tag: "v0.10.0"}, {Tag: "v1.0.0"}}

	tests := []struct {
		name    string
		version string
		want    []update.Release
	}{
		{name: "minor ten is newer than minor nine", version: "v0.9.0", want: []update.Release{{Tag: "v0.10.0"}, {Tag: "v1.0.0"}}},
		{name: "version without the v prefix", version: "0.10.0", want: []update.Release{{Tag: "v1.0.0"}}},
		{name: "prerelease is older than its release", version: "v0.10.0-rc.1", want: []update.Release{{Tag: "v0.10.0"}, {Tag: "v1.0.0"}}},
		{name: "prerelease of a later version", version: "v1.0.1-rc.1", want: nil},
		{name: "latest", version: "v1.0.0", want: nil},
		{name: "local build cannot be compared", version: "dev", want: nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := update.Newer(tt.version, all); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Newer(%q) = %+v, want %+v", tt.version, got, tt.want)
			}
		})
	}
}

func TestComparable(t *testing.T) {
	tests := map[string]bool{"v0.3.1": true, "0.3.1": true, "0.3.1-rc.1": true, "dev": false, "": false, "latest": false}
	for version, want := range tests {
		if got := update.Comparable(version); got != want {
			t.Errorf("Comparable(%q) = %v, want %v", version, got, want)
		}
	}
}

func TestAvailable(t *testing.T) {
	ctx := context.Background()

	t.Run("asks once per interval and caches the answer", func(t *testing.T) {
		a := newAPI(t, http.StatusOK, releasesJSON)
		c := newClock()
		ch := checker(a, c, "0.9.0", t.TempDir())

		if got := ch.Available(ctx); got != "v0.10.0" || a.requests != 1 {
			t.Fatalf("first: Available() = %q after %d requests, want v0.10.0 after 1", got, a.requests)
		}

		c.now = c.now.Add(update.Interval - time.Second)
		if got := ch.Available(ctx); got != "v0.10.0" || a.requests != 1 {
			t.Errorf("within interval: Available() = %q after %d requests, want v0.10.0 after 1", got, a.requests)
		}

		c.now = c.now.Add(time.Second)
		a.body = `[{"tag_name": "v0.11.0"}]`
		if got := ch.Available(ctx); got != "v0.11.0" || a.requests != 2 {
			t.Errorf("after interval: Available() = %q after %d requests, want v0.11.0 after 2", got, a.requests)
		}
	})

	t.Run("creates the cache folder", func(t *testing.T) {
		a := newAPI(t, http.StatusOK, releasesJSON)
		dir := filepath.Join(t.TempDir(), "app")
		ch := checker(a, newClock(), "0.9.0", dir)

		ch.Available(ctx)

		if got := ch.Available(ctx); got != "v0.10.0" || a.requests != 1 {
			t.Errorf("Available() = %q after %d requests, want v0.10.0 after 1", got, a.requests)
		}
	})

	t.Run("nothing when up to date", func(t *testing.T) {
		a := newAPI(t, http.StatusOK, releasesJSON)

		if got := checker(a, newClock(), "0.10.0", t.TempDir()).Available(ctx); got != "" {
			t.Errorf("Available() = %q, want empty", got)
		}
	})

	t.Run("cached answer older than an upgraded binary gives nothing", func(t *testing.T) {
		a := newAPI(t, http.StatusOK, releasesJSON)
		c := newClock()
		dir := t.TempDir()
		checker(a, c, "0.9.0", dir).Available(ctx)

		if got := checker(a, c, "0.10.0", dir).Available(ctx); got != "" || a.requests != 1 {
			t.Errorf("Available() = %q after %d requests, want empty after 1", got, a.requests)
		}
	})

	t.Run("a failed request is cached for the interval", func(t *testing.T) {
		a := newAPI(t, http.StatusInternalServerError, "")
		c := newClock()
		ch := checker(a, c, "0.9.0", t.TempDir())

		if got := ch.Available(ctx); got != "" || a.requests != 1 {
			t.Fatalf("first: Available() = %q after %d requests, want empty after 1", got, a.requests)
		}
		c.now = c.now.Add(time.Hour)
		if got := ch.Available(ctx); got != "" || a.requests != 1 {
			t.Errorf("within interval: Available() = %q after %d requests, want empty after 1", got, a.requests)
		}
		c.now = c.now.Add(update.Interval)
		a.status, a.body = http.StatusOK, releasesJSON
		if got := ch.Available(ctx); got != "v0.10.0" || a.requests != 2 {
			t.Errorf("after interval: Available() = %q after %d requests, want v0.10.0 after 2", got, a.requests)
		}
	})

	t.Run("a failed request keeps the release already known", func(t *testing.T) {
		a := newAPI(t, http.StatusOK, releasesJSON)
		c := newClock()
		ch := checker(a, c, "0.9.0", t.TempDir())
		ch.Available(ctx)

		c.now = c.now.Add(update.Interval)
		a.status = http.StatusInternalServerError
		if got := ch.Available(ctx); got != "v0.10.0" || a.requests != 2 {
			t.Errorf("Available() = %q after %d requests, want v0.10.0 after 2", got, a.requests)
		}
	})

	t.Run("an explicit request refreshes the cache", func(t *testing.T) {
		a := newAPI(t, http.StatusOK, releasesJSON)
		ch := checker(a, newClock(), "0.9.0", t.TempDir())

		if _, err := ch.Releases(ctx); err != nil {
			t.Fatalf("Releases() error = %v", err)
		}
		if got := ch.Available(ctx); got != "v0.10.0" || a.requests != 1 {
			t.Errorf("Available() = %q after %d requests, want v0.10.0 after 1", got, a.requests)
		}
	})

	t.Run("an unreadable cache is replaced", func(t *testing.T) {
		a := newAPI(t, http.StatusOK, releasesJSON)
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, update.CacheFile), []byte("{broken"), 0o644); err != nil {
			t.Fatal(err)
		}
		ch := checker(a, newClock(), "0.9.0", dir)

		ch.Available(ctx)

		if got := ch.Available(ctx); got != "v0.10.0" || a.requests != 1 {
			t.Errorf("Available() = %q after %d requests, want v0.10.0 after 1", got, a.requests)
		}
	})

	t.Run("a cached tag that is not a version gives nothing", func(t *testing.T) {
		a := newAPI(t, http.StatusOK, releasesJSON)
		c := newClock()
		dir := t.TempDir()
		cache := `{"checked_at": "` + c.now.Format(time.RFC3339) + `", "latest": "\u001b[31mv9.9.9"}`
		if err := os.WriteFile(filepath.Join(dir, update.CacheFile), []byte(cache), 0o644); err != nil {
			t.Fatal(err)
		}

		if got := checker(a, c, "0.9.0", dir).Available(ctx); got != "" || a.requests != 0 {
			t.Errorf("Available() = %q after %d requests, want empty after 0", got, a.requests)
		}
	})
}

func TestClean(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "plain text with newline and tab", in: "## Fixes\n\t- one\n", want: "## Fixes\n\t- one\n"},
		{name: "color sequence", in: "\x1b[31mred\x1b[0m", want: "red"},
		{name: "cursor and clear sequences", in: "a\x1b[2J\x1b[1;1Hb", want: "ab"},
		{name: "window title sequence ended by bell", in: "a\x1b]0;owned\x07b", want: "ab"},
		{name: "hyperlink sequence ended by string terminator", in: "\x1b]8;;http://x\x1b\\link\x1b]8;;\x1b\\", want: "link"},
		{name: "two-character sequence", in: "a\x1bcb", want: "ab"},
		{name: "lone escape at the end", in: "a\x1b", want: "a"},
		{name: "carriage return, backspace, bell, null, delete", in: "a\r\nb\bc\x07d\x00e\x7f", want: "a\nbcde"},
		{name: "eight-bit control characters", in: "a\u009b31mb\u0085c", want: "a31mbc"},
		{name: "text outside ASCII", in: "café ✓ 日本", want: "café ✓ 日本"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := update.Clean(tt.in); got != tt.want {
				t.Errorf("Clean(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}
