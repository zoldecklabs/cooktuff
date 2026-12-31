package memory_test

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/zoldecklabs/cooktuff/internal/memory"
)

func clock(day string) func() time.Time {
	return func() time.Time {
		at, err := time.Parse("2006-01-02", day)
		if err != nil {
			panic(err)
		}
		return at
	}
}

func newStore(t *testing.T) memory.Store {
	t.Helper()
	return memory.Store{Dir: filepath.Join(t.TempDir(), "memory"), Now: clock("2026-12-29")}
}

func save(t *testing.T, s memory.Store, in memory.SaveInput) memory.Entry {
	t.Helper()
	e, problems, err := s.Save(in)
	if err != nil || len(problems) != 0 {
		t.Fatalf("Save(%q): err = %v, problems = %v", in.Title, err, problems)
	}
	return e
}

func fileNames(t *testing.T, dir string) []string {
	t.Helper()
	list, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range list {
		names = append(names, f.Name())
	}
	return names
}

const specExample = `---
title: Squash merges only
description: Pull requests are squash-merged; the title becomes the commit on main.
type: decision
created: 2026-12-29
updated: 2026-12-29
tags: [git, workflow]
---

One pull request, one commit, one changelog line.

Why: the version number and release notes are computed from commits on main.
`

var specEntry = memory.Entry{
	Title:       "Squash merges only",
	Description: "Pull requests are squash-merged; the title becomes the commit on main.",
	Type:        "decision",
	Created:     "2026-12-29",
	Updated:     "2026-12-29",
	Tags:        []string{"git", "workflow"},
	Body:        "One pull request, one commit, one changelog line.\n\nWhy: the version number and release notes are computed from commits on main.",
}

func TestFormatWritesTheDocumentedFile(t *testing.T) {
	if got := string(memory.Format(specEntry)); got != specExample {
		t.Errorf("Format = %q, want %q", got, specExample)
	}
}

func TestParseAcceptsABodyRightAfterTheFrontmatter(t *testing.T) {
	handWritten := strings.Replace(specExample, "---\n\nOne", "---\nOne", 1)

	got, err := memory.Parse([]byte(handWritten))

	if err != nil || !reflect.DeepEqual(got, specEntry) {
		t.Errorf("Parse = %+v, %v; want %+v", got, err, specEntry)
	}
}

func TestFormatParseRoundTrip(t *testing.T) {
	base := memory.Entry{Title: "T", Description: "D", Type: "fact", Created: "2026-01-02", Updated: "2026-03-04"}
	with := func(change func(*memory.Entry)) memory.Entry {
		e := base
		change(&e)
		return e
	}
	tests := []struct {
		name  string
		entry memory.Entry
	}{
		{"plain", base},
		{"colon, quotes, hash, brackets", with(func(e *memory.Entry) {
			e.Title = `Fix: the "thing" #1 [draft]`
			e.Description = `It's 100% {done}, really: yes # no`
		})},
		{"non-ASCII", with(func(e *memory.Entry) {
			e.Title = "Años de café — 日本語"
			e.Description = "naïve: «citas» y ñandú"
		})},
		{"leading dash", with(func(e *memory.Entry) { e.Title = "- dash"; e.Description = "-dash" })},
		{"leading quote", with(func(e *memory.Entry) { e.Title = `'single'`; e.Description = `"double"` })},
		{"backslash", with(func(e *memory.Entry) { e.Title = `C:\path "q" \n`; e.Description = `a\` })},
		{"looks like another YAML type", with(func(e *memory.Entry) { e.Title = "true"; e.Description = "2026" })},
		{"leading bracket and at", with(func(e *memory.Entry) { e.Title = "[wip] thing"; e.Description = "@owner decides" })},
		{"trailing colon", with(func(e *memory.Entry) { e.Title = "Note:"; e.Description = "a :b" })},
		{"tags and superseded_by", with(func(e *memory.Entry) {
			e.Tags = []string{"git", "ci-cd", "go_1"}
			e.SupersededBy = "newer-entry"
		})},
		{"body with --- lines", with(func(e *memory.Entry) {
			e.Body = "before\n---\ntitle: not a field\n---\n\nafter"
		})},
		{"body starting with ---", with(func(e *memory.Entry) { e.Body = "---\nrule\n---" })},
		{"indented body", with(func(e *memory.Entry) { e.Body = "    code\n\ttab\ntrailing space " })},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := memory.Parse(memory.Format(tt.entry))
			if err != nil {
				t.Fatalf("Parse: %v\nfile:\n%s", err, memory.Format(tt.entry))
			}
			if !reflect.DeepEqual(got, tt.entry) {
				t.Errorf("round trip = %+v, want %+v\nfile:\n%s", got, tt.entry, memory.Format(tt.entry))
			}
		})
	}
}

func TestParseRejects(t *testing.T) {
	valid := "title: T\ndescription: D\ntype: fact\ncreated: 2026-01-02\nupdated: 2026-01-02\n"
	tests := []struct {
		name    string
		file    string
		wantErr string
	}{
		{"no frontmatter", "just text\n", "first line must be ---"},
		{"frontmatter not closed", "---\n" + valid + "body\n", "not `key: value`"},
		{"end of file before the closing line", "---\n" + valid, "frontmatter is not closed"},
		{"unknown field", "---\n" + valid + "owner: me\n---\n", `unknown field "owner"`},
		{"field twice", "---\n" + valid + "title: U\n---\n", `field "title" is set twice`},
		{"missing title", "---\ndescription: D\ntype: fact\ncreated: 2026-01-02\nupdated: 2026-01-02\n---\n", "title is missing"},
		{"empty title", "---\n" + strings.Replace(valid, "title: T", "title:", 1) + "---\n", "title is empty"},
		{"bad type", "---\n" + strings.Replace(valid, "fact", "idea", 1) + "---\n", `unknown type "idea"`},
		{"bad date", "---\n" + strings.Replace(valid, "created: 2026-01-02", "created: yesterday", 1) + "---\n", "created"},
		{"unquoted colon", "---\n" + strings.Replace(valid, "title: T", "title: a: b", 1) + "---\n", "needs quotes"},
		{"unquoted comment", "---\n" + strings.Replace(valid, "title: T", "title: a #b", 1) + "---\n", "needs quotes"},
		{"quote not closed", "---\n" + strings.Replace(valid, "title: T", `title: "a`, 1) + "---\n", "quote"},
		{"text after closing quote", "---\n" + strings.Replace(valid, "title: T", `title: "a" b`, 1) + "---\n", "quote"},
		{"long description", "---\n" + strings.Replace(valid, "description: D", "description: "+strings.Repeat("d", 151), 1) + "---\n", "151 characters"},
		{"tags not a list", "---\n" + valid + "tags: git\n---\n", "tags"},
		{"bad tag", "---\n" + valid + "tags: [a b]\n---\n", `tag "a b"`},
		{"bad superseded_by", "---\n" + valid + "superseded_by: Not An Id\n---\n", "superseded_by"},
		{"not UTF-8", "---\ntitle: \xff\n---\n", "UTF-8"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := memory.Parse([]byte(tt.file))
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("Parse error = %v, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

func TestSlug(t *testing.T) {
	tests := []struct {
		title string
		want  string
	}{
		{"Squash merges only", "squash-merges-only"},
		{"  Use `go test -race`, always!  ", "use-go-test-race-always"},
		{"A.B_C", "a-b-c"},
		{"Años de café", "anos-de-cafe"},
		{"cafe\u0301s", "cafes"},
		{"日本語 API v2", "api-v2"},
		{"日本語", ""},
		{"--- !!! ---", ""},
		{strings.Repeat("word ", 20), strings.TrimSuffix(strings.Repeat("word-", 12), "-")},
		{strings.Repeat("a", 80), strings.Repeat("a", 60)},
	}
	for _, tt := range tests {
		t.Run(tt.title, func(t *testing.T) {
			if got := memory.Slug(tt.title); got != tt.want {
				t.Errorf("Slug(%q) = %q, want %q", tt.title, got, tt.want)
			}
		})
	}
}

func TestSaveThenGet(t *testing.T) {
	s := newStore(t)

	saved := save(t, s, memory.SaveInput{
		Title:       `  Fix: the "thing" #1  `,
		Description: "Why: it [broke]",
		Type:        "gotcha",
		Tags:        []string{"Git", "git", " ci "},
		Body:        "\r\nline one\r\n---\nline two\n\n",
	})

	want := memory.Entry{
		ID:          "fix-the-thing-1",
		Title:       `Fix: the "thing" #1`,
		Description: "Why: it [broke]",
		Type:        "gotcha",
		Created:     "2026-12-29",
		Updated:     "2026-12-29",
		Tags:        []string{"git", "ci"},
		Body:        "line one\n---\nline two",
	}
	if !reflect.DeepEqual(saved, want) {
		t.Errorf("Save = %+v, want %+v", saved, want)
	}
	got, err := s.Get("fix-the-thing-1")
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Get = %+v, %v; want %+v", got, err, want)
	}
	if names := fileNames(t, s.Dir); !reflect.DeepEqual(names, []string{"fix-the-thing-1.md"}) {
		t.Errorf("files = %v, want only the entry (no temporary file left)", names)
	}
}

func TestSaveValidation(t *testing.T) {
	ok := memory.SaveInput{Title: "T", Description: "D", Type: "fact"}
	with := func(change func(*memory.SaveInput)) memory.SaveInput {
		in := ok
		change(&in)
		return in
	}
	tests := []struct {
		name    string
		in      memory.SaveInput
		wantErr string
	}{
		{"empty title", with(func(in *memory.SaveInput) { in.Title = "  " }), "title is empty"},
		{"multi-line title", with(func(in *memory.SaveInput) { in.Title = "a\nb" }), "title must be one line"},
		{"title without id", with(func(in *memory.SaveInput) { in.Title = "日本語" }), "no ASCII letters or digits"},
		{"empty description", with(func(in *memory.SaveInput) { in.Description = "" }), "description is empty"},
		{"multi-line description", with(func(in *memory.SaveInput) { in.Description = "a\nb" }), "description must be one line"},
		{"long description", with(func(in *memory.SaveInput) { in.Description = strings.Repeat("é", 151) }), "description is 151 characters; the limit is 150"},
		{"bad type", with(func(in *memory.SaveInput) { in.Type = "idea" }), `unknown type "idea" (types: decision, convention, fact, gotcha)`},
		{"bad tag", with(func(in *memory.SaveInput) { in.Tags = []string{"two words"} }), `tag "two words"`},
		{"bad supersedes id", with(func(in *memory.SaveInput) { in.Supersedes = "Not An Id" }), `"Not An Id" is not an entry id`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newStore(t)

			_, _, err := s.Save(tt.in)

			var invalid *memory.ValidationError
			if !errors.As(err, &invalid) || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("Save error = %v, want a ValidationError containing %q", err, tt.wantErr)
			}
			if _, statErr := os.Stat(s.Dir); !errors.Is(statErr, os.ErrNotExist) {
				t.Errorf("Save wrote something: stat = %v", statErr)
			}
		})
	}

	t.Run("a description of exactly 150 characters is accepted", func(t *testing.T) {
		save(t, newStore(t), with(func(in *memory.SaveInput) { in.Description = strings.Repeat("é", 150) }))
	})
}

func TestSaveRefusesAnExistingID(t *testing.T) {
	s := newStore(t)
	save(t, s, memory.SaveInput{Title: "Squash merges only", Description: "First.", Type: "decision"})
	before := fileContent(t, filepath.Join(s.Dir, "squash-merges-only.md"))

	// A different title that makes the same id; --force does not override.
	_, _, err := s.Save(memory.SaveInput{Title: "Squash: merges, only!", Description: "Second.", Type: "fact", Force: true})

	var exists *memory.ExistsError
	if !errors.As(err, &exists) || exists.ID != "squash-merges-only" || exists.Title != "Squash merges only" {
		t.Errorf("Save error = %#v, want ExistsError for squash-merges-only", err)
	}
	if after := fileContent(t, filepath.Join(s.Dir, "squash-merges-only.md")); after != before {
		t.Errorf("existing entry changed: %q", after)
	}
}

func fileContent(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestSaveNearMatches(t *testing.T) {
	existing := memory.SaveInput{Title: "Squash merges only", Description: "Pull requests are squash-merged.", Type: "decision"}
	tests := []struct {
		name      string
		in        memory.SaveInput
		wantMatch bool
	}{
		{"shares most title words", memory.SaveInput{Title: "Squash merges always", Description: "Other.", Type: "fact"}, true},
		{"same description, different case and spacing", memory.SaveInput{Title: "Unrelated", Description: "pull requests  are Squash-merged", Type: "fact"}, true},
		{"same words in another order", memory.SaveInput{Title: "Only merges, squash", Description: "Other.", Type: "fact"}, true},
		{"shares one word of three", memory.SaveInput{Title: "Squash the bugs", Description: "Other.", Type: "fact"}, false},
		{"shares only common words", memory.SaveInput{Title: "The use of a linter", Description: "Other.", Type: "fact"}, false},
		{"nothing in common", memory.SaveInput{Title: "Release notes", Description: "Other.", Type: "fact"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newStore(t)
			save(t, s, existing)
			save(t, s, memory.SaveInput{Title: "The use of a formatter", Description: "gofmt.", Type: "convention"})

			_, _, err := s.Save(tt.in)

			var near *memory.NearMatchError
			if got := errors.As(err, &near); got != tt.wantMatch {
				t.Fatalf("Save error = %v, want near match = %t", err, tt.wantMatch)
			}
			if !tt.wantMatch {
				return
			}
			if len(near.Matches) != 1 || near.Matches[0].ID != "squash-merges-only" {
				t.Errorf("matches = %+v, want squash-merges-only", near.Matches)
			}
			if names := fileNames(t, s.Dir); len(names) != 2 {
				t.Errorf("files = %v, want nothing written", names)
			}

			forced := tt.in
			forced.Force = true
			save(t, s, forced)
		})
	}
}

func TestSaveSupersedes(t *testing.T) {
	s := newStore(t)
	save(t, s, memory.SaveInput{Title: "Merge commits", Description: "We use merge commits.", Type: "decision"})
	s.Now = clock("2027-01-05")

	// The replacement is close to the old entry; that must not block it.
	saved := save(t, s, memory.SaveInput{Title: "Merge commits no more", Description: "We squash.", Type: "decision", Supersedes: "merge-commits"})

	old, err := s.Get("merge-commits")
	if err != nil || old.SupersededBy != saved.ID || old.Updated != "2026-12-29" {
		t.Errorf("old entry = %+v, %v; want superseded_by %q and its date kept", old, err, saved.ID)
	}
	if saved.SupersededBy != "" || saved.Created != "2027-01-05" {
		t.Errorf("new entry = %+v", saved)
	}

	t.Run("a superseded entry is not a near match", func(t *testing.T) {
		save(t, s, memory.SaveInput{Title: "Merge commits again", Description: "We use merge commits.", Type: "fact"})
	})

	t.Run("the old id must exist", func(t *testing.T) {
		_, _, err := s.Save(memory.SaveInput{Title: "Brand new", Description: "New.", Type: "fact", Supersedes: "merge-commit"})
		var missing *memory.NotFoundError
		if !errors.As(err, &missing) || missing.ID != "merge-commit" || !reflect.DeepEqual(missing.Closest, []string{"merge-commits", "merge-commits-again", "merge-commits-no-more"}) {
			t.Errorf("Save error = %#v, want NotFoundError with the closest ids", err)
		}
		if _, err := s.Get("brand-new"); err == nil {
			t.Error("the new entry was written")
		}
	})
}

func TestUpdate(t *testing.T) {
	str := func(s string) *string { return &s }
	original := memory.SaveInput{Title: "Squash merges only", Description: "First.", Type: "decision", Tags: []string{"git"}, Body: "Body."}
	base := memory.Entry{ID: "squash-merges-only", Title: "Squash merges only", Description: "First.", Type: "decision", Created: "2026-12-29", Updated: "2027-02-01", Tags: []string{"git"}, Body: "Body."}
	with := func(change func(*memory.Entry)) memory.Entry {
		e := base
		change(&e)
		return e
	}
	tests := []struct {
		name string
		in   memory.UpdateInput
		want memory.Entry
	}{
		{"title only; the id stays", memory.UpdateInput{Title: str("Rebase merges")}, with(func(e *memory.Entry) { e.Title = "Rebase merges" })},
		{"description only", memory.UpdateInput{Description: str("Second.")}, with(func(e *memory.Entry) { e.Description = "Second." })},
		{"type only", memory.UpdateInput{Type: str("convention")}, with(func(e *memory.Entry) { e.Type = "convention" })},
		{"tags are replaced", memory.UpdateInput{Tags: &[]string{"CI", "flow"}}, with(func(e *memory.Entry) { e.Tags = []string{"ci", "flow"} })},
		{"tags are cleared", memory.UpdateInput{Tags: &[]string{}}, with(func(e *memory.Entry) { e.Tags = nil })},
		{"body only", memory.UpdateInput{Body: str("New\nbody.\n")}, with(func(e *memory.Entry) { e.Body = "New\nbody." })},
		{"body is cleared", memory.UpdateInput{Body: str("")}, with(func(e *memory.Entry) { e.Body = "" })},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newStore(t)
			save(t, s, original)
			s.Now = clock("2027-02-01")

			got, err := s.Update("squash-merges-only", tt.in)

			if err != nil || !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("Update = %+v, %v; want %+v", got, err, tt.want)
			}
			if stored, err := s.Get("squash-merges-only"); err != nil || !reflect.DeepEqual(stored, tt.want) {
				t.Errorf("stored = %+v, %v; want %+v", stored, err, tt.want)
			}
			if names := fileNames(t, s.Dir); !reflect.DeepEqual(names, []string{"squash-merges-only.md"}) {
				t.Errorf("files = %v, want the same single file", names)
			}
		})
	}

	t.Run("errors leave the entry as it was", func(t *testing.T) {
		s := newStore(t)
		save(t, s, original)
		before := fileContent(t, filepath.Join(s.Dir, "squash-merges-only.md"))
		var invalid *memory.ValidationError
		var missing *memory.NotFoundError

		if _, err := s.Update("squash-merges-only", memory.UpdateInput{}); !errors.As(err, &invalid) {
			t.Errorf("nothing given: error = %v, want ValidationError", err)
		}
		if _, err := s.Update("squash-merges-only", memory.UpdateInput{Type: str("idea")}); !errors.As(err, &invalid) {
			t.Errorf("bad type: error = %v, want ValidationError", err)
		}
		if _, err := s.Update("squash-merge", memory.UpdateInput{Type: str("fact")}); !errors.As(err, &missing) {
			t.Errorf("unknown id: error = %v, want NotFoundError", err)
		}
		if after := fileContent(t, filepath.Join(s.Dir, "squash-merges-only.md")); after != before {
			t.Errorf("entry changed: %q", after)
		}
	})
}

func TestRemoveClearsReferences(t *testing.T) {
	s := newStore(t)
	save(t, s, memory.SaveInput{Title: "Old one", Description: "One.", Type: "fact"})
	save(t, s, memory.SaveInput{Title: "Old two", Description: "Two.", Type: "fact"})
	save(t, s, memory.SaveInput{Title: "Current", Description: "Three.", Type: "fact", Supersedes: "old-one"})
	two := memory.Entry{Title: "Old two", Description: "Two.", Type: "fact", Created: "2026-12-29", Updated: "2026-12-29", SupersededBy: "current"}
	if err := os.WriteFile(filepath.Join(s.Dir, "old-two.md"), memory.Format(two), 0o644); err != nil {
		t.Fatal(err)
	}
	save(t, s, memory.SaveInput{Title: "Bystander", Description: "Four.", Type: "fact"})

	cleared, problems, err := s.Remove("current")

	if err != nil || len(problems) != 0 || !reflect.DeepEqual(cleared, []string{"old-one", "old-two"}) {
		t.Fatalf("Remove = %v, %v, %v; want [old-one old-two]", cleared, problems, err)
	}
	if names := fileNames(t, s.Dir); !reflect.DeepEqual(names, []string{"bystander.md", "old-one.md", "old-two.md"}) {
		t.Errorf("files = %v", names)
	}
	for _, id := range []string{"old-one", "old-two"} {
		if e, err := s.Get(id); err != nil || e.SupersededBy != "" {
			t.Errorf("%s = %+v, %v; want superseded_by cleared", id, e, err)
		}
	}

	var missing *memory.NotFoundError
	if _, _, err := s.Remove("current"); !errors.As(err, &missing) {
		t.Errorf("second Remove error = %v, want NotFoundError", err)
	}
}

func TestAllSkipsFilesThatDoNotParse(t *testing.T) {
	s := newStore(t)
	save(t, s, memory.SaveInput{Title: "Good", Description: "Fine.", Type: "fact"})
	broken := map[string]string{
		"broken.md":   "no frontmatter here\n",
		"Bad Name.md": string(memory.Format(specEntry)),
	}
	for name, content := range broken {
		if err := os.WriteFile(filepath.Join(s.Dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Not entries: ignored without a report.
	for _, name := range []string{"project.json", "notes.txt", ".tmp-123.md"} {
		if err := os.WriteFile(filepath.Join(s.Dir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(s.Dir, "folder.md"), 0o755); err != nil {
		t.Fatal(err)
	}

	entries, problems, err := s.All()

	if err != nil || len(entries) != 1 || entries[0].ID != "good" {
		t.Errorf("All = %+v, %v; want only good", entries, err)
	}
	var files []string
	for _, p := range problems {
		files = append(files, p.File)
		if p.Err == nil {
			t.Errorf("problem %s has no error", p.File)
		}
	}
	if !reflect.DeepEqual(files, []string{"Bad Name.md", "broken.md"}) {
		t.Errorf("problem files = %v, want [Bad Name.md broken.md]", files)
	}

	t.Run("writes report them and never touch them", func(t *testing.T) {
		_, problems, err := s.Save(memory.SaveInput{Title: "Another", Description: "More.", Type: "fact"})
		if err != nil || len(problems) != 2 {
			t.Errorf("Save: problems = %v, err = %v; want 2 problems", problems, err)
		}
		if _, err := s.Update("broken", memory.UpdateInput{Body: new(string)}); err == nil || !strings.Contains(err.Error(), "broken.md") {
			t.Errorf("Update(broken) error = %v, want one naming the file", err)
		}
		if _, _, err := s.Remove("broken"); err == nil {
			t.Error("Remove(broken) succeeded")
		}
		var exists *memory.ExistsError
		if _, _, err := s.Save(memory.SaveInput{Title: "Broken", Description: "Same id.", Type: "fact"}); !errors.As(err, &exists) {
			t.Errorf("Save over a broken file: error = %v, want ExistsError", err)
		}
		for name, content := range broken {
			if got := fileContent(t, filepath.Join(s.Dir, name)); got != content {
				t.Errorf("%s changed: %q", name, got)
			}
		}
	})
}

func TestAllWithoutAFolder(t *testing.T) {
	entries, problems, err := newStore(t).All()
	if err != nil || len(entries) != 0 || len(problems) != 0 {
		t.Errorf("All = %v, %v, %v; want nothing", entries, problems, err)
	}
}

func ids(entries []memory.Entry) []string {
	out := []string{}
	for _, e := range entries {
		out = append(out, e.ID)
	}
	return out
}

func TestFilterAndSortNewest(t *testing.T) {
	entries := []memory.Entry{
		{ID: "b", Type: "fact", Updated: "2026-01-02", Tags: []string{"git"}},
		{ID: "a", Type: "fact", Updated: "2026-01-02"},
		{ID: "c", Type: "decision", Updated: "2026-03-01", Tags: []string{"git", "ci"}},
		{ID: "d", Type: "decision", Updated: "2026-02-01", SupersededBy: "c", Tags: []string{"git"}},
	}
	tests := []struct {
		name   string
		filter memory.Filter
		want   []string
	}{
		{"default hides superseded", memory.Filter{}, []string{"c", "a", "b"}},
		{"all", memory.Filter{All: true}, []string{"c", "d", "a", "b"}},
		{"type", memory.Filter{Type: "decision"}, []string{"c"}},
		{"type with all", memory.Filter{Type: "decision", All: true}, []string{"c", "d"}},
		{"tag", memory.Filter{Tag: "git"}, []string{"c", "b"}},
		{"type and tag", memory.Filter{Type: "fact", Tag: "git"}, []string{"b"}},
		{"no match", memory.Filter{Tag: "none"}, []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.filter.Apply(entries)
			memory.SortNewest(got)
			if !reflect.DeepEqual(ids(got), tt.want) {
				t.Errorf("ids = %v, want %v", ids(got), tt.want)
			}
		})
	}
}

func TestSearchRanking(t *testing.T) {
	entries := []memory.Entry{
		{ID: "none", Title: "Release notes", Description: "Unrelated.", Updated: "2026-12-31"},
		{ID: "some-body", Title: "Queue", Description: "X.", Body: "It merges fast.", Updated: "2026-12-30"},
		{ID: "some-tag", Title: "Tagged", Description: "X.", Tags: []string{"squash"}, Updated: "2026-12-30"},
		{ID: "some-title", Title: "Merge queue", Description: "X.", Updated: "2026-01-01"},
		{ID: "all-body", Title: "History", Description: "X.", Body: "We squash, then merge.", Updated: "2026-12-30"},
		{ID: "all-mid", Title: "History rules", Description: "Squash and merge.", Updated: "2026-12-30"},
		{ID: "all-title-mid", Title: "Squash commits", Description: "The merge strategy.", Updated: "2026-12-30"},
		{ID: "all-title-b", Title: "Squash merge policy", Description: "X.", Updated: "2026-12-01"},
		{ID: "all-title-a", Title: "Merge, then SQUASH", Description: "X.", Updated: "2026-12-01"},
		{ID: "all-title-new", Title: "Squash-merge rules", Description: "X.", Updated: "2026-12-05"},
	}
	want := []string{
		"all-title-new", "all-title-a", "all-title-b", "all-title-mid", "all-mid", "all-body",
		"some-title", "some-tag", "some-body",
	}

	for _, query := range [][]string{{"squash", "merge"}, {"Merge", "SQUASH"}, {"squash-merge"}, {"squash merge", "squash"}} {
		got := memory.Search(entries, query)

		var gotIDs []string
		for i, m := range got {
			gotIDs = append(gotIDs, m.Entry.ID)
			if wantAll := i < 6; m.All != wantAll {
				t.Errorf("query %v: %s: All = %t, want %t", query, m.Entry.ID, m.All, wantAll)
			}
		}
		if !reflect.DeepEqual(gotIDs, want) {
			t.Errorf("query %v:\n got %v\nwant %v", query, gotIDs, want)
		}
	}
}

func TestSearchMatchesWholeWordsAndPrefixes(t *testing.T) {
	entries := []memory.Entry{{ID: "e", Title: "Squashing café commits", Description: "D.", Tags: []string{"ci-cd"}, Body: "Rebase first."}}
	tests := []struct {
		query string
		want  bool
	}{
		{"squashing", true},
		{"squash", true},
		{"SQUA", true},
		{"quash", false},
		{"squashings", false},
		{"cafe", true},
		{"café", true},
		{"cd", true},
		{"reb", true},
		{"base", false},
		{"", false},
		{"!!!", false},
	}
	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			if got := len(memory.Search(entries, []string{tt.query})) == 1; got != tt.want {
				t.Errorf("Search(%q) matched = %t, want %t", tt.query, got, tt.want)
			}
		})
	}
}

func TestProjectKey(t *testing.T) {
	tests := []struct {
		name                 string
		root, remote, prefix string
		wantName             string
	}{
		{"remote", "/work/checkout", "git@github.com:zoldecklabs/cooktuff.git", "", "cooktuff"},
		{"remote with a subfolder project", "/work/checkout/packages/api", "git@github.com:zoldecklabs/cooktuff.git", "packages/api/", "cooktuff-api"},
		{"no remote", "/work/My Project", "", "", "my-project"},
		{"root with no usable name", "/", "", "", "project"},
	}
	seen := map[string]string{}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			key := memory.ProjectKey(tt.root, tt.remote, tt.prefix)
			name, hash, ok := cutLast(key, "-")
			if !ok || name != tt.wantName || len(hash) != 8 || strings.Trim(hash, "0123456789abcdef") != "" {
				t.Errorf("key = %q, want %s-<8 hex digits>", key, tt.wantName)
			}
			if other, dup := seen[key]; dup {
				t.Errorf("key %q is shared with %q", key, other)
			}
			seen[key] = tt.name
			if again := memory.ProjectKey(tt.root, tt.remote, tt.prefix); again != key {
				t.Errorf("key is not stable: %q then %q", key, again)
			}
		})
	}

	t.Run("one remote written in several ways is one project, whatever the checkout", func(t *testing.T) {
		want := memory.ProjectKey("/a", "git@github.com:zoldecklabs/cooktuff.git", "")
		for _, remote := range []string{
			"https://github.com/zoldecklabs/cooktuff.git",
			"https://github.com/zoldecklabs/cooktuff",
			"https://user@GitHub.com/zoldecklabs/cooktuff/",
			"ssh://git@github.com/zoldecklabs/cooktuff.git\n",
		} {
			if got := memory.ProjectKey("/b", remote, ""); got != want {
				t.Errorf("ProjectKey(%q) = %q, want %q", remote, got, want)
			}
		}
	})

	t.Run("different projects differ", func(t *testing.T) {
		a := memory.ProjectKey("/a", "git@github.com:one/app.git", "")
		b := memory.ProjectKey("/a", "git@github.com:two/app.git", "")
		c := memory.ProjectKey("/work/app", "", "")
		d := memory.ProjectKey("/other/app", "", "")
		if a == b || c == d || a == c {
			t.Errorf("keys collide: %q %q %q %q", a, b, c, d)
		}
	})
}

func cutLast(s, sep string) (before, after string, found bool) {
	i := strings.LastIndex(s, sep)
	if i < 0 {
		return s, "", false
	}
	return s[:i], s[i+len(sep):], true
}

func TestWriteProjectInfo(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "memory", "key")

	if err := memory.WriteProjectInfo(dir, "/work/app", "git@example.com:a/b.git"); err != nil {
		t.Fatal(err)
	}

	want := "{\n  \"root\": \"/work/app\",\n  \"remote\": \"git@example.com:a/b.git\"\n}\n"
	if got := fileContent(t, filepath.Join(dir, "project.json")); got != want {
		t.Errorf("project.json = %q, want %q", got, want)
	}
	// Another checkout of the same project does not rewrite it.
	if err := memory.WriteProjectInfo(dir, "/elsewhere", ""); err != nil {
		t.Fatal(err)
	}
	if got := fileContent(t, filepath.Join(dir, "project.json")); got != want {
		t.Errorf("project.json was rewritten: %q", got)
	}
}

func TestLayers(t *testing.T) {
	dir := t.TempDir()
	shared := memory.Store{Dir: filepath.Join(dir, "shared"), Now: clock("2026-12-29"), Layer: "shared"}
	personal := memory.Store{Dir: filepath.Join(dir, "personal"), Now: clock("2026-12-29"), Layer: "personal"}
	save(t, shared, memory.SaveInput{Title: "Both", Description: "Team view.", Type: "fact"})
	save(t, shared, memory.SaveInput{Title: "Team only", Description: "A.", Type: "fact"})
	save(t, personal, memory.SaveInput{Title: "Both", Description: "My view.", Type: "fact"})
	save(t, personal, memory.SaveInput{Title: "Mine only", Description: "B.", Type: "fact"})
	sharedEntries, _, err := shared.All()
	if err != nil {
		t.Fatal(err)
	}
	personalEntries, _, err := personal.All()
	if err != nil {
		t.Fatal(err)
	}

	type row struct{ id, description, layer, overrides string }
	rows := func(entries []memory.Entry) []row {
		var out []row
		for _, e := range entries {
			out = append(out, row{e.ID, e.Description, e.Layer, e.Overrides})
		}
		return out
	}

	got := rows(memory.Merge(personalEntries, sharedEntries))
	want := []row{{"both", "My view.", "personal", "shared"}, {"mine-only", "B.", "personal", ""}, {"team-only", "A.", "shared", ""}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("personal preferred: %v, want %v", got, want)
	}
	got = rows(memory.Merge(sharedEntries, personalEntries))
	want = []row{{"both", "Team view.", "shared", "personal"}, {"team-only", "A.", "shared", ""}, {"mine-only", "B.", "personal", ""}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("shared preferred: %v, want %v", got, want)
	}
	if sharedEntries[0].Overrides != "" {
		t.Error("Merge changed its input")
	}

	t.Run("Save checks other layers for similar entries and names the layer of a taken id", func(t *testing.T) {
		in := memory.SaveInput{Title: "Team only rules", Description: "C.", Type: "fact", Others: sharedEntries}
		_, _, err := personal.Save(in)
		var near *memory.NearMatchError
		if !errors.As(err, &near) || len(near.Matches) != 1 || near.Matches[0].ID != "team-only" || near.Matches[0].Layer != "shared" {
			t.Errorf("Save error = %#v, want a near match with shared team-only", err)
		}
		in.Force = true
		if e := save(t, personal, in); e.Layer != "personal" {
			t.Errorf("saved entry layer = %q", e.Layer)
		}

		_, _, err = shared.Save(memory.SaveInput{Title: "Both", Description: "D.", Type: "fact"})
		var exists *memory.ExistsError
		if !errors.As(err, &exists) || exists.Layer != "shared" {
			t.Errorf("Save error = %#v, want ExistsError in shared", err)
		}
	})
}
