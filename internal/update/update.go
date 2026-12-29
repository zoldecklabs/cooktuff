// Package update finds newer cooktuff releases on GitHub.
package update

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"golang.org/x/mod/semver"
)

// DefaultBaseURL is the GitHub REST API.
const DefaultBaseURL = "https://api.github.com"

// Interval is the shortest time between two passive requests.
const Interval = 24 * time.Hour

// CacheFile is the file in the application folder that holds the last answer.
const CacheFile = "update-check.json"

const (
	releasesPath = "/repos/zoldecklabs/cooktuff/releases"
	// A page of 100 releases with long notes stays far below this.
	maxAnswerBytes = 16 << 20
)

// Release is one published release.
type Release struct {
	Tag string
	// Notes is the release body as published. Pass it through Clean before
	// printing it.
	Notes string
}

// Checker asks GitHub for releases and remembers the answer.
type Checker struct {
	// Version is the version of the running binary, with or without "v".
	Version string
	Client  *http.Client
	BaseURL string
	// Dir is the folder that holds the cache file.
	Dir string
	Now func() time.Time
}

type cache struct {
	CheckedAt time.Time `json:"checked_at"`
	// Latest is the newest stable release tag, or "" when none is known.
	Latest string `json:"latest"`
}

// Comparable reports whether version can be compared with release tags.
// A local build ("dev") cannot.
func Comparable(version string) bool {
	return semver.IsValid(canonical(version))
}

// Releases asks the network for the stable releases, oldest first, and
// refreshes the cache. Drafts, prereleases, and tags that are not versions
// are left out.
func (c Checker) Releases(ctx context.Context) ([]Release, error) {
	releases, err := c.fetch(ctx)
	if err != nil {
		return nil, err
	}
	// The cache only saves a later request, so a failed write must not fail
	// the caller.
	_ = c.save(cache{CheckedAt: c.Now(), Latest: latest(releases)})
	return releases, nil
}

// Available returns the tag of the newest release when it is newer than the
// running version, and "" otherwise. It asks the network at most once per
// Interval; a failed request also counts, and failures give "".
func (c Checker) Available(ctx context.Context) string {
	if !Comparable(c.Version) {
		return ""
	}
	now := c.Now()
	cached, ok := c.load()
	// A time in the future means the clock moved back; ask again instead of
	// trusting the cache until that time.
	if !ok || now.Sub(cached.CheckedAt) >= Interval || cached.CheckedAt.After(now) {
		cached.CheckedAt = now
		if releases, err := c.fetch(ctx); err == nil {
			cached.Latest = latest(releases)
		}
		_ = c.save(cached)
	}
	// The cache file is editable, so its tag is checked like any other input.
	if !semver.IsValid(cached.Latest) || semver.Compare(cached.Latest, canonical(c.Version)) <= 0 {
		return ""
	}
	return cached.Latest
}

// Newer returns the releases newer than version, in the order given.
// It returns nil when version cannot be compared.
func Newer(version string, releases []Release) []Release {
	if !Comparable(version) {
		return nil
	}
	var newer []Release
	for _, r := range releases {
		if semver.Compare(r.Tag, canonical(version)) > 0 {
			newer = append(newer, r)
		}
	}
	return newer
}

// CSI sequences, string sequences (OSC, DCS, SOS, PM, APC) up to their
// terminator, then any other escape sequence.
var escapes = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b[\]PX^_][^\x07\x1b]*(?:\x07|\x1b\\)?|\x1b[ -/]*[0-~]?`)

// Clean removes terminal escape sequences and control characters other than
// newline and tab, so text from a server cannot drive the terminal.
func Clean(text string) string {
	text = escapes.ReplaceAllString(text, "")
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, text)
}

func canonical(version string) string {
	if strings.HasPrefix(version, "v") {
		return version
	}
	return "v" + version
}

func latest(releases []Release) string {
	if len(releases) == 0 {
		return ""
	}
	return releases[len(releases)-1].Tag
}

func (c Checker) fetch(ctx context.Context) ([]Release, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+releasesPath+"?per_page=100", http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "cooktuff/"+c.Version)

	resp, err := c.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("ask GitHub for releases: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusTooManyRequests ||
		resp.StatusCode == http.StatusForbidden && resp.Header.Get("X-RateLimit-Remaining") == "0" {
		return nil, fmt.Errorf("ask GitHub for releases: rate limit reached (%s), try again later", resp.Status)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ask GitHub for releases: unexpected answer %s", resp.Status)
	}

	var published []struct {
		Tag        string `json:"tag_name"`
		Body       string `json:"body"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxAnswerBytes)).Decode(&published); err != nil {
		return nil, fmt.Errorf("read releases: %w", err)
	}

	var releases []Release
	for _, p := range published {
		if p.Draft || p.Prerelease || !semver.IsValid(p.Tag) || semver.Prerelease(p.Tag) != "" {
			continue
		}
		releases = append(releases, Release{Tag: p.Tag, Notes: p.Body})
	}
	slices.SortStableFunc(releases, func(a, b Release) int { return semver.Compare(a.Tag, b.Tag) })
	return releases, nil
}

func (c Checker) load() (cache, bool) {
	data, err := os.ReadFile(filepath.Join(c.Dir, CacheFile))
	if err != nil {
		return cache{}, false
	}
	var cached cache
	if err := json.Unmarshal(data, &cached); err != nil {
		return cache{}, false
	}
	return cached, true
}

func (c Checker) save(cached cache) error {
	data, err := json.Marshal(cached)
	if err != nil {
		return fmt.Errorf("encode update cache: %w", err)
	}
	if err := os.MkdirAll(c.Dir, 0o755); err != nil {
		return fmt.Errorf("create application folder: %w", err)
	}
	if err := os.WriteFile(filepath.Join(c.Dir, CacheFile), append(data, '\n'), 0o644); err != nil {
		return fmt.Errorf("write update cache: %w", err)
	}
	return nil
}
