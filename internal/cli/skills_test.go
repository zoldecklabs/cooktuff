package cli_test

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/zoldecklabs/cooktuff/internal/config"
	"github.com/zoldecklabs/cooktuff/internal/generate"
	"github.com/zoldecklabs/cooktuff/internal/skills"
)

// builtinSkills registers the adapter of the built-in skills, as main does,
// and returns the skills.
func builtinSkills(t *testing.T) []skills.Skill {
	t.Helper()
	t.Cleanup(generate.RegisterAlways(skills.Adapter{}))
	all, err := skills.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	return all
}

// lines returns one line per skill: prefix, the path of the skill, suffix.
func lines(all []skills.Skill, prefix, suffix string) string {
	var b strings.Builder
	for _, skill := range all {
		b.WriteString(prefix + skill.Path() + suffix + "\n")
	}
	return b.String()
}

func TestSyncBuiltinSkills(t *testing.T) {
	const (
		skillsOff = "harnesses = []\n[skills]\nbuiltin = false\n"
		advice    = "; keep your copy in a folder with another name, or set builtin = false under [skills]"
	)

	written := []struct {
		name      string
		harnesses string
		// adapter is the harness adapter that takes part, if any.
		adapter *fakeAdapter
		// before and after are the lines around those of the skills.
		before, after string
		wantCreated   int
	}{
		{name: "no harness enabled", harnesses: `[]`},
		{name: "a harness without an adapter", harnesses: `["codex"]`, before: "no adapter yet for codex\n"},
		{
			name:        "a harness with an adapter",
			harnesses:   `["claude-code"]`,
			adapter:     &fakeAdapter{name: config.HarnessClaudeCode, outputs: []generate.Output{generate.File("note.md", []byte("v1\n"), 0o644)}},
			after:       "create note.md\n",
			wantCreated: 1,
		},
	}
	for _, tt := range written {
		t.Run("writes the skills with "+tt.name+", then changes nothing", func(t *testing.T) {
			root := project(t, tt.harnesses)
			all := builtinSkills(t)
			if tt.adapter != nil {
				register(t, *tt.adapter)
			}

			code, stdout, stderr := runSync(t, root)

			want := tt.before + lines(all, "create ", "") + tt.after + "sync: create " + strconv.Itoa(len(all)+tt.wantCreated) + "\n"
			if code != 0 || stdout != want || stderr != "" {
				t.Errorf("code = %d, stdout = %q, stderr = %q; want 0, %q, empty", code, stdout, stderr, want)
			}
			for _, skill := range all {
				if got := readFile(t, filepath.Join(root, filepath.FromSlash(skill.Path()))); got != string(skill.Content) {
					t.Errorf("%s = %q, want the embedded skill", skill.Path(), got)
				}
			}
			manifest := readFile(t, filepath.Join(root, ".cooktuff", "manifest.json"))

			code, stdout, stderr = runSync(t, root)

			if want := tt.before + "nothing to do\n"; code != 0 || stdout != want || stderr != "" {
				t.Errorf("second run: code = %d, stdout = %q, stderr = %q; want 0, %q, empty", code, stdout, stderr, want)
			}
			if got := readFile(t, filepath.Join(root, ".cooktuff", "manifest.json")); got != manifest {
				t.Errorf("second run changed the manifest:\n%s\nwas:\n%s", got, manifest)
			}
		})
	}

	t.Run("writes nothing when built-in skills are off", func(t *testing.T) {
		root := project(t, `[]`)
		builtinSkills(t)
		writeFile(t, filepath.Join(root, ".cooktuff", "config.toml"), skillsOff)

		code, stdout, stderr := runSync(t, root)

		if code != 0 || stdout != "nothing to do\n" || stderr != "" {
			t.Errorf("code = %d, stdout = %q, stderr = %q; want 0, %q, empty", code, stdout, stderr, "nothing to do\n")
		}
		if _, err := os.Stat(filepath.Join(root, ".agents")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf(".agents exists (err = %v), want nothing written", err)
		}
	})

	t.Run("removes the skills it wrote when they are turned off", func(t *testing.T) {
		root := project(t, `[]`)
		all := builtinSkills(t)
		if code, _, stderr := runSync(t, root); code != 0 {
			t.Fatalf("first run: code = %d, stderr = %q", code, stderr)
		}
		// The user's own skill sits next to the built-in ones.
		mine := filepath.Join(root, ".agents", "skills", "mine", "SKILL.md")
		writeFile(t, mine, "mine\n")
		writeFile(t, filepath.Join(root, ".cooktuff", "config.toml"), skillsOff)
		want := lines(all, "delete ", "") + "sync: delete " + strconv.Itoa(len(all)) + "\n"

		code, stdout, stderr := runSync(t, root, "--dry-run")

		if code != 0 || stdout != want || stderr != "" {
			t.Errorf("dry run: code = %d, stdout = %q, stderr = %q; want 0, %q, empty", code, stdout, stderr, want)
		}

		code, stdout, stderr = runSync(t, root)

		if code != 0 || stdout != want || stderr != "" {
			t.Errorf("code = %d, stdout = %q, stderr = %q; want 0, %q, empty", code, stdout, stderr, want)
		}
		for _, skill := range all {
			if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(skill.Path()))); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("%s still exists (err = %v)", skill.Path(), err)
			}
		}
		if got := readFile(t, mine); got != "mine\n" {
			t.Errorf("the user's skill = %q, want it untouched", got)
		}

		code, stdout, stderr = runSync(t, root)

		if code != 0 || stdout != "nothing to do\n" || stderr != "" {
			t.Errorf("next run: code = %d, stdout = %q, stderr = %q; want 0, %q, empty", code, stdout, stderr, "nothing to do\n")
		}
	})

	t.Run("leaves an edited skill as a conflict when they are turned off", func(t *testing.T) {
		root := project(t, `[]`)
		all := builtinSkills(t)
		if code, _, stderr := runSync(t, root); code != 0 {
			t.Fatalf("first run: code = %d, stderr = %q", code, stderr)
		}
		for _, skill := range all {
			writeFile(t, filepath.Join(root, filepath.FromSlash(skill.Path())), "edited\n")
		}
		writeFile(t, filepath.Join(root, ".cooktuff", "config.toml"), skillsOff)

		code, stdout, stderr := runSync(t, root)

		// The skills are off already, so the line does not advise turning them off.
		want := lines(all, "conflict ", ": changed since the last sync; left in place and no longer tracked") +
			"sync: conflict " + strconv.Itoa(len(all)) + "\n"
		if code != 1 || stdout != want || stderr != "" {
			t.Errorf("code = %d, stdout = %q, stderr = %q; want 1, %q, empty", code, stdout, stderr, want)
		}
		for _, skill := range all {
			if got := readFile(t, filepath.Join(root, filepath.FromSlash(skill.Path()))); got != "edited\n" {
				t.Errorf("%s = %q, want the user's edit", skill.Path(), got)
			}
		}

		code, stdout, stderr = runSync(t, root)

		if code != 0 || stdout != "nothing to do\n" || stderr != "" {
			t.Errorf("next run: code = %d, stdout = %q, stderr = %q; want 0, %q, empty", code, stdout, stderr, "nothing to do\n")
		}
	})

	conflicts := []struct {
		name string
		// synced is true when cooktuff wrote the skills before the user did.
		synced bool
		reason string
	}{
		{name: "an edited skill", synced: true, reason: "changed since the last sync"},
		{name: "a skill folder the user already had", reason: "exists and was not created by cooktuff"},
	}
	for _, tt := range conflicts {
		t.Run(tt.name+" is a conflict that says what to do", func(t *testing.T) {
			root := project(t, `[]`)
			all := builtinSkills(t)
			if tt.synced {
				if code, _, stderr := runSync(t, root); code != 0 {
					t.Fatalf("first run: code = %d, stderr = %q", code, stderr)
				}
			}
			for _, skill := range all {
				writeFile(t, filepath.Join(root, filepath.FromSlash(skill.Path())), "mine\n")
			}
			want := lines(all, "conflict ", ": "+tt.reason+advice) + "sync: conflict " + strconv.Itoa(len(all)) + "\n"

			// The conflict stays until the user resolves it.
			for range 2 {
				code, stdout, stderr := runSync(t, root)

				if code != 1 || stdout != want || stderr != "" {
					t.Errorf("code = %d, stdout = %q, stderr = %q; want 1, %q, empty", code, stdout, stderr, want)
				}
			}
			for _, skill := range all {
				if got := readFile(t, filepath.Join(root, filepath.FromSlash(skill.Path()))); got != "mine\n" {
					t.Errorf("%s = %q, want the user's text", skill.Path(), got)
				}
			}
		})
	}

	t.Run("a conflict of a harness adapter gets no advice", func(t *testing.T) {
		root := project(t, `["claude-code"]`)
		builtinSkills(t)
		register(t, fakeAdapter{name: config.HarnessClaudeCode, outputs: []generate.Output{generate.File("note.md", []byte("v1\n"), 0o644)}})
		writeFile(t, filepath.Join(root, "note.md"), "mine\n")

		code, stdout, _ := runSync(t, root)

		if want := "conflict note.md: exists and was not created by cooktuff\n"; code != 1 || !strings.Contains(stdout, want) {
			t.Errorf("code = %d, stdout = %q; want 1 and the line %q", code, stdout, want)
		}
	})
}
