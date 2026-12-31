package memory_test

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/zoldecklabs/cooktuff/internal/memory"
)

const smallEntry = "---\ntitle: T\ndescription: D\ntype: fact\ncreated: 2026-12-29\nupdated: 2026-12-29\n---\n"

// A memory folder may come from a repository nobody checked, and git stores
// links. An entry is read only when it is a regular file of a sane size, so
// a link to a device or a huge file cannot hang a command or fill memory.
func TestStoreReadsOnlyRegularFilesOfASaneSize(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs symbolic links and /dev/null")
	}
	s := newStore(t)
	write := func(name, content string) {
		t.Helper()
		if err := os.MkdirAll(s.Dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(s.Dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	link := func(name, target string) {
		t.Helper()
		if err := os.Symlink(target, filepath.Join(s.Dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	outside := filepath.Join(t.TempDir(), "entry.md")
	if err := os.WriteFile(outside, []byte(smallEntry), 0o644); err != nil {
		t.Fatal(err)
	}
	write("ok.md", smallEntry)
	write("largest.md", smallEntry+strings.Repeat("x", memory.MaxEntrySize-len(smallEntry)))
	write("too-large.md", smallEntry+strings.Repeat("x", memory.MaxEntrySize-len(smallEntry)+1))
	link("device.md", "/dev/null")
	link("linked.md", outside)
	link("inside.md", "ok.md")

	entries, problems, err := s.All()
	if err != nil {
		t.Fatalf("All: %v", err)
	}

	var ids []string
	for _, e := range entries {
		ids = append(ids, e.ID)
	}
	if got, want := strings.Join(ids, " "), "largest ok"; got != want {
		t.Errorf("entries = %q, want %q", got, want)
	}
	want := map[string]string{
		"device.md":    "not a regular file",
		"inside.md":    "not a regular file",
		"linked.md":    "not a regular file",
		"too-large.md": "larger than 256 KiB",
	}
	if len(problems) != len(want) {
		t.Errorf("problems = %v, want %d", problems, len(want))
	}
	for _, p := range problems {
		if p.Err == nil || p.Err.Error() != want[p.File] {
			t.Errorf("problem with %s = %v, want %q", p.File, p.Err, want[p.File])
		}
	}

	for id, reason := range map[string]string{"device": "not a regular file", "too-large": "larger than 256 KiB"} {
		if _, err := s.Get(id); err == nil || !strings.Contains(err.Error(), reason) {
			t.Errorf("Get(%q): err = %v, want %q", id, err, reason)
		}
	}
}

// An entry that could not be read back must not be written.
func TestStoreRefusesAnEntryItCouldNotReadBack(t *testing.T) {
	s := newStore(t)
	in := memory.SaveInput{Title: "Big", Description: "D", Type: "fact", Body: strings.Repeat("x", memory.MaxEntrySize)}

	_, _, err := s.Save(in)

	var invalid *memory.ValidationError
	if !errors.As(err, &invalid) || !strings.Contains(err.Error(), "the limit is 256 KiB") {
		t.Errorf("Save: err = %v, want a validation error that names the limit", err)
	}
	if _, statErr := os.Stat(filepath.Join(s.Dir, "big.md")); !os.IsNotExist(statErr) {
		t.Errorf("the entry was written: %v", statErr)
	}

	save(t, s, memory.SaveInput{Title: "Small", Description: "D", Type: "fact", Body: "b"})
	big := in.Body
	if _, err := s.Update("small", memory.UpdateInput{Body: &big}); !errors.As(err, &invalid) {
		t.Errorf("Update: err = %v, want a validation error", err)
	}
	if e, err := s.Get("small"); err != nil || e.Body != "b" {
		t.Errorf("after the refused update: body = %q, err = %v; want the old body", e.Body, err)
	}
}
