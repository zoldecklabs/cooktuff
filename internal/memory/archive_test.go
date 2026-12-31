package memory_test

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/zoldecklabs/cooktuff/internal/memory"
)

func archiveEntry(layer, id string) memory.ArchiveEntry {
	return memory.ArchiveEntry{Layer: layer, ID: id, Data: []byte(strings.Replace(specExample, "Squash merges only", "Entry "+id, 1))}
}

func TestStoreExport(t *testing.T) {
	s := newStore(t)
	s.Layer = "shared"
	// The id order differs from the file name order: "-" sorts before ".".
	for _, title := range []string{"Tabs", "Tabs in Go"} {
		save(t, s, memory.SaveInput{Title: title, Description: "About " + title, Type: "fact", Force: true})
	}
	for name, content := range map[string]string{
		"broken.md":    "no frontmatter\n",
		"Not_An_ID.md": specExample,
		"huge.md":      specExample + strings.Repeat("a", memory.MaxArchiveEntryBytes),
		"notes.txt":    "not an entry",
	} {
		if err := os.WriteFile(filepath.Join(s.Dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	entries, problems, err := s.Export()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		stored, err := os.ReadFile(filepath.Join(s.Dir, e.ID+".md"))
		if err != nil || !bytes.Equal(e.Data, stored) {
			t.Errorf("entry %s: data = %q, want the stored file %q (%v)", e.ID, e.Data, stored, err)
		}
		got = append(got, e.Layer+"/"+e.ID)
	}
	if want := []string{"shared/tabs", "shared/tabs-in-go"}; !reflect.DeepEqual(got, want) {
		t.Errorf("entries = %v, want %v", got, want)
	}
	var files []string
	for _, p := range problems {
		files = append(files, p.File+": "+p.Err.Error())
	}
	want := []string{
		"Not_An_ID.md: the file name is not an entry id",
		"broken.md: no frontmatter: the first line must be ---",
		"huge.md: the file is larger than 1 MiB, the most an archive holds for one entry",
	}
	if !reflect.DeepEqual(files, want) {
		t.Errorf("problems = %q, want %q", files, want)
	}
}

func TestWriteArchiveThenReadArchive(t *testing.T) {
	info := memory.ArchiveInfo{CooktuffVersion: "1.2.3", Project: "demo", Date: "2026-12-29"}
	entries := []memory.ArchiveEntry{archiveEntry("personal", "b"), archiveEntry("shared", "b"), archiveEntry("shared", "a-b"), archiveEntry("shared", "a")}

	var first, second bytes.Buffer
	written, err := memory.WriteArchive(&first, info, entries)
	if err != nil {
		t.Fatal(err)
	}
	wantInfo := memory.ArchiveInfo{FormatVersion: 1, CooktuffVersion: "1.2.3", Project: "demo", Date: "2026-12-29", Entries: map[string]int{"shared": 3, "personal": 1}}
	if !reflect.DeepEqual(written, wantInfo) {
		t.Errorf("written info = %+v, want %+v", written, wantInfo)
	}

	// The order the entries are given in does not change the archive.
	reversed := []memory.ArchiveEntry{entries[3], entries[2], entries[1], entries[0]}
	if _, err := memory.WriteArchive(&second, info, reversed); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first.Bytes(), second.Bytes()) {
		t.Error("the same entries in another order give another archive")
	}

	readInfo, read, err := memory.ReadArchive(&first)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(readInfo, wantInfo) {
		t.Errorf("read info = %+v, want %+v", readInfo, wantInfo)
	}
	want := []memory.ArchiveEntry{entries[3], entries[2], entries[1], entries[0]}
	if !reflect.DeepEqual(read, want) {
		t.Errorf("read entries = %v, want %v", read, want)
	}
}

func TestWriteArchiveRefusals(t *testing.T) {
	var many []memory.ArchiveEntry
	for i := range memory.MaxArchiveMembers {
		many = append(many, memory.ArchiveEntry{Layer: "shared", ID: fmt.Sprintf("entry-%d", i)})
	}
	var large []memory.ArchiveEntry
	for i := range 32 {
		large = append(large, memory.ArchiveEntry{Layer: "shared", ID: fmt.Sprintf("entry-%d", i), Data: make([]byte, memory.MaxArchiveEntryBytes)})
	}
	tests := []struct {
		name    string
		date    string
		entries []memory.ArchiveEntry
		want    string
	}{
		{"date", "today", nil, `write archive: date "today" is not a date like 2026-12-29`},
		{"unknown layer", "2026-12-29", []memory.ArchiveEntry{{Layer: "other", ID: "a"}}, "write archive: other/a is not a layer and an entry id"},
		{"name that is not an id", "2026-12-29", []memory.ArchiveEntry{{Layer: "shared", ID: "../a"}}, "write archive: shared/../a is not a layer and an entry id"},
		{"too many entries", "2026-12-29", many, "write archive: 5000 entries, and an archive holds fewer than 5000"},
		{"too large", "2026-12-29", large, "write archive: the entries take more than 32 MiB"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			_, err := memory.WriteArchive(&out, memory.ArchiveInfo{Date: tt.date}, tt.entries)
			if err == nil || err.Error() != tt.want {
				t.Errorf("err = %v, want %q", err, tt.want)
			}
			if out.Len() != 0 {
				t.Errorf("%d bytes were written before the refusal", out.Len())
			}
		})
	}
}

func TestStoreCheckAndAdd(t *testing.T) {
	// The same entry as specExample, as another tool could have saved it.
	otherForm := strings.ReplaceAll(strings.Replace(specExample, "title: Squash merges only", "title: 'Squash merges only'", 1), "\n", "\r\n")
	changed := strings.Replace(specExample, "type: decision", "type: fact", 1)
	tests := []struct {
		name string
		// existing is the content of the file the id names, when there is
		// one; link makes that file a symbolic link to a missing file.
		existing string
		link     bool
		id       string
		data     string
		want     memory.ImportStatus
		wantErr  string
	}{
		{name: "free id", id: "squash", data: specExample, want: memory.ImportAdd},
		{name: "same bytes", existing: specExample, id: "squash", data: specExample, want: memory.ImportSame},
		{name: "same entry in another form", existing: specExample, id: "squash", data: otherForm, want: memory.ImportSame},
		{name: "other content", existing: specExample, id: "squash", data: changed, want: memory.ImportClash},
		{name: "existing file does not parse", existing: "notes\n", id: "squash", data: specExample, want: memory.ImportClash},
		{name: "existing file is a link", link: true, id: "squash", data: specExample, want: memory.ImportClash},
		{name: "content does not parse", id: "squash", data: "notes\n", want: memory.ImportInvalid, wantErr: "no frontmatter: the first line must be ---"},
		{name: "id is a path", id: "../squash", data: specExample, want: memory.ImportInvalid, wantErr: `"../squash" is not an entry id`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newStore(t)
			if err := os.MkdirAll(s.Dir, 0o755); err != nil {
				t.Fatal(err)
			}
			file, target := filepath.Join(s.Dir, "squash.md"), filepath.Join(t.TempDir(), "target.md")
			switch {
			case tt.link:
				if err := os.Symlink(target, file); err != nil {
					t.Skipf("no symbolic links here: %v", err)
				}
			case tt.existing != "":
				if err := os.WriteFile(file, []byte(tt.existing), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			before := fileNames(t, s.Dir)

			e, status, err := s.Check(tt.id, []byte(tt.data))
			if status != tt.want || (err == nil) != (tt.wantErr == "") || (err != nil && err.Error() != tt.wantErr) {
				t.Fatalf("Check: status = %q, err = %v; want %q, %q", status, err, tt.want, tt.wantErr)
			}
			if after := fileNames(t, s.Dir); !reflect.DeepEqual(after, before) {
				t.Errorf("Check changed the folder: %v, want %v", after, before)
			}
			if status == memory.ImportInvalid {
				return
			}

			// Add writes a free id and nothing else.
			err = s.Add(e)
			var exists *memory.ExistsError
			if status == memory.ImportAdd {
				if got, readErr := os.ReadFile(file); err != nil || readErr != nil || string(got) != specExample {
					t.Errorf("Add: err = %v, file = %q (%v); want the entry written", err, got, readErr)
				}
				return
			}
			if !errors.As(err, &exists) {
				t.Errorf("Add on a taken id: err = %v, want an ExistsError", err)
			}
			if tt.link {
				if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("Add wrote through the link: %v", err)
				}
				return
			}
			if got, err := os.ReadFile(file); err != nil || string(got) != tt.existing {
				t.Errorf("Add replaced the file: %q (%v), want %q", got, err, tt.existing)
			}
		})
	}
}

func TestStoreAddChecksTheEntry(t *testing.T) {
	s := newStore(t)
	tests := []struct {
		name  string
		entry memory.Entry
		want  string
	}{
		{"id", memory.Entry{ID: "../a", Title: "A", Description: "About A", Type: "fact", Created: "2026-12-29", Updated: "2026-12-29"}, `"../a" is not an entry id`},
		{"type", memory.Entry{ID: "a", Title: "A", Description: "About A", Type: "script", Created: "2026-12-29", Updated: "2026-12-29"}, `unknown type "script" (types: decision, convention, fact, gotcha)`},
		{"date", memory.Entry{ID: "a", Title: "A", Description: "About A", Type: "fact", Created: "2026-12-29"}, `updated: "" is not a date like 2026-12-29`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := s.Add(tt.entry)
			var invalid *memory.ValidationError
			if !errors.As(err, &invalid) || err.Error() != tt.want {
				t.Errorf("err = %v, want the validation error %q", err, tt.want)
			}
			if _, err := os.Stat(s.Dir); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the folder was created: %v", err)
			}
		})
	}
}
