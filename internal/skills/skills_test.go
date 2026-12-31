package skills_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/zoldecklabs/cooktuff/internal/config"
	"github.com/zoldecklabs/cooktuff/internal/generate"
	"github.com/zoldecklabs/cooktuff/internal/skills"
)

var skillName = regexp.MustCompile(`^cooktuff-[a-z0-9]+(-[a-z0-9]+)*$`)

// frontmatter returns the fields between the two --- lines and the text
// after them.
func frontmatter(t *testing.T, content string) (fields map[string]string, body string) {
	t.Helper()
	rest, ok := strings.CutPrefix(content, "---\n")
	if !ok {
		t.Fatal("the first line is not ---")
	}
	head, body, ok := strings.Cut(rest, "\n---\n")
	if !ok {
		t.Fatal("the frontmatter is not closed by a --- line")
	}
	fields = map[string]string{}
	for _, line := range strings.Split(head, "\n") {
		key, value, ok := strings.Cut(line, ": ")
		if !ok {
			t.Fatalf("frontmatter line %q is not `key: value`", line)
		}
		if _, twice := fields[key]; twice {
			t.Fatalf("frontmatter field %q is given twice", key)
		}
		fields[key] = value
	}
	return fields, body
}

func TestBuiltinSkillsAreValid(t *testing.T) {
	folders, err := os.ReadDir("builtin")
	if err != nil {
		t.Fatal(err)
	}
	all, err := skills.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != len(folders) || len(all) == 0 {
		t.Fatalf("Builtin() returned %d skills, want one for each of the %d folders in builtin", len(all), len(folders))
	}

	// Both lists are ordered by name.
	for i, skill := range all {
		folder := folders[i].Name()
		t.Run(folder, func(t *testing.T) {
			if want := "cooktuff-" + folder; skill.Name != want {
				t.Errorf("Name = %q, want %q", skill.Name, want)
			}
			if want := ".agents/skills/cooktuff-" + folder + "/SKILL.md"; skill.Path() != want {
				t.Errorf("Path() = %q, want %q", skill.Path(), want)
			}
			if strings.Contains(string(skill.Content), "\r") {
				t.Error("content has a carriage return; skills are written with LF on every system")
			}

			fields, body := frontmatter(t, string(skill.Content))

			if len(fields) != 2 {
				t.Errorf("frontmatter fields = %v, want only name and description", fields)
			}
			if name := fields["name"]; name != skill.Name || !skillName.MatchString(name) || len(name) > 64 {
				t.Errorf("frontmatter name = %q; want %q, lower case with hyphens, at most 64 characters", name, skill.Name)
			}
			// A colon followed by a space, or a space followed by #, would
			// end a plain YAML value early.
			description := fields["description"]
			if description == "" || len(description) > 1024 || strings.Contains(description, ": ") || strings.Contains(description, " #") ||
				strings.ContainsAny(description[:1], "\"'[{>|*&!%@`") {
				t.Errorf("frontmatter description = %q; want a plain YAML value of 1 to 1024 characters", description)
			}
			if strings.TrimSpace(body) == "" {
				t.Error("the skill has no body")
			}
		})
	}
}

func TestAdapter(t *testing.T) {
	on := config.Default()
	off := config.Default()
	off.Skills.Builtin = false
	all, err := skills.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	adapter := skills.Adapter{}

	t.Run("is an always-on adapter with its own name", func(t *testing.T) {
		if got := adapter.Name(); got != "skills" {
			t.Errorf("Name() = %q, want %q", got, "skills")
		}
		if err := config.CheckHarness(adapter.Name()); err == nil {
			t.Errorf("%q is also a harness id; a config could then enable the adapter by name", adapter.Name())
		}
	})

	t.Run("outputs one file per skill", func(t *testing.T) {
		got, err := adapter.Outputs(on, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}

		if len(got) != len(all) {
			t.Fatalf("Outputs() returned %d outputs, want %d", len(got), len(all))
		}
		for i, skill := range all {
			out := got[i]
			if out.Kind != generate.KindFile || out.Path != skill.Path() || string(out.Content) != string(skill.Content) || out.Mode != 0o644 {
				t.Errorf("output %d = %s %q mode %v with %d bytes; want file %q mode 0644 with the %d bytes of the skill",
					i, out.Kind, out.Path, out.Mode, len(out.Content), skill.Path(), len(skill.Content))
			}
		}
	})

	t.Run("outputs nothing when built-in skills are off", func(t *testing.T) {
		got, err := adapter.Outputs(off, t.TempDir())

		if err != nil || len(got) != 0 {
			t.Errorf("Outputs() = %v, %v; want none, nil", got, err)
		}
	})

	memory := ".agents/skills/cooktuff-memory/SKILL.md"
	claims := []struct {
		name string
		item generate.Item
		want bool
	}{
		{name: "a skill file it generates", item: generate.Item{Path: memory, Kind: generate.KindFile}, want: true},
		{name: "a symlink at that path", item: generate.Item{Path: memory, Kind: generate.KindSymlink, Target: "elsewhere"}},
		{name: "another file in the skill folder", item: generate.Item{Path: ".agents/skills/cooktuff-memory/notes.md", Kind: generate.KindFile}},
		{name: "a skill with the prefix that cooktuff does not ship", item: generate.Item{Path: ".agents/skills/cooktuff-mine/SKILL.md", Kind: generate.KindFile}},
		{name: "the user's skill", item: generate.Item{Path: ".agents/skills/memory/SKILL.md", Kind: generate.KindFile}},
		{name: "the skill file under another root", item: generate.Item{Path: filepath.ToSlash(filepath.Join("vendor", memory)), Kind: generate.KindFile}},
	}
	for _, tt := range claims {
		t.Run("claims: "+tt.name, func(t *testing.T) {
			if got := adapter.Claims(tt.item); got != tt.want {
				t.Errorf("Claims(%+v) = %t, want %t", tt.item, got, tt.want)
			}
		})
	}

	t.Run("advises only about its own paths", func(t *testing.T) {
		want := "keep your copy in a folder with another name, or set builtin = false under [skills]"
		if got := adapter.Advice(memory); got != want {
			t.Errorf("Advice(%q) = %q, want %q", memory, got, want)
		}
		if got := adapter.Advice(".agents/skills/memory/SKILL.md"); got != "" {
			t.Errorf("Advice(the user's skill) = %q, want empty", got)
		}
	})
}
