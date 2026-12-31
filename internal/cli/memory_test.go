package cli_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/zoldecklabs/cooktuff/internal/cli"
	"github.com/zoldecklabs/cooktuff/internal/memory"
)

const memoryUsage = `Usage: cooktuff memory <subcommand>

Subcommands:
  save --title <t> --description <d> --type <type> [--tag <tag>]... [--supersedes <id>] [--body <text>] [--force]
  list [--type <type>] [--tag <tag>] [--all]
  search <words...> [--type <type>] [--tag <tag>] [--all]
  show <id>
  update <id> [--title <t>] [--description <d>] [--type <type>] [--tag <tag>]... [--no-tags] [--body <text>]
  remove <id>
  export [--output <file>]
  import <file> [--dry-run]

Types: decision, convention, fact, gotcha.
The body of save and update comes from --body, or from stdin when --body is absent.
export writes a .tar.gz archive and import reads one; - as the file means stdout or stdin.
Memory has two layers: shared (in the repository) and personal (on this machine).
Every subcommand accepts --shared or --personal to pick one layer, and --json.
`

// memoryTest is one project and what the command line sees around it.
type memoryTest struct {
	t   *testing.T
	env cli.Env
	// day is what the clock says; a test moves it to date entries.
	day string
	// stdin is fed to the next command, then reset.
	stdin *string
}

// newMemoryTest creates a project with the given memory location and no git.
func newMemoryTest(t *testing.T, location string) *memoryTest {
	t.Helper()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, ".cooktuff", "config.toml"), "[memory]\nlocation = \""+location+"\"\n")
	m := &memoryTest{t: t, day: "2026-12-29"}
	m.env = cli.Env{
		WorkDir: root,
		AppDir:  t.TempDir(),
		Now: func() time.Time {
			at, err := time.Parse("2006-01-02", m.day)
			if err != nil {
				t.Fatal(err)
			}
			return at
		},
		RunProgram: func(string, ...string) (string, error) { return "", errors.New("no git here") },
		// A test that gives no body must not wait on a terminal.
		StdinIsTerminal: true,
	}
	return m
}

func (m *memoryTest) run(args ...string) (code int, stdout, stderr string) {
	m.t.Helper()
	env := m.env
	if m.stdin != nil {
		env.Stdin, env.StdinIsTerminal = strings.NewReader(*m.stdin), false
		m.stdin = nil
	}
	var out, errOut bytes.Buffer
	code = cli.Run(append([]string{"memory"}, args...), env, &out, &errOut)
	return code, out.String(), errOut.String()
}

// ok runs a command that must succeed quietly and returns what it printed.
func (m *memoryTest) ok(args ...string) string {
	m.t.Helper()
	code, stdout, stderr := m.run(args...)
	if code != 0 || stderr != "" {
		m.t.Fatalf("memory %v: code = %d, stderr = %q", args, code, stderr)
	}
	return stdout
}

func (m *memoryTest) withStdin(text string) *memoryTest {
	m.stdin = &text
	return m
}

// dir is the repo memory folder.
func (m *memoryTest) dir() string {
	return filepath.Join(m.env.WorkDir, ".cooktuff", "memory")
}

// tree lists every file under dir with its content.
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		files[rel] = readFile(t, path)
		return nil
	})
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return files
}

func TestMemoryWithoutASubcommand(t *testing.T) {
	// No project is needed to read the subcommand list.
	env := cli.Env{WorkDir: t.TempDir(), AppDir: t.TempDir()}
	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{"alone", []string{"memory"}, 0, memoryUsage, ""},
		{"help", []string{"memory", "--help"}, 0, memoryUsage, ""},
		{"unknown subcommand", []string{"memory", "forget"}, 2, "", "cooktuff: memory: unknown subcommand \"forget\"\n\n" + memoryUsage},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := cli.Run(tt.args, env, &stdout, &stderr)
			if code != tt.wantCode || stdout.String() != tt.wantStdout || stderr.String() != tt.wantStderr {
				t.Errorf("code = %d, stdout = %q, stderr = %q; want %d, %q, %q", code, stdout.String(), stderr.String(), tt.wantCode, tt.wantStdout, tt.wantStderr)
			}
		})
	}
}

func TestMemoryNeedsAProject(t *testing.T) {
	for _, args := range [][]string{
		{"save", "--title", "T", "--description", "D", "--type", "fact"},
		{"list"},
		{"search", "word"},
		{"show", "some-id"},
		{"update", "some-id", "--title", "T"},
		{"remove", "some-id"},
	} {
		t.Run(args[0], func(t *testing.T) {
			env := cli.Env{WorkDir: t.TempDir(), AppDir: t.TempDir(), StdinIsTerminal: true}
			var stdout, stderr bytes.Buffer

			code := cli.Run(append([]string{"memory"}, args...), env, &stdout, &stderr)

			want := "cooktuff: memory needs a project: no .cooktuff/config.toml found in " + env.WorkDir + " or its parents\n"
			if code != 1 || stdout.String() != "" || stderr.String() != want {
				t.Errorf("code = %d, stdout = %q, stderr = %q; want 1, empty, %q", code, stdout.String(), stderr.String(), want)
			}
			if files := tree(t, env.AppDir); len(files) != 0 {
				t.Errorf("files written: %v", files)
			}
		})
	}
}

func TestMemorySaveShowUpdateRemove(t *testing.T) {
	m := newMemoryTest(t, "repo")

	stdout := m.ok("save", "--title", "Squash merges only", "--description", "Pull requests are squash-merged.",
		"--type", "decision", "--tag", "git", "--tag=workflow", "--body", "One pull request, one commit.\n\nWhy: release notes.")
	if stdout != "squash-merges-only\n" {
		t.Errorf("save stdout = %q, want the id", stdout)
	}
	file := "---\ntitle: Squash merges only\ndescription: Pull requests are squash-merged.\ntype: decision\n" +
		"created: 2026-12-29\nupdated: 2026-12-29\ntags: [git, workflow]\n---\n\nOne pull request, one commit.\n\nWhy: release notes.\n"
	if got := tree(t, m.dir()); !reflect.DeepEqual(got, map[string]string{"squash-merges-only.md": file}) {
		t.Errorf("memory folder = %q, want only the entry", got)
	}

	show := "id: squash-merges-only\nlayer: shared\ntitle: Squash merges only\ndescription: Pull requests are squash-merged.\ntype: decision\n" +
		"created: 2026-12-29\nupdated: 2026-12-29\ntags: git, workflow\n\nOne pull request, one commit.\n\nWhy: release notes.\n"
	if got := m.ok("show", "squash-merges-only"); got != show {
		t.Errorf("show = %q, want %q", got, show)
	}

	m.day = "2027-01-05"
	if got := m.ok("update", "squash-merges-only", "--title", "Rebase: never", "--no-tags"); got != "updated squash-merges-only\n" {
		t.Errorf("update stdout = %q", got)
	}
	show = "id: squash-merges-only\nlayer: shared\ntitle: Rebase: never\ndescription: Pull requests are squash-merged.\ntype: decision\n" +
		"created: 2026-12-29\nupdated: 2027-01-05\n\nOne pull request, one commit.\n\nWhy: release notes.\n"
	if got := m.ok("show", "squash-merges-only"); got != show {
		t.Errorf("show after update = %q, want %q", got, show)
	}
	if got := tree(t, m.dir()); len(got) != 1 || !strings.Contains(got["squash-merges-only.md"], "title: \"Rebase: never\"\n") {
		t.Errorf("memory folder after update = %q, want the same file with the new title quoted", got)
	}

	if got := m.ok("remove", "squash-merges-only"); got != "removed squash-merges-only\n" {
		t.Errorf("remove stdout = %q", got)
	}
	if got := tree(t, m.dir()); len(got) != 0 {
		t.Errorf("memory folder after remove = %q, want it empty", got)
	}
	if got := m.ok("list"); got != "memory: no entries\n" {
		t.Errorf("list after remove = %q", got)
	}
}

func TestMemorySaveBodyFromStdin(t *testing.T) {
	m := newMemoryTest(t, "repo")

	m.withStdin("From a pipe.\n---\nSecond part.\n").ok("save", "--title", "Piped", "--description", "D.", "--type", "fact")
	m.withStdin("ignored").ok("save", "--title", "Flag wins", "--description", "E.", "--type", "fact", "--body", "From the flag.")
	m.ok("save", "--title", "Terminal", "--description", "F.", "--type", "fact")

	for id, want := range map[string]string{"piped": "From a pipe.\n---\nSecond part.", "flag-wins": "From the flag.", "terminal": ""} {
		var entry struct{ Body string }
		if err := json.Unmarshal([]byte(m.ok("show", id, "--json")), &entry); err != nil || entry.Body != want {
			t.Errorf("%s body = %q, %v; want %q", id, entry.Body, err, want)
		}
	}

	t.Run("update takes a body from stdin, and an empty stdin changes nothing", func(t *testing.T) {
		m.withStdin("Rewritten.\n").ok("update", "piped")
		m.withStdin("").ok("update", "piped", "--type", "gotcha")
		want := "id: piped\nlayer: shared\ntitle: Piped\ndescription: D.\ntype: gotcha\ncreated: 2026-12-29\nupdated: 2026-12-29\n\nRewritten.\n"
		if got := m.ok("show", "piped"); got != want {
			t.Errorf("show = %q, want %q", got, want)
		}

		code, stdout, stderr := m.withStdin(" \n").run("update", "piped")
		if code != 2 || stdout != "" || stderr != "cooktuff: memory update: nothing to change\n" {
			t.Errorf("empty stdin alone: code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
		}
	})
}

func TestMemorySaveRefusals(t *testing.T) {
	m := newMemoryTest(t, "repo")
	m.ok("save", "--title", "Squash merges only", "--description", "Pull requests are squash-merged.", "--type", "decision")
	before := tree(t, m.dir())

	tests := []struct {
		name       string
		args       []string
		wantStderr string
	}{
		{
			"existing id",
			[]string{"save", "--title", "Squash: merges only!", "--description", "Other.", "--type", "fact", "--force"},
			"cooktuff: memory save: entry \"squash-merges-only\" already exists in the shared layer (Squash merges only); use memory update\n",
		},
		{
			"near match",
			[]string{"save", "--title", "Squash merges always", "--description", "Other.", "--type", "fact"},
			"cooktuff: memory save: similar entries exist:\n" +
				"  squash-merges-only shared decision Pull requests are squash-merged.\n" +
				"re-run with --force if the new entry is different, or use memory update to change one\n",
		},
		{
			"unknown entry to supersede",
			[]string{"save", "--title", "New way", "--description", "Other.", "--type", "fact", "--supersedes", "squash-merge"},
			"cooktuff: memory save: no entry \"squash-merge\"; closest: squash-merges-only\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, extra := range [][]string{nil, {"--json"}} {
				code, stdout, stderr := m.run(append(tt.args, extra...)...)
				if code != 1 || stdout != "" || stderr != tt.wantStderr {
					t.Errorf("%v: code = %d, stdout = %q, stderr = %q; want 1, empty, %q", extra, code, stdout, stderr, tt.wantStderr)
				}
			}
			if after := tree(t, m.dir()); !reflect.DeepEqual(after, before) {
				t.Errorf("memory folder changed: %q", after)
			}
		})
	}

	t.Run("--force saves a near match", func(t *testing.T) {
		if got := m.ok("save", "--title", "Squash merges always", "--description", "Other.", "--type", "fact", "--force"); got != "squash-merges-always\n" {
			t.Errorf("stdout = %q", got)
		}
	})
}

func TestMemorySupersedes(t *testing.T) {
	m := newMemoryTest(t, "repo")
	m.ok("save", "--title", "Merge commits", "--description", "We merge.", "--type", "decision", "--body", "merge")
	m.day = "2027-01-05"

	if got := m.ok("save", "--title", "Merge commits no more", "--description", "We squash.", "--type", "decision", "--supersedes", "merge-commits"); got != "merge-commits-no-more\nsuperseded merge-commits\n" {
		t.Errorf("save stdout = %q", got)
	}

	files := tree(t, m.dir())
	if !strings.Contains(files["merge-commits.md"], "updated: 2026-12-29\nsuperseded_by: merge-commits-no-more\n---\n") {
		t.Errorf("old entry = %q, want superseded_by set", files["merge-commits.md"])
	}
	if strings.Contains(files["merge-commits-no-more.md"], "superseded_by") {
		t.Errorf("new entry = %q, want no superseded_by", files["merge-commits-no-more.md"])
	}

	current := "merge-commits-no-more shared decision We squash.\n"
	old := "merge-commits shared decision We merge. (superseded by merge-commits-no-more)\n"
	tests := []struct {
		args []string
		want string
	}{
		{[]string{"list"}, current},
		{[]string{"list", "--all"}, current + old},
		{[]string{"search", "merge"}, current},
		{[]string{"search", "merge", "--all"}, current + old},
		{[]string{"search", "--all", "merge"}, current + old},
		{[]string{"show", "merge-commits"}, "id: merge-commits\nlayer: shared\ntitle: Merge commits\ndescription: We merge.\ntype: decision\n" +
			"created: 2026-12-29\nupdated: 2026-12-29\nsuperseded_by: merge-commits-no-more\n\nmerge\n"},
	}
	for _, tt := range tests {
		if got := m.ok(tt.args...); got != tt.want {
			t.Errorf("memory %v = %q, want %q", tt.args, got, tt.want)
		}
	}

	t.Run("removing the replacement makes the old entry live again", func(t *testing.T) {
		if got := m.ok("remove", "merge-commits-no-more"); got != "removed merge-commits-no-more\ncleared superseded_by in merge-commits\n" {
			t.Errorf("remove stdout = %q", got)
		}
		if got := m.ok("list"); got != "merge-commits shared decision We merge.\n" {
			t.Errorf("list = %q", got)
		}
	})
}

func TestMemoryList(t *testing.T) {
	m := newMemoryTest(t, "repo")
	m.day = "2026-12-01"
	m.ok("save", "--title", "Beta", "--description", "Second letter.", "--type", "fact", "--tag", "git")
	m.ok("save", "--title", "Alpha", "--description", "First letter.", "--type", "fact")
	m.day = "2026-12-03"
	m.ok("save", "--title", "Gamma", "--description", "Third letter.", "--type", "gotcha", "--tag", "Git", "--tag", "ci")
	m.day = "2026-12-02"
	m.ok("save", "--title", "Delta", "--description", "Fourth letter.", "--type", "convention")

	const (
		alpha = "alpha shared fact First letter.\n"
		beta  = "beta shared fact Second letter.\n"
		gamma = "gamma shared gotcha Third letter.\n"
		delta = "delta shared convention Fourth letter.\n"
	)
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"newest first, then id", []string{"list"}, gamma + delta + alpha + beta},
		{"type", []string{"list", "--type", "fact"}, alpha + beta},
		{"tag, in any case", []string{"list", "--tag", "GIT"}, gamma + beta},
		{"type and tag", []string{"list", "--type=gotcha", "--tag=ci"}, gamma},
		{"nothing left", []string{"list", "--type", "decision"}, "memory: no entries\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := m.ok(tt.args...); got != tt.want {
				t.Errorf("stdout = %q, want %q", got, tt.want)
			}
		})
	}

	t.Run("an update moves an entry to the top", func(t *testing.T) {
		m.day = "2026-12-10"
		m.ok("update", "beta", "--description", "Second letter, revised.")
		if got := m.ok("list"); got != "beta shared fact Second letter, revised.\n"+gamma+delta+alpha {
			t.Errorf("stdout = %q", got)
		}
	})
}

// fill writes n entries straight into the store, numbered from 1, each a day
// newer than the one before. The first is dated the day after start.
func fill(t *testing.T, dir string, start string, n int, title func(i int) string) {
	t.Helper()
	day, err := time.Parse("2006-01-02", start)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= n; i++ {
		store := memory.Store{Dir: dir, Now: func() time.Time { return day.AddDate(0, 0, i) }}
		in := memory.SaveInput{Title: title(i), Description: fmt.Sprintf("Entry %d.", i), Type: "fact", Force: true}
		if _, _, err := store.Save(in); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMemoryListCap(t *testing.T) {
	m := newMemoryTest(t, "repo")
	fill(t, m.dir(), "2026-01-01", 200, func(i int) string { return fmt.Sprintf("Note %03d", i) })

	lines := strings.Split(m.ok("list"), "\n")
	if len(lines) != 201 || lines[0] != "note-200 shared fact Entry 200." || lines[199] != "note-001 shared fact Entry 1." || lines[200] != "" {
		t.Errorf("200 entries: %d lines, first %q, last %q; want all 200 and no notice", len(lines), lines[0], lines[len(lines)-2])
	}

	fill(t, m.dir(), "2025-01-01", 3, func(i int) string { return fmt.Sprintf("Extra %d", i) })

	lines = strings.Split(m.ok("list"), "\n")
	const notice = "memory: 3 more entries not shown; narrow with --type, --tag, or memory search"
	if len(lines) != 202 || lines[0] != "note-200 shared fact Entry 200." || lines[199] != "note-001 shared fact Entry 1." || lines[200] != notice {
		t.Errorf("203 entries: %d lines, first %q, 200th %q, last %q; want 200 entries then %q", len(lines), lines[0], lines[199], lines[len(lines)-2], notice)
	}

	var out struct {
		Entries []struct{ ID string }
		Omitted int
	}
	if err := json.Unmarshal([]byte(m.ok("list", "--json")), &out); err != nil || len(out.Entries) != 200 || out.Omitted != 3 {
		t.Errorf("json: %d entries, omitted %d, %v; want 200 and 3", len(out.Entries), out.Omitted, err)
	}
}

func TestMemorySearch(t *testing.T) {
	m := newMemoryTest(t, "repo")
	save := func(title, description, tag, body string) {
		t.Helper()
		args := []string{"save", "--force", "--title", title, "--description", description, "--type", "fact", "--body", body}
		if tag != "" {
			args = append(args, "--tag", tag)
		}
		m.ok(args...)
	}
	m.day = "2026-12-01"
	save("Squash merge policy", "X.", "", "")
	save("Merges, then SQUASHES", "Y.", "", "")
	save("History", "Z.", "", "We squash, then merge.")
	save("History rules", "Squash and merge.", "", "")
	save("Merge queue", "Q.", "", "")
	save("Tagged", "T.", "squash", "")
	save("Unrelated", "U.", "", "")
	m.day = "2026-12-05"
	save("Squash-merge rules", "R.", "", "")

	all := "squash-merge-rules shared fact R.\nmerges-then-squashes shared fact Y.\nsquash-merge-policy shared fact X.\nhistory-rules shared fact Squash and merge.\nhistory shared fact Z.\n"
	some := "merge-queue shared fact Q.\ntagged shared fact T.\n"
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"every word first, title over description over body", []string{"search", "squash", "merge"}, all + some},
		{"case and one quoted argument", []string{"search", "MERGE Squash"}, all + some},
		{"prefix", []string{"search", "hist"}, "history shared fact Z.\nhistory-rules shared fact Squash and merge.\n"},
		{"not the middle of a word", []string{"search", "quash"}, "memory: no match\n"},
		{"tag filter", []string{"search", "squash", "--tag", "squash"}, "tagged shared fact T.\n"},
		{"type filter", []string{"search", "squash", "--type", "gotcha"}, "memory: no match\n"},
		{"no match", []string{"search", "kubernetes"}, "memory: no match\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := m.ok(tt.args...); got != tt.want {
				t.Errorf("stdout = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestMemorySearchCap(t *testing.T) {
	m := newMemoryTest(t, "repo")
	fill(t, m.dir(), "2026-01-01", 20, func(i int) string { return fmt.Sprintf("Deploy step %02d", i) })

	lines := strings.Split(m.ok("search", "deploy"), "\n")
	if len(lines) != 21 || lines[0] != "deploy-step-20 shared fact Entry 20." || lines[19] != "deploy-step-01 shared fact Entry 1." {
		t.Errorf("20 matches: %d lines, first %q; want all 20 and no notice", len(lines), lines[0])
	}

	fill(t, m.dir(), "2025-01-01", 5, func(i int) string { return fmt.Sprintf("Deploy extra %d", i) })

	lines = strings.Split(m.ok("search", "deploy"), "\n")
	const notice = "memory: 5 more matched; add words or narrow with --type or --tag"
	if len(lines) != 22 || lines[0] != "deploy-step-20 shared fact Entry 20." || lines[19] != "deploy-step-01 shared fact Entry 1." || lines[20] != notice {
		t.Errorf("25 matches: %d lines, first %q, 20th %q, last %q; want 20 results then %q", len(lines), lines[0], lines[19], lines[len(lines)-2], notice)
	}
}

func TestMemoryJSON(t *testing.T) {
	m := newMemoryTest(t, "repo")

	steps := []struct {
		args []string
		want string
	}{
		{[]string{"list", "--json"}, `{"entries":[],"omitted":0}`},
		{[]string{"search", "merge", "--json"}, `{"results":[],"omitted":0}`},
		{
			[]string{"save", "--json", "--title", "Merge commits", "--description", "We \"merge\".", "--type", "decision", "--body", "Old <way>."},
			`{"id":"merge-commits","layer":"shared","supersedes":""}`,
		},
		{
			[]string{"save", "--title", "Squash only", "--description", "We squash.", "--type", "decision", "--tag", "git", "--supersedes", "merge-commits", "--json"},
			`{"id":"squash-only","layer":"shared","supersedes":"merge-commits"}`,
		},
		{
			[]string{"show", "merge-commits", "--json"},
			`{"id":"merge-commits","layer":"shared","also_in":"","title":"Merge commits","description":"We \"merge\".","type":"decision","created":"2026-12-29","updated":"2026-12-29","tags":[],"superseded_by":"squash-only","body":"Old <way>."}`,
		},
		{
			[]string{"list", "--json"},
			`{"entries":[{"id":"squash-only","layer":"shared","type":"decision","description":"We squash.","updated":"2026-12-29","tags":["git"],"superseded_by":"","overrides":""}],"omitted":0}`,
		},
		{
			[]string{"list", "--all", "--type", "decision", "--tag", "git", "--json"},
			`{"entries":[{"id":"squash-only","layer":"shared","type":"decision","description":"We squash.","updated":"2026-12-29","tags":["git"],"superseded_by":"","overrides":""}],"omitted":0}`,
		},
		{
			[]string{"search", "--json", "--all", "merge", "squash"},
			`{"results":[` +
				`{"id":"merge-commits","layer":"shared","type":"decision","description":"We \"merge\".","updated":"2026-12-29","tags":[],"superseded_by":"squash-only","overrides":"","match":"some"},` +
				`{"id":"squash-only","layer":"shared","type":"decision","description":"We squash.","updated":"2026-12-29","tags":["git"],"superseded_by":"","overrides":"","match":"some"}` +
				`],"omitted":0}`,
		},
		{[]string{"search", "squash", "--json"}, `{"results":[{"id":"squash-only","layer":"shared","type":"decision","description":"We squash.","updated":"2026-12-29","tags":["git"],"superseded_by":"","overrides":"","match":"all"}],"omitted":0}`},
		{[]string{"update", "merge-commits", "--type", "fact", "--json"}, `{"id":"merge-commits","layer":"shared","updated":"2026-12-29"}`},
		{[]string{"remove", "squash-only", "--json"}, `{"id":"squash-only","layer":"shared","cleared":["merge-commits"]}`},
		{[]string{"remove", "merge-commits", "--json"}, `{"id":"merge-commits","layer":"shared","cleared":[]}`},
	}
	for _, step := range steps {
		got := m.ok(step.args...)
		if got != step.want+"\n" {
			t.Errorf("memory %v:\n got %s\nwant %s", step.args, got, step.want)
		}
		if !json.Valid([]byte(got)) {
			t.Errorf("memory %v: output is not JSON", step.args)
		}
	}
}

func TestMemoryUsageErrors(t *testing.T) {
	m := newMemoryTest(t, "repo")
	m.ok("save", "--title", "Kept", "--description", "Stays as it is.", "--type", "fact", "--tag", "git")
	before := tree(t, m.dir())
	save := func(extra ...string) []string {
		return append([]string{"save", "--title", "T", "--description", "D", "--type", "fact"}, extra...)
	}

	tests := []struct {
		name       string
		args       []string
		wantStderr string
	}{
		{"save without title", []string{"save", "--description", "D", "--type", "fact"}, "memory save: --title is required"},
		{"save without description", []string{"save", "--title", "T", "--type", "fact"}, "memory save: --description is required"},
		{"save without type", []string{"save", "--title", "T", "--description", "D"}, "memory save: --type is required"},
		{"save with empty title", []string{"save", "--title", " ", "--description", "D", "--type", "fact"}, "memory save: title is empty"},
		{"save with a title that makes no id", []string{"save", "--title", "日本語", "--description", "D", "--type", "fact"}, "memory save: title \"日本語\" has no ASCII letters or digits to make an id from"},
		{"save with bad type", []string{"save", "--title", "T", "--description", "D", "--type", "idea"}, "memory save: unknown type \"idea\" (types: decision, convention, fact, gotcha)"},
		{"save with long description", []string{"save", "--title", "T", "--description", strings.Repeat("d", 151), "--type", "fact"}, "memory save: description is 151 characters; the limit is 150"},
		{"save with multi-line description", []string{"save", "--title", "T", "--description", "a\nb", "--type", "fact"}, "memory save: description must be one line"},
		{"save with bad tag", save("--tag", "two words"), "memory save: tag \"two words\": a tag is one lower-case word of letters, digits, - and _"},
		{"save with unknown flag", save("--nope"), "memory save: unknown flag \"--nope\""},
		{"save with a flag missing its value", save("--body"), "memory save: flag --body needs a value"},
		{"save with a flag given twice", save("--type", "fact"), "memory save: flag --type is given twice"},
		{"save with a value for a switch", save("--force=yes"), "memory save: flag --force takes no value"},
		{"save with a stray argument", save("stray"), "memory save: unexpected argument \"stray\""},
		{"list with a stray argument", []string{"list", "git"}, "memory list: unexpected argument \"git\""},
		{"list with bad type", []string{"list", "--type", "idea"}, "memory list: unknown type \"idea\" (types: decision, convention, fact, gotcha)"},
		{"search without words", []string{"search", "--all"}, "memory search: needs at least one word"},
		{"search with bad type", []string{"search", "word", "--type", "idea"}, "memory search: unknown type \"idea\" (types: decision, convention, fact, gotcha)"},
		{"show without id", []string{"show"}, "memory show: needs one entry id"},
		{"show with two ids", []string{"show", "a", "b"}, "memory show: needs one entry id"},
		{"update without id", []string{"update", "--title", "T"}, "memory update: needs one entry id"},
		{"update with nothing to change", []string{"update", "kept"}, "memory update: nothing to change"},
		{"update with tags and no tags", []string{"update", "kept", "--tag", "a", "--no-tags"}, "memory update: --tag and --no-tags cannot be used together"},
		{"update with bad type", []string{"update", "kept", "--type", "idea"}, "memory update: unknown type \"idea\" (types: decision, convention, fact, gotcha)"},
		{"update with empty title", []string{"update", "kept", "--title", ""}, "memory update: title is empty"},
		{"update with a save-only flag", []string{"update", "kept", "--force"}, "memory update: unknown flag \"--force\""},
		{"remove without id", []string{"remove"}, "memory remove: needs one entry id"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := m.run(tt.args...)
			if want := "cooktuff: " + tt.wantStderr + "\n"; code != 2 || stdout != "" || stderr != want {
				t.Errorf("code = %d, stdout = %q, stderr = %q; want 2, empty, %q", code, stdout, stderr, want)
			}
			if after := tree(t, m.dir()); !reflect.DeepEqual(after, before) {
				t.Errorf("memory folder changed: %q", after)
			}
		})
	}
}

func TestMemoryUnknownID(t *testing.T) {
	m := newMemoryTest(t, "repo")
	m.ok("save", "--title", "Squash merges only", "--description", "A.", "--type", "fact")
	m.ok("save", "--title", "Release notes", "--description", "B.", "--type", "fact")
	before := tree(t, m.dir())

	tests := []struct {
		args       []string
		wantStderr string
	}{
		{[]string{"show", "squash-merge-only"}, "cooktuff: memory show: no entry \"squash-merge-only\"; closest: squash-merges-only\n"},
		{[]string{"show", "release"}, "cooktuff: memory show: no entry \"release\"; closest: release-notes\n"},
		{[]string{"show", "Kubernetes Setup"}, "cooktuff: memory show: no entry \"Kubernetes Setup\"\n"},
		{[]string{"update", "relase-notes", "--type", "gotcha"}, "cooktuff: memory update: no entry \"relase-notes\"; closest: release-notes\n"},
		{[]string{"remove", "release-note"}, "cooktuff: memory remove: no entry \"release-note\"; closest: release-notes\n"},
	}
	for _, tt := range tests {
		code, stdout, stderr := m.run(tt.args...)
		if code != 1 || stdout != "" || stderr != tt.wantStderr {
			t.Errorf("memory %v: code = %d, stdout = %q, stderr = %q; want 1, empty, %q", tt.args, code, stdout, stderr, tt.wantStderr)
		}
	}
	if after := tree(t, m.dir()); !reflect.DeepEqual(after, before) {
		t.Errorf("memory folder changed: %q", after)
	}
}

func TestMemoryFileThatDoesNotParse(t *testing.T) {
	m := newMemoryTest(t, "repo")
	m.ok("save", "--title", "Good", "--description", "Fine.", "--type", "fact")
	broken := filepath.Join(m.dir(), "broken.md")
	writeFile(t, broken, "---\ntitle: a: b\n---\nKeep me.\n")
	problem := "cooktuff: memory: skipped " + broken + ": title: value \"a: b\" needs quotes\n"

	reads := []struct {
		args       []string
		wantStdout string
	}{
		{[]string{"list"}, "good shared fact Fine.\n"},
		{[]string{"list", "--json"}, `{"entries":[{"id":"good","layer":"shared","type":"fact","description":"Fine.","updated":"2026-12-29","tags":[],"superseded_by":"","overrides":""}],"omitted":0}` + "\n"},
		{[]string{"search", "keep"}, "memory: no match\n"},
		{[]string{"save", "--title", "Another", "--description", "More.", "--type", "fact"}, "another\n"},
		{[]string{"remove", "another"}, "removed another\n"},
	}
	for _, tt := range reads {
		code, stdout, stderr := m.run(tt.args...)
		if code != 0 || stdout != tt.wantStdout || stderr != problem {
			t.Errorf("memory %v: code = %d, stdout = %q, stderr = %q; want 0, %q, %q", tt.args, code, stdout, stderr, tt.wantStdout, problem)
		}
	}

	direct := "cooktuff: memory %s: " + broken + ": title: value \"a: b\" needs quotes\n"
	for _, args := range [][]string{{"show", "broken"}, {"update", "broken", "--title", "Fixed"}, {"remove", "broken"}} {
		code, stdout, stderr := m.run(args...)
		if want := fmt.Sprintf(direct, args[0]); code != 1 || stdout != "" || stderr != want {
			t.Errorf("memory %v: code = %d, stdout = %q, stderr = %q; want 1, empty, %q", args, code, stdout, stderr, want)
		}
	}
	code, _, stderr := m.run("save", "--title", "Broken", "--description", "Same id.", "--type", "fact")
	if want := "cooktuff: memory save: entry \"broken\" already exists in the shared layer; use memory update\n"; code != 1 || stderr != want {
		t.Errorf("save over the file: code = %d, stderr = %q; want 1, %q", code, stderr, want)
	}

	if got := readFile(t, broken); got != "---\ntitle: a: b\n---\nKeep me.\n" {
		t.Errorf("the file was changed: %q", got)
	}
}

func TestMemoryLongBodyWarning(t *testing.T) {
	m := newMemoryTest(t, "repo")
	const warning = "cooktuff: memory: body is 4001 characters, over 4000; consider splitting the entry\n"

	code, stdout, stderr := m.run("save", "--title", "Fits", "--description", "D.", "--type", "fact", "--body", strings.Repeat("é", 4000))
	if code != 0 || stdout != "fits\n" || stderr != "" {
		t.Errorf("4000 characters: code = %d, stdout = %q, stderr = %q; want no warning", code, stdout, stderr)
	}

	code, stdout, stderr = m.withStdin(strings.Repeat("é", 4001)).run("save", "--title", "Long", "--description", "E.", "--type", "fact")
	if code != 0 || stdout != "long\n" || stderr != warning {
		t.Errorf("save: code = %d, stdout = %q, stderr = %q; want 0, the id, %q", code, stdout, stderr, warning)
	}
	if got := tree(t, m.dir())["long.md"]; !strings.HasSuffix(got, "---\n\n"+strings.Repeat("é", 4001)+"\n") {
		t.Error("the long body was not saved whole")
	}

	code, stdout, stderr = m.run("update", "fits", "--body", strings.Repeat("x", 4001))
	if code != 0 || stdout != "updated fits\n" || stderr != warning {
		t.Errorf("update: code = %d, stdout = %q, stderr = %q; want 0, %q", code, stdout, stderr, warning)
	}
}

// gitRemote answers the git questions the machine location asks: the origin
// URL and where the project sits in its repository.
func gitRemote(remote, prefix string) func(string, ...string) (string, error) {
	return func(program string, args ...string) (string, error) {
		switch command := strings.Join(append([]string{program}, args[2:]...), " "); {
		case args[0] != "-C":
			return "", fmt.Errorf("git was not pointed at the project: %v", args)
		case command == "git config --get remote.origin.url" && remote != "":
			return remote + "\n", nil
		case command == "git rev-parse --show-prefix" && remote != "":
			return prefix + "\n", nil
		}
		return "", errors.New("exit status 1")
	}
}

// machineFolders returns the project folders in the application folder.
func machineFolders(t *testing.T, appDir string) []string {
	t.Helper()
	list, err := os.ReadDir(filepath.Join(appDir, "memory"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	var names []string
	for _, f := range list {
		names = append(names, f.Name())
	}
	return names
}

func TestMemoryMachineLocation(t *testing.T) {
	appDir := t.TempDir()
	project := func(remote, prefix string) *memoryTest {
		m := newMemoryTest(t, "machine")
		m.env.AppDir = appDir
		m.env.RunProgram = gitRemote(remote, prefix)
		return m
	}
	one := project("git@github.com:zoldecklabs/cooktuff.git", "")
	two := project("", "")

	one.ok("save", "--title", "From one", "--description", "First project.", "--type", "fact")
	two.ok("save", "--title", "From two", "--description", "Second project.", "--type", "fact")

	if got := one.ok("list"); got != "from-one personal fact First project.\n" {
		t.Errorf("project one lists %q", got)
	}
	if got := two.ok("list"); got != "from-two personal fact Second project.\n" {
		t.Errorf("project two lists %q", got)
	}
	folders := machineFolders(t, appDir)
	if len(folders) != 2 || !strings.HasPrefix(folders[0], "cooktuff-") && !strings.HasPrefix(folders[1], "cooktuff-") {
		t.Fatalf("machine folders = %v, want two, one named after the remote", folders)
	}
	for _, m := range []*memoryTest{one, two} {
		if files := tree(t, m.env.WorkDir); len(files) != 1 {
			t.Errorf("project folder has %v, want only its config", files)
		}
	}

	t.Run("project.json says which project a folder holds", func(t *testing.T) {
		rootOne, err := filepath.EvalSymlinks(one.env.WorkDir)
		if err != nil {
			t.Fatal(err)
		}
		rootTwo, err := filepath.EvalSymlinks(two.env.WorkDir)
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]bool{
			fmt.Sprintf("{\n  \"root\": %q,\n  \"remote\": \"git@github.com:zoldecklabs/cooktuff.git\"\n}\n", rootOne): true,
			fmt.Sprintf("{\n  \"root\": %q,\n  \"remote\": \"\"\n}\n", rootTwo):                                        true,
		}
		for _, folder := range folders {
			info := readFile(t, filepath.Join(appDir, "memory", folder, "project.json"))
			if !want[info] {
				t.Errorf("%s/project.json = %q", folder, info)
			}
			delete(want, info)
		}
	})

	t.Run("a subfolder of the project uses the same folder", func(t *testing.T) {
		for _, m := range []*memoryTest{one, two} {
			sub := *m
			sub.env.WorkDir = filepath.Join(m.env.WorkDir, "packages", "api")
			if err := os.MkdirAll(sub.env.WorkDir, 0o755); err != nil {
				t.Fatal(err)
			}
			if got, want := sub.ok("list"), m.ok("list"); got != want {
				t.Errorf("from a subfolder: %q, want %q", got, want)
			}
		}
	})

	t.Run("another checkout of the same remote uses the same folder", func(t *testing.T) {
		clone := project("https://github.com/zoldecklabs/cooktuff", "")
		if got := clone.ok("list"); got != "from-one personal fact First project.\n" {
			t.Errorf("the clone lists %q", got)
		}
		clone.ok("save", "--title", "From the clone", "--description", "Shared.", "--type", "fact")
		if got := one.ok("search", "clone"); got != "from-the-clone personal fact Shared.\n" {
			t.Errorf("project one finds %q", got)
		}
	})

	t.Run("a second project in the same repository has its own folder", func(t *testing.T) {
		nested := project("git@github.com:zoldecklabs/cooktuff.git", "packages/api/")
		if got := nested.ok("list"); got != "memory: no entries\n" {
			t.Errorf("the nested project lists %q", got)
		}
	})

	if got := machineFolders(t, appDir); len(got) != 2 {
		t.Errorf("machine folders = %v, want still two: reading creates none", got)
	}
}

func TestMemorySharedLayerFromASubfolder(t *testing.T) {
	m := newMemoryTest(t, "repo")
	root := m.env.WorkDir
	m.env.WorkDir = filepath.Join(root, "internal", "cli")
	if err := os.MkdirAll(m.env.WorkDir, 0o755); err != nil {
		t.Fatal(err)
	}

	m.ok("save", "--title", "From below", "--description", "Saved in a subfolder.", "--type", "fact")

	if _, err := os.Stat(filepath.Join(root, ".cooktuff", "memory", "from-below.md")); err != nil {
		t.Errorf("the entry is not in the project root: %v", err)
	}
	if files := tree(t, m.env.AppDir); len(files) != 0 {
		t.Errorf("the application folder has %v, want nothing", files)
	}
}

func TestMemoryPreferredLayerDefaultsToPersonal(t *testing.T) {
	m := newMemoryTest(t, "machine")
	writeFile(t, filepath.Join(m.env.WorkDir, ".cooktuff", "config.toml"), "")

	m.ok("save", "--title", "Default", "--description", "No location set.", "--type", "fact")

	if got := m.ok("list"); got != "default personal fact No location set.\n" {
		t.Errorf("list = %q, want the entry in the personal layer", got)
	}
}

func TestMemoryInvalidConfig(t *testing.T) {
	m := newMemoryTest(t, "cloud")

	code, stdout, stderr := m.run("list")

	want := "cooktuff: config " + filepath.Join(m.env.WorkDir, ".cooktuff", "config.toml") + ": memory.location: must be \"repo\" or \"machine\", got \"cloud\"\n"
	if code != 1 || stdout != "" || stderr != want {
		t.Errorf("code = %d, stdout = %q, stderr = %q; want 1, empty, %q", code, stdout, stderr, want)
	}
}

// prefer rewrites the project config to prefer the repo or machine layer.
func (m *memoryTest) prefer(location string) {
	m.t.Helper()
	// Subfolder tests move WorkDir; the config stays where the layer is.
	writeFile(m.t, filepath.Join(filepath.Dir(m.dir()), "config.toml"), "[memory]\nlocation = \""+location+"\"\n")
}

// personalDir is the personal memory folder, once something is saved there.
func (m *memoryTest) personalDir() string {
	m.t.Helper()
	folders := machineFolders(m.t, m.env.AppDir)
	if len(folders) != 1 {
		m.t.Fatalf("machine folders = %v, want one", folders)
	}
	return filepath.Join(m.env.AppDir, "memory", folders[0])
}

func entryFiles(t *testing.T, dir string) []string {
	t.Helper()
	names := []string{}
	for name := range tree(t, dir) {
		if strings.HasSuffix(name, ".md") {
			names = append(names, name)
		}
	}
	return names
}

func TestMemorySaveChoosesALayer(t *testing.T) {
	tests := []struct {
		name      string
		location  string
		flag      string
		wantLayer string
	}{
		{"machine preference", "machine", "", "personal"},
		{"repo preference", "repo", "", "shared"},
		{"machine preference with --shared", "machine", "--shared", "shared"},
		{"repo preference with --personal", "repo", "--personal", "personal"},
		{"repo preference with --shared", "repo", "--shared", "shared"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newMemoryTest(t, tt.location)
			args := []string{"save", "--json", "--title", "Layered", "--description", "D.", "--type", "fact"}
			if tt.flag != "" {
				args = append(args, tt.flag)
			}

			got := m.ok(args...)

			if want := `{"id":"layered","layer":"` + tt.wantLayer + `","supersedes":""}` + "\n"; got != want {
				t.Errorf("stdout = %q, want %q", got, want)
			}
			shared := entryFiles(t, m.dir())
			personal := entryFiles(t, filepath.Join(m.env.AppDir, "memory"))
			if (tt.wantLayer == "shared") != (len(shared) == 1) || (tt.wantLayer == "personal") != (len(personal) == 1) {
				t.Errorf("shared files = %v, personal files = %v; want one entry in %s only", shared, personal, tt.wantLayer)
			}
			// Only the layer written to gets a folder.
			if _, err := os.Stat(m.dir()); (err == nil) != (tt.wantLayer == "shared") {
				t.Errorf("shared folder: stat = %v", err)
			}
			if folders := machineFolders(t, m.env.AppDir); (len(folders) == 1) != (tt.wantLayer == "personal") {
				t.Errorf("personal folders = %v", folders)
			}
			if got, want := m.ok("list"), "layered "+tt.wantLayer+" fact D.\n"; got != want {
				t.Errorf("list = %q, want %q", got, want)
			}
		})
	}
}

func TestMemoryBothLayerFlags(t *testing.T) {
	m := newMemoryTest(t, "repo")
	for _, args := range [][]string{
		{"save", "--title", "T", "--description", "D", "--type", "fact"},
		{"list"},
		{"search", "word"},
		{"show", "some-id"},
		{"update", "some-id", "--title", "T"},
		{"remove", "some-id"},
	} {
		code, stdout, stderr := m.run(append(args, "--shared", "--personal")...)
		want := "cooktuff: memory " + args[0] + ": --shared and --personal cannot be used together\n"
		if code != 2 || stdout != "" || stderr != want {
			t.Errorf("memory %v: code = %d, stdout = %q, stderr = %q; want 2, empty, %q", args, code, stdout, stderr, want)
		}
	}
	if files := tree(t, m.dir()); len(files) != 0 {
		t.Errorf("files written: %v", files)
	}
}

func TestMemoryMissingLayerFolders(t *testing.T) {
	m := newMemoryTest(t, "machine")

	for _, args := range [][]string{{"list"}, {"list", "--shared"}, {"list", "--personal"}} {
		if got := m.ok(args...); got != "memory: no entries\n" {
			t.Errorf("memory %v = %q", args, got)
		}
	}
	if got := m.ok("search", "word"); got != "memory: no match\n" {
		t.Errorf("search = %q", got)
	}
	code, _, stderr := m.run("show", "nothing")
	if code != 1 || stderr != "cooktuff: memory show: no entry \"nothing\"\n" {
		t.Errorf("show: code = %d, stderr = %q", code, stderr)
	}
	if files := tree(t, m.env.AppDir); len(files) != 0 {
		t.Errorf("the application folder has %v, want nothing", files)
	}
	if _, err := os.Stat(m.dir()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the shared folder was created: %v", err)
	}

	// One layer present, the other missing.
	m.ok("save", "--shared", "--title", "Team rule", "--description", "A.", "--type", "fact")
	if got := m.ok("list"); got != "team-rule shared fact A.\n" {
		t.Errorf("list = %q", got)
	}
	if got := m.ok("list", "--personal"); got != "memory: no entries\n" {
		t.Errorf("list --personal = %q", got)
	}
}

func TestMemoryReadsBothLayers(t *testing.T) {
	m := newMemoryTest(t, "machine")
	m.day = "2026-12-01"
	m.ok("save", "--shared", "--title", "Team rule", "--description", "Squash merges.", "--type", "decision", "--tag", "git")
	m.day = "2026-12-02"
	m.ok("save", "--title", "My note", "--description", "Squash locally first.", "--type", "gotcha")

	const (
		mine = "my-note personal gotcha Squash locally first.\n"
		team = "team-rule shared decision Squash merges.\n"
	)
	tests := []struct {
		args []string
		want string
	}{
		{[]string{"list"}, mine + team},
		{[]string{"list", "--shared"}, team},
		{[]string{"list", "--personal"}, mine},
		{[]string{"list", "--tag", "git"}, team},
		{[]string{"search", "squash"}, mine + team},
		{[]string{"search", "squash", "--shared"}, team},
		{[]string{"search", "squash", "--personal"}, mine},
		{[]string{"show", "team-rule"}, "id: team-rule\nlayer: shared\ntitle: Team rule\ndescription: Squash merges.\ntype: decision\ncreated: 2026-12-01\nupdated: 2026-12-01\ntags: git\n"},
		{[]string{"show", "my-note"}, "id: my-note\nlayer: personal\ntitle: My note\ndescription: Squash locally first.\ntype: gotcha\ncreated: 2026-12-02\nupdated: 2026-12-02\n"},
		{[]string{"show", "team-rule", "--shared"}, "id: team-rule\nlayer: shared\ntitle: Team rule\ndescription: Squash merges.\ntype: decision\ncreated: 2026-12-01\nupdated: 2026-12-01\ntags: git\n"},
		{
			[]string{"list", "--json"},
			`{"entries":[` +
				`{"id":"my-note","layer":"personal","type":"gotcha","description":"Squash locally first.","updated":"2026-12-02","tags":[],"superseded_by":"","overrides":""},` +
				`{"id":"team-rule","layer":"shared","type":"decision","description":"Squash merges.","updated":"2026-12-01","tags":["git"],"superseded_by":"","overrides":""}` +
				`],"omitted":0}` + "\n",
		},
		{
			[]string{"search", "locally", "--json"},
			`{"results":[{"id":"my-note","layer":"personal","type":"gotcha","description":"Squash locally first.","updated":"2026-12-02","tags":[],"superseded_by":"","overrides":"","match":"all"}],"omitted":0}` + "\n",
		},
		{
			[]string{"show", "my-note", "--json"},
			`{"id":"my-note","layer":"personal","also_in":"","title":"My note","description":"Squash locally first.","type":"gotcha","created":"2026-12-02","updated":"2026-12-02","tags":[],"superseded_by":"","body":""}` + "\n",
		},
	}
	for _, tt := range tests {
		if got := m.ok(tt.args...); got != tt.want {
			t.Errorf("memory %v:\n got %q\nwant %q", tt.args, got, tt.want)
		}
	}

	// A layer flag on show looks in that layer only.
	code, stdout, stderr := m.run("show", "team-rule", "--personal")
	if code != 1 || stdout != "" || stderr != "cooktuff: memory show: no entry \"team-rule\"\n" {
		t.Errorf("show --personal: code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}

	t.Run("update and remove find the layer of an id that only one holds", func(t *testing.T) {
		m.day = "2026-12-10"
		if got := m.ok("update", "team-rule", "--description", "Always squash.", "--json"); got != `{"id":"team-rule","layer":"shared","updated":"2026-12-10"}`+"\n" {
			t.Errorf("update = %q", got)
		}
		if got := m.ok("list", "--shared"); got != "team-rule shared decision Always squash.\n" {
			t.Errorf("list --shared = %q", got)
		}
		if got := m.ok("remove", "team-rule", "--json"); got != `{"id":"team-rule","layer":"shared","cleared":[]}`+"\n" {
			t.Errorf("remove = %q", got)
		}
		if got := m.ok("list"); got != mine {
			t.Errorf("list = %q", got)
		}
	})
}

func TestMemorySameIDInBothLayers(t *testing.T) {
	m := newMemoryTest(t, "machine")
	m.day = "2026-12-01"
	m.ok("save", "--shared", "--title", "Deploy steps", "--description", "Team way.", "--type", "fact", "--body", "Team body.")
	m.day = "2026-12-02"

	t.Run("save refuses an id of the other layer, and names the layer", func(t *testing.T) {
		code, stdout, stderr := m.run("save", "--title", "Deploy steps", "--description", "My way.", "--type", "fact")
		want := "cooktuff: memory save: entry \"deploy-steps\" already exists in the shared layer (Deploy steps); " +
			"use memory update, or re-run with --force to also save it in the personal layer\n"
		if code != 1 || stdout != "" || stderr != want {
			t.Errorf("code = %d, stdout = %q, stderr = %q; want 1, empty, %q", code, stdout, stderr, want)
		}
		if folders := machineFolders(t, m.env.AppDir); len(folders) != 0 {
			t.Errorf("personal folders = %v, want nothing written", folders)
		}
	})

	if got := m.ok("save", "--force", "--title", "Deploy steps", "--description", "My way.", "--type", "fact", "--body", "My body."); got != "deploy-steps\n" {
		t.Fatalf("forced save = %q", got)
	}

	t.Run("--force does not replace an entry of the same layer", func(t *testing.T) {
		for layer, flag := range map[string]string{"personal": "--personal", "shared": "--shared"} {
			code, _, stderr := m.run("save", "--force", flag, "--title", "Deploy steps", "--description", "Again.", "--type", "fact")
			want := "cooktuff: memory save: entry \"deploy-steps\" already exists in the " + layer + " layer (Deploy steps); use memory update\n"
			if code != 1 || stderr != want {
				t.Errorf("%s: code = %d, stderr = %q; want 1, %q", flag, code, stderr, want)
			}
		}
	})

	const (
		mine      = "deploy-steps personal fact My way."
		team      = "deploy-steps shared fact Team way."
		showMine  = "title: Deploy steps\ndescription: My way.\ntype: fact\ncreated: 2026-12-02\nupdated: 2026-12-02\n\nMy body.\n"
		showTeam  = "title: Deploy steps\ndescription: Team way.\ntype: fact\ncreated: 2026-12-01\nupdated: 2026-12-01\n\nTeam body.\n"
		alsoMine  = "also in: personal (another entry with this id; show it with --personal)\n"
		alsoTeam  = "also in: shared (another entry with this id; show it with --shared)\n"
		headMine  = "id: deploy-steps\nlayer: personal\n"
		headTeam  = "id: deploy-steps\nlayer: shared\n"
		jsonEntry = `{"id":"deploy-steps","layer":"%s","type":"fact","description":"%s","updated":"%s","tags":[],"superseded_by":"","overrides":"%s"`
	)
	tests := []struct {
		location string
		args     []string
		want     string
	}{
		{"machine", []string{"list"}, mine + " (overrides shared)\n"},
		{"machine", []string{"search", "deploy"}, mine + " (overrides shared)\n"},
		{"machine", []string{"search", "team"}, "memory: no match\n"},
		{"machine", []string{"list", "--shared"}, team + "\n"},
		{"machine", []string{"list", "--personal"}, mine + "\n"},
		{"machine", []string{"show", "deploy-steps"}, headMine + alsoTeam + showMine},
		{"machine", []string{"show", "deploy-steps", "--shared"}, headTeam + showTeam},
		{"machine", []string{"show", "deploy-steps", "--personal"}, headMine + showMine},
		{"machine", []string{"list", "--json"}, `{"entries":[` + fmt.Sprintf(jsonEntry, "personal", "My way.", "2026-12-02", "shared") + `}],"omitted":0}` + "\n"},
		{"machine", []string{"search", "way", "--json"}, `{"results":[` + fmt.Sprintf(jsonEntry, "personal", "My way.", "2026-12-02", "shared") + `,"match":"all"}],"omitted":0}` + "\n"},
		{"machine", []string{"show", "deploy-steps", "--json"}, `{"id":"deploy-steps","layer":"personal","also_in":"shared","title":"Deploy steps","description":"My way.","type":"fact","created":"2026-12-02","updated":"2026-12-02","tags":[],"superseded_by":"","body":"My body."}` + "\n"},
		{"repo", []string{"list"}, team + " (overrides personal)\n"},
		{"repo", []string{"search", "deploy"}, team + " (overrides personal)\n"},
		{"repo", []string{"search", "my"}, "memory: no match\n"},
		{"repo", []string{"list", "--personal"}, mine + "\n"},
		{"repo", []string{"show", "deploy-steps"}, headTeam + alsoMine + showTeam},
		{"repo", []string{"show", "deploy-steps", "--personal"}, headMine + showMine},
		{"repo", []string{"list", "--json"}, `{"entries":[` + fmt.Sprintf(jsonEntry, "shared", "Team way.", "2026-12-01", "personal") + `}],"omitted":0}` + "\n"},
		{"repo", []string{"show", "deploy-steps", "--shared", "--json"}, `{"id":"deploy-steps","layer":"shared","also_in":"","title":"Deploy steps","description":"Team way.","type":"fact","created":"2026-12-01","updated":"2026-12-01","tags":[],"superseded_by":"","body":"Team body."}` + "\n"},
	}
	for _, tt := range tests {
		m.prefer(tt.location)
		if got := m.ok(tt.args...); got != tt.want {
			t.Errorf("prefer %s, memory %v:\n got %q\nwant %q", tt.location, tt.args, got, tt.want)
		}
	}

	t.Run("update and remove refuse to guess the layer", func(t *testing.T) {
		before := [2]map[string]string{tree(t, m.dir()), tree(t, m.personalDir())}
		for _, location := range []string{"machine", "repo"} {
			m.prefer(location)
			for _, args := range [][]string{{"update", "deploy-steps", "--type", "gotcha"}, {"remove", "deploy-steps"}} {
				code, stdout, stderr := m.run(args...)
				want := "cooktuff: memory " + args[0] + ": entry \"deploy-steps\" is in both layers; add --shared or --personal\n"
				if code != 1 || stdout != "" || stderr != want {
					t.Errorf("prefer %s, memory %v: code = %d, stdout = %q, stderr = %q; want 1, empty, %q", location, args, code, stdout, stderr, want)
				}
			}
		}
		if after := [2]map[string]string{tree(t, m.dir()), tree(t, m.personalDir())}; !reflect.DeepEqual(after, before) {
			t.Errorf("files changed: %q", after)
		}
	})

	t.Run("with a layer flag they change that layer only", func(t *testing.T) {
		m.prefer("machine")
		personalBefore := tree(t, m.personalDir())
		m.day = "2026-12-20"

		if got := m.ok("update", "deploy-steps", "--shared", "--description", "Team way, revised."); got != "updated deploy-steps\n" {
			t.Errorf("update = %q", got)
		}
		if got := m.ok("list", "--shared"); got != "deploy-steps shared fact Team way, revised.\n" {
			t.Errorf("list --shared = %q", got)
		}
		if after := tree(t, m.personalDir()); !reflect.DeepEqual(after, personalBefore) {
			t.Errorf("the personal layer changed: %q", after)
		}

		sharedBefore := tree(t, m.dir())
		if got := m.ok("remove", "deploy-steps", "--personal"); got != "removed deploy-steps\n" {
			t.Errorf("remove = %q", got)
		}
		if after := tree(t, m.dir()); !reflect.DeepEqual(after, sharedBefore) {
			t.Errorf("the shared layer changed: %q", after)
		}
		if got := m.ok("list"); got != "deploy-steps shared fact Team way, revised.\n" {
			t.Errorf("list = %q, want the shared entry, no longer overridden", got)
		}
	})
}

func TestMemoryNearMatchInTheOtherLayer(t *testing.T) {
	m := newMemoryTest(t, "machine")
	m.ok("save", "--shared", "--title", "Squash merges only", "--description", "Team rule.", "--type", "decision")

	code, stdout, stderr := m.run("save", "--title", "Squash merges always", "--description", "Mine.", "--type", "fact")

	want := "cooktuff: memory save: similar entries exist:\n" +
		"  squash-merges-only shared decision Team rule.\n" +
		"re-run with --force if the new entry is different, or use memory update to change one\n"
	if code != 1 || stdout != "" || stderr != want {
		t.Errorf("code = %d, stdout = %q, stderr = %q; want 1, empty, %q", code, stdout, stderr, want)
	}
	if folders := machineFolders(t, m.env.AppDir); len(folders) != 0 {
		t.Errorf("personal folders = %v, want nothing written", folders)
	}
	if got := m.ok("save", "--force", "--title", "Squash merges always", "--description", "Mine.", "--type", "fact"); got != "squash-merges-always\n" {
		t.Errorf("forced save = %q", got)
	}
}

func TestMemorySupersedesStaysInOneLayer(t *testing.T) {
	m := newMemoryTest(t, "machine")
	m.ok("save", "--shared", "--title", "Team old", "--description", "A.", "--type", "fact")
	m.ok("save", "--title", "Mine old", "--description", "B.", "--type", "fact")
	before := [2]map[string]string{tree(t, m.dir()), tree(t, m.personalDir())}

	tests := []struct {
		args       []string
		wantStderr string
	}{
		{
			[]string{"save", "--title", "Fresh one", "--description", "C.", "--type", "fact", "--supersedes", "team-old"},
			"cooktuff: memory save: entry \"team-old\" is in the shared layer and the new entry goes to the personal layer; --supersedes needs both in one layer\n",
		},
		{
			[]string{"save", "--shared", "--title", "Fresh one", "--description", "C.", "--type", "fact", "--supersedes", "mine-old"},
			"cooktuff: memory save: entry \"mine-old\" is in the personal layer and the new entry goes to the shared layer; --supersedes needs both in one layer\n",
		},
	}
	for _, tt := range tests {
		code, stdout, stderr := m.run(tt.args...)
		if code != 1 || stdout != "" || stderr != tt.wantStderr {
			t.Errorf("memory %v: code = %d, stdout = %q, stderr = %q; want 1, empty, %q", tt.args, code, stdout, stderr, tt.wantStderr)
		}
	}
	if after := [2]map[string]string{tree(t, m.dir()), tree(t, m.personalDir())}; !reflect.DeepEqual(after, before) {
		t.Errorf("files changed: %q", after)
	}

	if got := m.ok("save", "--shared", "--title", "Team new", "--description", "D.", "--type", "fact", "--supersedes", "team-old"); got != "team-new\nsuperseded team-old\n" {
		t.Errorf("same-layer supersede = %q", got)
	}
	// Hiding is per layer: the personal entry is untouched and still listed.
	if got := m.ok("list"); got != "mine-old personal fact B.\nteam-new shared fact D.\n" {
		t.Errorf("list = %q", got)
	}
	if got := m.ok("list", "--all", "--shared"); got != "team-new shared fact D.\nteam-old shared fact A. (superseded by team-new)\n" {
		t.Errorf("list --all --shared = %q", got)
	}
}
