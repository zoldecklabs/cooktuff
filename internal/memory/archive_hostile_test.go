package memory_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/zoldecklabs/cooktuff/internal/memory"
)

const archiveMeta = `{"format_version":1}`

type tarMember struct{ name, body string }

// tarOf builds a tar of regular files, with none of the checks of
// WriteArchive.
func tarOf(t *testing.T, members ...tarMember) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, m := range members {
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: m.name, Size: int64(len(m.body)), Mode: 0o644}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(m.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func gzipOf(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// sparseTar builds a tar whose n entries are PAX sparse files: each takes
// one empty block in the stream and reads as size zero bytes.
func sparseTar(n, size int) []byte {
	var out bytes.Buffer
	block := func(name string, kind byte, data string) {
		header := make([]byte, 512)
		copy(header, name)
		copy(header[100:], "0000644\x00")
		copy(header[108:], "0000000\x00")
		copy(header[116:], "0000000\x00")
		copy(header[124:], fmt.Sprintf("%011o\x00", len(data)))
		copy(header[136:], "00000000000\x00")
		copy(header[148:], "        ")
		header[156] = kind
		copy(header[257:], "ustar\x0000")
		sum := 0
		for _, c := range header {
			sum += int(c)
		}
		copy(header[148:], fmt.Sprintf("%06o\x00 ", sum))
		out.Write(header)
		out.WriteString(data)
		out.Write(make([]byte, (512-len(data)%512)%512))
	}
	record := func(key, value string) string {
		length := len(key) + len(value) + 3
		length += len(fmt.Sprint(length + len(fmt.Sprint(length))))
		return fmt.Sprintf("%d %s=%s\n", length, key, value)
	}
	block("export.json", '0', archiveMeta)
	for i := range n {
		block("pax", 'x', record("GNU.sparse.numblocks", "1")+record("GNU.sparse.map", fmt.Sprintf("%d,0", size))+record("GNU.sparse.size", fmt.Sprint(size)))
		block(fmt.Sprintf("shared/e%d.md", i), '0', "")
	}
	out.Write(make([]byte, 1024))
	return out.Bytes()
}

func TestReadArchiveRefusesSparseMembers(t *testing.T) {
	tests := []struct {
		name    string
		members int
	}{
		{"one", 1},
		// 69 KB that would read as 4,999 MiB.
		{"as many as an archive holds", memory.MaxArchiveMembers - 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			archive := gzipOf(t, sparseTar(tt.members, memory.MaxArchiveEntryBytes))
			_, entries, err := memory.ReadArchive(bytes.NewReader(archive))
			want := `archive member "shared/e0.md" is a sparse file; only regular files are allowed`
			if err == nil || err.Error() != want || entries != nil {
				t.Errorf("err = %v, %d entries; want %q and none", err, len(entries), want)
			}
		})
	}
}

func TestReadArchiveRefusesDamagedArchives(t *testing.T) {
	raw := tarOf(t, tarMember{"export.json", archiveMeta}, tarMember{"shared/a.md", specExample}, tarMember{"shared/b.md", specExample})
	good := gzipOf(t, raw)
	if _, entries, err := memory.ReadArchive(bytes.NewReader(good)); err != nil || len(entries) != 2 {
		t.Fatalf("the undamaged archive: %d entries, err = %v", len(entries), err)
	}
	// Each member is a header block and, for these sizes, one data block.
	afterA := 4 * 512
	badChecksum := bytes.Clone(good)
	badChecksum[len(badChecksum)-6] ^= 0xff

	tests := []struct {
		name    string
		archive []byte
		want    string
	}{
		{"trailing data", append(bytes.Clone(good), "GARBAGE"...), "archive has data after its end"},
		{"second gzip member", append(bytes.Clone(good), gzipOf(t, []byte("x"))...), "archive has data after its end"},
		{"bad checksum", badChecksum, "archive is damaged: gzip: invalid checksum"},
		{"no gzip trailer", good[:len(good)-8], "archive is damaged: unexpected EOF"},
		{"tar without end blocks", gzipOf(t, raw[:afterA]), "archive is cut short: the tar end marker is missing"},
		{"tar with one end block", gzipOf(t, raw[:len(raw)-512]), "archive is cut short: the tar end marker is missing"},
		{"tar cut in a header", gzipOf(t, raw[:afterA+100]), "archive is damaged: unexpected EOF"},
		{"tar cut in the data", gzipOf(t, raw[:afterA+512+10]), "archive is damaged: unexpected EOF"},
		{"data after the tar end", gzipOf(t, append(bytes.Clone(raw), tarOf(t, tarMember{"../evil.md", "x"})...)), "archive has data after the tar end marker"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, entries, err := memory.ReadArchive(bytes.NewReader(tt.archive))
			if err == nil || err.Error() != tt.want || entries != nil {
				t.Errorf("err = %v, %d entries; want %q and none", err, len(entries), tt.want)
			}
		})
	}

	t.Run("every cut", func(t *testing.T) {
		for n := range len(good) {
			if _, _, err := memory.ReadArchive(bytes.NewReader(good[:n])); err == nil {
				t.Errorf("the first %d of %d bytes are read as an archive", n, len(good))
			}
		}
	})
}

// incompressible returns n entries that gzip cannot make much smaller.
func incompressible(n int) []memory.ArchiveEntry {
	random := rand.NewChaCha8([32]byte{43})
	var entries []memory.ArchiveEntry
	for i := range n {
		data := make([]byte, 585000)
		_, _ = random.Read(data)
		entries = append(entries, memory.ArchiveEntry{Layer: "shared", ID: fmt.Sprintf("entry-%d", i), Data: []byte(base64.StdEncoding.EncodeToString(data))})
	}
	return entries
}

func TestWriteArchiveNeverWritesWhatReadArchiveRefuses(t *testing.T) {
	// 23 MiB of entries are under the unpacked limit, and compress to more
	// than ReadArchive takes.
	var out bytes.Buffer
	_, err := memory.WriteArchive(&out, memory.ArchiveInfo{Date: "2026-12-29"}, incompressible(30))
	want := "write archive: the archive takes more than 16 MiB, the most that import reads"
	if err == nil || err.Error() != want || out.Len() != 0 {
		t.Errorf("err = %v, %d bytes written; want %q and none", err, out.Len(), want)
	}

	out.Reset()
	if _, err := memory.WriteArchive(&out, memory.ArchiveInfo{Date: "2026-12-29"}, incompressible(20)); err != nil {
		t.Fatal(err)
	}
	if _, entries, err := memory.ReadArchive(&out); err != nil || len(entries) != 20 {
		t.Errorf("reading an archive that was written: %d entries, err = %v", len(entries), err)
	}
}

func TestImportTwiceIsTheSame(t *testing.T) {
	head := "---\ntitle: T\ndescription: D\ntype: fact\ncreated: 2026-01-01\nupdated: 2026-01-01\n---\n"
	bodies := map[string]string{
		"two blank lines":      "\n\nbody\n",
		"cr cr lf":             "\nx\r\r\ny\n",
		"cr cr cr lf":          "\nx\r\r\r\ny\n",
		"cr at the end":        "\nx\r",
		"cr before the end":    "\nx\r\n\r\n",
		"blank lines of cr lf": "\r\n\r\n\r\nx\r\n\r\n",
		"only line ends":       "\n\r\n\r\r\n\n",
		"no body":              "",
	}
	// Bodies made of the pieces that the parser and the writer treat
	// specially.
	pieces := []string{"\r", "\n", "\r\n", "a", " ", "\t", "---", "é"}
	random := rand.New(rand.NewPCG(4, 3))
	for i := range 500 {
		var body strings.Builder
		for range random.IntN(12) {
			body.WriteString(pieces[random.IntN(len(pieces))])
		}
		bodies[fmt.Sprintf("generated %d %q", i, body.String())] = body.String()
	}

	dir := t.TempDir()
	n := 0
	for name, body := range bodies {
		n++
		s := memory.Store{Dir: filepath.Join(dir, fmt.Sprint(n)), Layer: "shared", Now: clock("2026-12-29")}
		data := []byte(head + body)
		e, status, err := s.Check("a", data)
		if status != memory.ImportAdd || err != nil {
			t.Fatalf("%s: first Check = %q, %v; want add", name, status, err)
		}
		if err := s.Add(e); err != nil {
			t.Fatalf("%s: Add: %v", name, err)
		}
		if _, status, err := s.Check("a", data); status != memory.ImportSame || err != nil {
			t.Errorf("%s: Check of the same data after Add = %q, %v; want same", name, status, err)
		}
		// What is stored is what the store writes for what it reads.
		stored, err := os.ReadFile(filepath.Join(s.Dir, "a.md"))
		if err != nil {
			t.Fatal(err)
		}
		read, err := memory.Parse(stored)
		if err != nil || !bytes.Equal(memory.Format(read), stored) {
			t.Errorf("%s: stored %q, which reads back as %q (%v)", name, stored, memory.Format(read), err)
		}
	}
}

func TestTagLimit(t *testing.T) {
	numbered := func(n int) []string {
		var tags []string
		for i := range n {
			tags = append(tags, fmt.Sprintf("t%d", i))
		}
		return tags
	}
	tooMany := "an entry has at most 20 tags"
	tests := []struct {
		name    string
		tags    []string
		want    int
		wantErr string
	}{
		{"at the limit", numbered(memory.MaxTags), 20, ""},
		{"over the limit", numbered(memory.MaxTags + 1), 0, tooMany},
		{"repeats do not count", append(numbered(memory.MaxTags), numbered(memory.MaxTags)...), 20, ""},
		{"very many", numbered(130000), 0, tooMany},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			check := func(what string, got []string, err error) {
				t.Helper()
				var invalid *memory.ValidationError
				switch {
				case tt.wantErr == "" && (err != nil || len(got) != tt.want):
					t.Errorf("%s: %d tags, err = %v; want %d", what, len(got), err, tt.want)
				case tt.wantErr != "" && (!errors.As(err, &invalid) || err.Error() != tt.wantErr):
					t.Errorf("%s: err = %v, want the validation error %q", what, err, tt.wantErr)
				}
			}
			start := time.Now()
			s := newStore(t)
			saved, _, err := s.Save(memory.SaveInput{Title: "First", Description: "About the first", Type: "fact", Tags: tt.tags})
			check("Save", saved.Tags, err)

			other := save(t, s, memory.SaveInput{Title: "Second", Description: "Another thing entirely", Type: "gotcha", Force: true})
			updated, err := s.Update(other.ID, memory.UpdateInput{Tags: &tt.tags})
			check("Update", updated.Tags, err)

			data := strings.Replace(specExample, "tags: [git, workflow]", "tags: ["+strings.Join(tt.tags, ", ")+"]", 1)
			parsed, err := memory.Parse([]byte(data))
			check("Parse", parsed.Tags, err)
			_, status, err := s.Check("third", []byte(data))
			if (status == memory.ImportInvalid) != (tt.wantErr != "") {
				t.Errorf("Check: status = %q, err = %v", status, err)
			}
			// The check of repeated tags was quadratic: 130,000 tags took
			// seconds for one entry.
			if spent := time.Since(start); spent > 5*time.Second {
				t.Errorf("took %v", spent)
			}
		})
	}
}

func TestReservedDeviceNamesAreNotIDs(t *testing.T) {
	reserved := []string{"con", "prn", "aux", "nul", "com1", "com9", "lpt1", "lpt9"}
	allowed := []string{"con-fig", "console", "com", "com10", "lpt", "null", "aux-in"}

	for _, id := range reserved {
		t.Run(id, func(t *testing.T) {
			s := newStore(t)
			s.Layer = "shared"
			var invalid *memory.ValidationError

			title := strings.ToUpper(id)
			_, _, err := s.Save(memory.SaveInput{Title: title, Description: "About a device", Type: "fact"})
			want := fmt.Sprintf("title %q gives the id %q, which is a device name on Windows; choose another title", title, id)
			if !errors.As(err, &invalid) || err.Error() != want {
				t.Errorf("Save: err = %v, want the validation error %q", err, want)
			}
			if _, status, err := s.Check(id, []byte(specExample)); status != memory.ImportInvalid || err == nil {
				t.Errorf("Check: status = %q, err = %v; want invalid", status, err)
			}
			entry := specEntry
			entry.ID = id
			if err := s.Add(entry); !errors.As(err, &invalid) {
				t.Errorf("Add: err = %v, want a validation error", err)
			}
			if _, err := os.Stat(s.Dir); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the folder was created: %v", err)
			}

			var out bytes.Buffer
			if _, err := memory.WriteArchive(&out, memory.ArchiveInfo{Date: "2026-12-29"}, []memory.ArchiveEntry{{Layer: "shared", ID: id}}); err == nil || out.Len() != 0 {
				t.Errorf("WriteArchive: err = %v, %d bytes written; want a refusal", err, out.Len())
			}
			archive := gzipOf(t, tarOf(t, tarMember{"export.json", archiveMeta}, tarMember{"shared/" + id + ".md", specExample}))
			_, _, err = memory.ReadArchive(bytes.NewReader(archive))
			want = fmt.Sprintf(`archive member "shared/%s.md" is named after a device on Windows`, id)
			if err == nil || err.Error() != want {
				t.Errorf("ReadArchive: err = %v, want %q", err, want)
			}

			// A file with such a name, made on another system, is not an
			// entry.
			if err := os.MkdirAll(s.Dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(s.Dir, id+".md"), []byte(specExample), 0o644); err != nil {
				t.Skipf("this system cannot hold the file: %v", err)
			}
			entries, problems, err := s.All()
			if err != nil || len(entries) != 0 || len(problems) != 1 {
				t.Errorf("All: %d entries, problems = %v, err = %v; want one problem", len(entries), problems, err)
			}
			exported, problems, err := s.Export()
			if err != nil || len(exported) != 0 || len(problems) != 1 {
				t.Errorf("Export: %d entries, problems = %v, err = %v; want one problem", len(exported), problems, err)
			}
		})
	}

	s := newStore(t)
	var got []string
	for _, id := range allowed {
		if _, status, err := s.Check(id, []byte(specExample)); status != memory.ImportAdd {
			t.Errorf("Check(%q): status = %q, err = %v; want add", id, status, err)
		}
		e := save(t, s, memory.SaveInput{Title: id, Description: "About " + id, Type: "fact", Force: true})
		got = append(got, e.ID)
	}
	if !reflect.DeepEqual(got, allowed) {
		t.Errorf("saved ids = %v, want %v", got, allowed)
	}
}
