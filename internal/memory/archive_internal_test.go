package memory

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestAddNeverReplacesAnEntryThatAppears creates the entry file after Add
// has found the id free, as another process could.
func TestAddNeverReplacesAnEntryThatAppears(t *testing.T) {
	theirs := "---\ntitle: Theirs\ndescription: Saved by someone else\ntype: fact\ncreated: 2026-12-29\nupdated: 2026-12-29\n---\n"
	ours := Entry{ID: "a", Title: "Ours", Description: "About ours", Type: "fact", Created: "2026-12-29", Updated: "2026-12-29"}
	tests := []struct {
		name string
		// appear makes the file of the id, given its path.
		appear func(t *testing.T, file string)
	}{
		{"a file", func(t *testing.T, file string) {
			if err := os.WriteFile(file, []byte(theirs), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"a link to a file", func(t *testing.T, file string) {
			target := filepath.Join(filepath.Dir(filepath.Dir(file)), "target.md")
			if err := os.WriteFile(target, []byte(theirs), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, file); err != nil {
				t.Skipf("no symbolic links here: %v", err)
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := Store{Dir: filepath.Join(t.TempDir(), "memory"), Layer: "shared", Now: time.Now}
			if err := os.MkdirAll(s.Dir, 0o755); err != nil {
				t.Fatal(err)
			}
			file := s.path("a")

			err := s.add(ours, func() { tt.appear(t, file) })
			var exists *ExistsError
			if !errors.As(err, &exists) || exists.ID != "a" || exists.Layer != "shared" {
				t.Errorf("err = %v, want an ExistsError for shared/a", err)
			}
			if got, err := os.ReadFile(file); err != nil || string(got) != theirs {
				t.Errorf("the entry that appeared is now %q (%v), want it kept: %q", got, err, theirs)
			}
			// Nothing is left behind, such as a temporary file.
			list, err := os.ReadDir(s.Dir)
			if err != nil || len(list) != 1 {
				t.Errorf("folder holds %d files (%v), want only the entry", len(list), err)
			}
		})
	}
}
