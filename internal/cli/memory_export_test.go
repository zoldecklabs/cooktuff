package cli_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zoldecklabs/cooktuff/internal/memory"
	"github.com/zoldecklabs/cooktuff/internal/version"
)

// seedMemory saves three shared entries, one of them superseded, and one
// personal entry.
func seedMemory(m *memoryTest) {
	m.t.Helper()
	m.ok("save", "--shared", "--force", "--title", "Use tabs", "--description", "Indent Go with tabs", "--type", "convention", "--tag", "go", "--tag", "style", "--body", "Tabs, not spaces.\n\nSecond paragraph.")
	m.ok("save", "--shared", "--force", "--title", "Old rule", "--description", "Squash every merge", "--type", "decision")
	m.ok("save", "--shared", "--force", "--title", "New rule", "--description", "Rebase before a merge", "--type", "decision", "--supersedes", "old-rule")
	m.ok("save", "--personal", "--force", "--title", "My editor: \"vim\"", "--description", "Editor settings live in ~/.vimrc", "--type", "fact", "--body", "set ts=4")
}

// entryText is the stored form of a small valid entry.
func entryText(title string) string {
	return "---\ntitle: " + title + "\ndescription: About " + title + "\ntype: fact\ncreated: 2026-12-01\nupdated: 2026-12-02\n---\n\nBody of " + title + ".\n"
}

// tarItem is one member of a hand-built archive. kind 0 is a regular file.
type tarItem struct {
	name string
	kind byte
	body string
	link string
}

func infoItem(formatVersion int) tarItem {
	return tarItem{name: "export.json", body: fmt.Sprintf(`{"format_version":%d}`, formatVersion)}
}

// archiveOf builds a gzip-compressed tar, with none of the checks that
// export applies.
func archiveOf(t *testing.T, items ...tarItem) string {
	t.Helper()
	return gzipText(t, tarText(t, items...))
}

func tarText(t *testing.T, items ...tarItem) string {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, item := range items {
		header := &tar.Header{Name: item.name, Typeflag: item.kind, Linkname: item.link, Mode: 0o644}
		if item.kind == 0 {
			header.Typeflag = tar.TypeReg
			header.Size = int64(len(item.body))
		}
		if err := tw.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if header.Typeflag == tar.TypeReg {
			if _, err := io.WriteString(tw, item.body); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func gzipText(t *testing.T, data string) string {
	t.Helper()
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(zw, data); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

// flipped returns data with one byte changed, fromEnd bytes before its end.
func flipped(data string, fromEnd int) string {
	changed := []byte(data)
	changed[len(changed)-fromEnd] ^= 0xff
	return string(changed)
}

// sparseTar builds a tar whose n entries are sparse files in the PAX
// format: each takes one empty block in the tar and reads as 1 MiB of
// zeros. The tar package does not write such members.
func sparseTar(n int) string {
	var out strings.Builder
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
	block("export.json", '0', `{"format_version":1}`)
	for i := range n {
		size := fmt.Sprint(memory.MaxArchiveEntryBytes)
		block("pax", 'x', record("GNU.sparse.numblocks", "1")+record("GNU.sparse.map", size+",0")+record("GNU.sparse.size", size))
		block(fmt.Sprintf("shared/e%d.md", i), '0', "")
	}
	out.Write(make([]byte, 1024))
	return out.String()
}

// members returns the names and contents of an archive, in order.
func members(t *testing.T, archive string) (names []string, contents map[string]string) {
	t.Helper()
	zr, err := gzip.NewReader(strings.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(zr)
	contents = map[string]string{}
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return names, contents
		}
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, header.Name)
		contents[header.Name] = string(data)
	}
}

func projectName(m *memoryTest) string {
	return memory.Slug(filepath.Base(m.env.WorkDir))
}

func TestMemoryExportThenImport(t *testing.T) {
	from := newMemoryTest(t, "repo")
	seedMemory(from)
	file := filepath.Join(from.env.WorkDir, "cooktuff-memory-"+projectName(from)+"-2026-12-29.tar.gz")

	if got, want := from.ok("export"), "exported 4 entries to "+file+"\nshared 3, personal 1\n"; got != want {
		t.Fatalf("export stdout = %q, want %q", got, want)
	}

	to := newMemoryTest(t, "machine")
	wantAdds := "add shared/new-rule\nadd shared/old-rule\nadd shared/use-tabs\nadd personal/my-editor-vim\nadd 4, same 0, clash 0, invalid 0\n"
	if got := to.ok("import", file); got != wantAdds {
		t.Fatalf("import stdout = %q, want %q", got, wantAdds)
	}
	if got, want := tree(t, to.dir()), tree(t, from.dir()); !reflect.DeepEqual(got, want) {
		t.Errorf("shared layer after import = %v, want %v", got, want)
	}
	personal := func(m *memoryTest) map[string]string {
		files := tree(t, m.personalDir())
		delete(files, "project.json")
		return files
	}
	if got, want := personal(to), personal(from); !reflect.DeepEqual(got, want) || len(got) != 1 {
		t.Errorf("personal layer after import = %v, want %v", got, want)
	}
	if _, ok := tree(t, to.personalDir())["project.json"]; !ok {
		t.Error("import into the personal layer did not write project.json")
	}

	// A second import finds every entry in place.
	before := tree(t, to.env.WorkDir)
	if got, want := to.ok("import", file), "add 0, same 4, clash 0, invalid 0\n"; got != want {
		t.Errorf("second import stdout = %q, want %q", got, want)
	}
	if after := tree(t, to.env.WorkDir); !reflect.DeepEqual(after, before) {
		t.Errorf("second import changed the project: %v, want %v", after, before)
	}
}

func TestMemoryExportArchive(t *testing.T) {
	m := newMemoryTest(t, "repo")
	seedMemory(m)

	m.ok("export", "--output", "a.tar.gz")
	m.ok("export", "--output", "b.tar.gz")
	a := readFile(t, filepath.Join(m.env.WorkDir, "a.tar.gz"))
	if b := readFile(t, filepath.Join(m.env.WorkDir, "b.tar.gz")); a != b {
		t.Error("two exports of the same entries on the same day differ")
	}

	names, contents := members(t, a)
	wantNames := []string{"export.json", "shared/new-rule.md", "shared/old-rule.md", "shared/use-tabs.md", "personal/my-editor-vim.md"}
	if !reflect.DeepEqual(names, wantNames) {
		t.Errorf("archive members = %v, want %v", names, wantNames)
	}
	wantInfo := fmt.Sprintf("{\n  \"format_version\": 1,\n  \"cooktuff_version\": %q,\n  \"project\": %q,\n  \"date\": \"2026-12-29\",\n  \"entries\": {\n    \"personal\": 1,\n    \"shared\": 3\n  }\n}\n",
		version.Version, filepath.Base(m.env.WorkDir))
	if contents["export.json"] != wantInfo {
		t.Errorf("export.json = %q, want %q", contents["export.json"], wantInfo)
	}
	for name, stored := range tree(t, m.dir()) {
		if contents["shared/"+name] != stored {
			t.Errorf("archive member shared/%s = %q, want the stored file %q", name, contents["shared/"+name], stored)
		}
	}
	if got, want := contents["personal/my-editor-vim.md"], readFile(t, filepath.Join(m.personalDir(), "my-editor-vim.md")); got != want {
		t.Errorf("archive member personal/my-editor-vim.md = %q, want %q", got, want)
	}

	// The clock is part of the archive.
	m.day = "2026-12-30"
	m.ok("export", "--output", "c.tar.gz")
	if c := readFile(t, filepath.Join(m.env.WorkDir, "c.tar.gz")); a == c {
		t.Error("an export on another day is the same archive")
	}
}

func TestMemoryExportFlags(t *testing.T) {
	sharedNames := []string{"export.json", "shared/new-rule.md", "shared/old-rule.md", "shared/use-tabs.md"}
	personalNames := []string{"export.json", "personal/my-editor-vim.md"}
	tests := []struct {
		name string
		args []string
		// file is the archive the command must write, relative to the
		// working folder; "" means the archive is on stdout.
		file       string
		wantStdout string
		wantStderr string
		wantNames  []string
	}{
		{
			name: "shared", args: []string{"export", "--shared", "--output", "out.tar.gz"}, file: "out.tar.gz",
			wantStdout: "exported 3 entries to {dir}/out.tar.gz\nshared 3, personal 0\n", wantNames: sharedNames,
		},
		{
			name: "personal", args: []string{"export", "--personal", "--output", "out.tar.gz"}, file: "out.tar.gz",
			wantStdout: "exported 1 entry to {dir}/out.tar.gz\nshared 0, personal 1\n", wantNames: personalNames,
		},
		{
			name: "output in a folder", args: []string{"export", "--personal", "--output=sub/out.tar.gz"}, file: "sub/out.tar.gz",
			wantStdout: "exported 1 entry to {dir}/sub/out.tar.gz\nshared 0, personal 1\n", wantNames: personalNames,
		},
		{
			name: "json", args: []string{"export", "--json", "--shared", "--output", "out.tar.gz"}, file: "out.tar.gz",
			wantStdout: `{"path":"{dir}/out.tar.gz","project":"{project}","date":"2026-12-29","entries":{"personal":0,"shared":3}}` + "\n", wantNames: sharedNames,
		},
		{
			name: "stdout", args: []string{"export", "--personal", "--output", "-"},
			wantStderr: "exported 1 entry to standard output\nshared 0, personal 1\n", wantNames: personalNames,
		},
		{
			name: "stdout with json", args: []string{"export", "--personal", "--json", "--output", "-"},
			wantStderr: `{"path":"-","project":"{project}","date":"2026-12-29","entries":{"personal":1,"shared":0}}` + "\n", wantNames: personalNames,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newMemoryTest(t, "repo")
			seedMemory(m)
			writeFile(t, filepath.Join(m.env.WorkDir, "sub", "keep"), "")
			fill := strings.NewReplacer("{dir}", filepath.ToSlash(m.env.WorkDir), "{project}", filepath.Base(m.env.WorkDir))

			code, stdout, stderr := m.run(tt.args...)
			archive := stdout
			if tt.file != "" {
				archive = readFile(t, filepath.Join(m.env.WorkDir, tt.file))
				// JSON writes a Windows path with doubled backslashes.
				if got := filepath.ToSlash(strings.ReplaceAll(stdout, `\\`, `\`)); got != fill.Replace(tt.wantStdout) {
					t.Errorf("stdout = %q, want %q", got, fill.Replace(tt.wantStdout))
				}
			}
			if code != 0 || stderr != fill.Replace(tt.wantStderr) {
				t.Errorf("code = %d, stderr = %q; want 0, %q", code, stderr, fill.Replace(tt.wantStderr))
			}
			if names, _ := members(t, archive); !reflect.DeepEqual(names, tt.wantNames) {
				t.Errorf("archive members = %v, want %v", names, tt.wantNames)
			}
		})
	}
}

func TestMemoryExportEmptyProject(t *testing.T) {
	m := newMemoryTest(t, "repo")
	if got, want := filepath.ToSlash(m.ok("export", "--output", "out.tar.gz")), "exported 0 entries to "+filepath.ToSlash(m.env.WorkDir)+"/out.tar.gz\nshared 0, personal 0\n"; got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
	if names, _ := members(t, readFile(t, filepath.Join(m.env.WorkDir, "out.tar.gz"))); !reflect.DeepEqual(names, []string{"export.json"}) {
		t.Errorf("archive members = %v, want only export.json", names)
	}
}

func TestMemoryExportNeverOverwrites(t *testing.T) {
	m := newMemoryTest(t, "repo")
	seedMemory(m)
	existing := filepath.Join(m.env.WorkDir, "out.tar.gz")
	defaultFile := filepath.Join(m.env.WorkDir, "cooktuff-memory-"+projectName(m)+"-2026-12-29.tar.gz")
	writeFile(t, existing, "mine")
	writeFile(t, defaultFile, "mine too")

	tests := []struct {
		name string
		args []string
		file string
		want string
	}{
		{"named file", []string{"export", "--output", "out.tar.gz"}, existing, "mine"},
		{"default file", []string{"export"}, defaultFile, "mine too"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := m.run(tt.args...)
			wantStderr := "cooktuff: memory export: " + tt.file + " already exists; export never overwrites a file\n"
			if code != 1 || stdout != "" || stderr != wantStderr {
				t.Errorf("code = %d, stdout = %q, stderr = %q; want 1, \"\", %q", code, stdout, stderr, wantStderr)
			}
			if got := readFile(t, tt.file); got != tt.want {
				t.Errorf("existing file = %q, want it kept as %q", got, tt.want)
			}
		})
	}
}

func TestMemoryExportSkipsUnreadableFiles(t *testing.T) {
	m := newMemoryTest(t, "repo")
	seedMemory(m)
	broken := filepath.Join(m.dir(), "broken.md")
	writeFile(t, broken, "no frontmatter\n")

	code, stdout, stderr := m.run("export", "--shared", "--output", "out.tar.gz")
	wantStderr := "cooktuff: memory: skipped " + broken + ": no frontmatter: the first line must be ---\n"
	if code != 0 || !strings.HasPrefix(stdout, "exported 3 entries to ") || stderr != wantStderr {
		t.Errorf("code = %d, stdout = %q, stderr = %q; want 0, 3 entries, %q", code, stdout, stderr, wantStderr)
	}
}

func TestMemoryExportImportUsageErrors(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStderr string
	}{
		{"export with an argument", []string{"export", "file.tar.gz"}, 2, "cooktuff: memory export: unexpected argument \"file.tar.gz\"\n"},
		{"export with both layers", []string{"export", "--shared", "--personal"}, 2, "cooktuff: memory export: --shared and --personal cannot be used together\n"},
		{"export without an output name", []string{"export", "--output", ""}, 2, "cooktuff: memory export: --output needs a file name, or - for stdout\n"},
		{"export with an unknown flag", []string{"export", "--dry-run"}, 2, "cooktuff: memory export: unknown flag \"--dry-run\"\n"},
		{"import without a file", []string{"import"}, 2, "cooktuff: memory import: needs one archive file, or - for stdin\n"},
		{"import with two files", []string{"import", "a", "b"}, 2, "cooktuff: memory import: needs one archive file, or - for stdin\n"},
		{"import with both layers", []string{"import", "a", "--shared", "--personal"}, 2, "cooktuff: memory import: --shared and --personal cannot be used together\n"},
		{"import with an unknown flag", []string{"import", "a", "--output", "b"}, 2, "cooktuff: memory import: unknown flag \"--output\"\n"},
		{"import from a missing file", []string{"import", "missing.tar.gz"}, 1, "cooktuff: memory import: open {dir}/missing.tar.gz: "},
		{"import from stdin without one", []string{"import", "-"}, 1, "cooktuff: memory import: no archive on stdin\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newMemoryTest(t, "repo")
			code, stdout, stderr := m.run(tt.args...)
			want := strings.ReplaceAll(tt.wantStderr, "{dir}", filepath.ToSlash(m.env.WorkDir))
			if code != tt.wantCode || stdout != "" || !strings.HasPrefix(filepath.ToSlash(stderr), want) || (strings.HasSuffix(want, "\n") && stderr != want) {
				t.Errorf("code = %d, stdout = %q, stderr = %q; want %d, \"\", %q", code, stdout, stderr, tt.wantCode, want)
			}
		})
	}
}

// statusArchive holds one entry for each import status, given a project
// from statusProject.
func statusArchive(t *testing.T) string {
	t.Helper()
	return archiveOf(t,
		infoItem(1),
		tarItem{name: "shared/fresh.md", body: entryText("Fresh")},
		tarItem{name: "shared/known.md", body: entryText("Known")},
		tarItem{name: "shared/taken.md", body: entryText("Taken")},
		tarItem{name: "shared/broken.md", body: "---\ntitle: Broken\n---\n"},
		tarItem{name: "personal/mine.md", body: entryText("Mine")},
	)
}

// statusProject holds an entry equal to one in statusArchive and an entry
// that differs from one.
func statusProject(t *testing.T) *memoryTest {
	t.Helper()
	m := newMemoryTest(t, "repo")
	writeFile(t, filepath.Join(m.dir(), "known.md"), entryText("Known"))
	writeFile(t, filepath.Join(m.dir(), "taken.md"), entryText("Taken here first"))
	return m
}

const statusLines = `add shared/fresh
clash shared/taken: an entry with this id and other content exists
invalid shared/broken: description is missing
add personal/mine
add 2, same 1, clash 1, invalid 1
`

const statusFailure = "cooktuff: memory import: 2 entries not imported (clash 1, invalid 1)\n"

func TestMemoryImportStatuses(t *testing.T) {
	m := statusProject(t)
	code, stdout, stderr := m.withStdin(statusArchive(t)).run("import", "-")
	if code != 1 || stdout != statusLines || stderr != statusFailure {
		t.Errorf("code = %d, stdout = %q, stderr = %q; want 1, %q, %q", code, stdout, stderr, statusLines, statusFailure)
	}
	want := map[string]string{"fresh.md": entryText("Fresh"), "known.md": entryText("Known"), "taken.md": entryText("Taken here first")}
	if got := tree(t, m.dir()); !reflect.DeepEqual(got, want) {
		t.Errorf("shared layer = %v, want %v", got, want)
	}
	if got := readFile(t, filepath.Join(m.personalDir(), "mine.md")); got != entryText("Mine") {
		t.Errorf("personal entry = %q, want %q", got, entryText("Mine"))
	}
}

func TestMemoryImportDryRun(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{"from stdin", []string{"import", "-", "--dry-run"}},
		{"to one layer", []string{"import", "--dry-run", "-", "--personal"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := statusProject(t)
			project, app := tree(t, m.env.WorkDir), tree(t, m.env.AppDir)

			code, stdout, stderr := m.withStdin(statusArchive(t)).run(tt.args...)
			if code != 1 || !strings.HasSuffix(stdout, "dry run: nothing written\n") || !strings.HasPrefix(stderr, "cooktuff: memory import: ") {
				t.Errorf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
			}
			if tt.name == "from stdin" && stdout != statusLines+"dry run: nothing written\n" {
				t.Errorf("stdout = %q, want the lines of a real import and the dry run line", stdout)
			}
			if got := tree(t, m.env.WorkDir); !reflect.DeepEqual(got, project) {
				t.Errorf("project after a dry run = %v, want %v", got, project)
			}
			if got := tree(t, m.env.AppDir); !reflect.DeepEqual(got, app) {
				t.Errorf("application folder after a dry run = %v, want %v", got, app)
			}
		})
	}
}

func TestMemoryImportJSON(t *testing.T) {
	m := statusProject(t)
	code, stdout, stderr := m.withStdin(statusArchive(t)).run("import", "-", "--json")
	if code != 1 || stderr != statusFailure {
		t.Errorf("code = %d, stderr = %q; want 1, %q", code, stderr, statusFailure)
	}
	var got any
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout)
	}
	entry := func(layer, id, status, reason string) map[string]any {
		return map[string]any{"id": id, "layer": layer, "status": status, "reason": reason}
	}
	want := map[string]any{
		"dry_run": false,
		"entries": []any{
			entry("shared", "fresh", "add", ""),
			entry("shared", "known", "same", ""),
			entry("shared", "taken", "clash", "an entry with this id and other content exists"),
			entry("shared", "broken", "invalid", "description is missing"),
			entry("personal", "mine", "add", ""),
		},
		"add": 2.0, "same": 1.0, "clash": 1.0, "invalid": 1.0,
		"dangling": []any{},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("stdout = %s\nwant %v", stdout, want)
	}
}

func TestMemoryImportLayerFlags(t *testing.T) {
	archive := func(t *testing.T) string {
		return archiveOf(t,
			infoItem(1),
			tarItem{name: "shared/one.md", body: entryText("One")},
			tarItem{name: "personal/two.md", body: entryText("Two")},
			// One id in both layers: equal content once, other content once.
			tarItem{name: "shared/both.md", body: entryText("Both")},
			tarItem{name: "personal/both.md", body: entryText("Both")},
			tarItem{name: "shared/split.md", body: entryText("Split")},
			tarItem{name: "personal/split.md", body: entryText("Split, differently")},
		)
	}
	tests := []struct {
		flag         string
		wantShared   []string
		wantPersonal []string
	}{
		{"--shared", []string{"both.md", "one.md", "split.md", "two.md"}, nil},
		{"--personal", nil, []string{"both.md", "one.md", "split.md", "two.md"}},
	}
	for _, tt := range tests {
		t.Run(tt.flag, func(t *testing.T) {
			m := newMemoryTest(t, "repo")
			layer := strings.TrimPrefix(tt.flag, "--")
			code, stdout, stderr := m.withStdin(archive(t)).run("import", "-", tt.flag)
			wantStdout := strings.ReplaceAll("add L/one\nadd L/two\nadd L/both\nadd L/split\nclash L/split: another entry in the archive has this id and other content\nadd 4, same 1, clash 1, invalid 0\n", "L", layer)
			if code != 1 || stdout != wantStdout || stderr != "cooktuff: memory import: 1 entry not imported (clash 1, invalid 0)\n" {
				t.Errorf("code = %d, stdout = %q, stderr = %q; want 1, %q", code, stdout, stderr, wantStdout)
			}
			sorted := func(dir string) []string {
				var names []string
				for _, name := range slices.Sorted(maps.Keys(tree(t, dir))) {
					if strings.HasSuffix(name, ".md") {
						names = append(names, name)
					}
				}
				return names
			}
			if got := sorted(m.dir()); !reflect.DeepEqual(got, tt.wantShared) {
				t.Errorf("shared entries = %v, want %v", got, tt.wantShared)
			}
			if got := sorted(filepath.Join(m.env.AppDir, "memory")); len(got) != len(tt.wantPersonal) {
				t.Errorf("personal entries = %v, want %v", got, tt.wantPersonal)
			}
			if tt.wantShared != nil {
				if got := readFile(t, filepath.Join(m.dir(), "split.md")); got != entryText("Split") {
					t.Errorf("split.md = %q, want the first entry of the archive", got)
				}
			}
		})
	}
}

func TestMemoryImportSupersededByAbsentEntry(t *testing.T) {
	superseded := func(by string) string {
		return strings.Replace(entryText("Old"), "---\n\n", "superseded_by: "+by+"\n---\n\n", 1)
	}
	tests := []struct {
		name       string
		items      []tarItem
		wantStdout string
	}{
		{
			name:       "absent",
			items:      []tarItem{{name: "shared/old.md", body: superseded("gone")}},
			wantStdout: "add shared/old\ndangling shared/old: superseded_by names gone, which is not in the shared layer\nadd 1, same 0, clash 0, invalid 0\n",
		},
		{
			name:       "in the archive",
			items:      []tarItem{{name: "shared/old.md", body: superseded("new")}, {name: "shared/new.md", body: entryText("New")}},
			wantStdout: "add shared/old\nadd shared/new\nadd 2, same 0, clash 0, invalid 0\n",
		},
		{
			name:       "in the project",
			items:      []tarItem{{name: "shared/old.md", body: superseded("here")}},
			wantStdout: "add shared/old\nadd 1, same 0, clash 0, invalid 0\n",
		},
		{
			name:       "in the other layer only",
			items:      []tarItem{{name: "personal/old.md", body: superseded("here")}},
			wantStdout: "add personal/old\ndangling personal/old: superseded_by names here, which is not in the personal layer\nadd 1, same 0, clash 0, invalid 0\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newMemoryTest(t, "repo")
			writeFile(t, filepath.Join(m.dir(), "here.md"), entryText("Here"))
			archive := archiveOf(t, append([]tarItem{infoItem(1)}, tt.items...)...)

			if got := m.withStdin(archive).ok("import", "-"); got != tt.wantStdout {
				t.Errorf("stdout = %q, want %q", got, tt.wantStdout)
			}
			layer, _, _ := strings.Cut(tt.items[0].name, "/")
			dir := m.dir()
			if layer == "personal" {
				dir = m.personalDir()
			}
			if got := readFile(t, filepath.Join(dir, "old.md")); got != tt.items[0].body {
				t.Errorf("old.md = %q, want superseded_by kept: %q", got, tt.items[0].body)
			}
		})
	}
}

func TestMemoryImportRefusesHostileArchives(t *testing.T) {
	good := tarItem{name: "shared/good.md", body: entryText("Good")}
	big := strings.Repeat("a", memory.MaxArchiveEntryBytes)
	var many, bomb []tarItem
	for i := range memory.MaxArchiveMembers + 1 {
		many = append(many, tarItem{name: fmt.Sprintf("shared/entry-%d.md", i)})
	}
	for i := 0; i*memory.MaxArchiveEntryBytes <= memory.MaxArchiveTotalBytes; i++ {
		bomb = append(bomb, tarItem{name: fmt.Sprintf("shared/entry-%d.md", i), body: big})
	}
	with := func(items ...tarItem) string {
		return archiveOf(t, append([]tarItem{infoItem(1), good}, items...)...)
	}

	tests := []struct {
		name    string
		archive string
		want    string
	}{
		{"path traversal", with(tarItem{name: "shared/../../evil.md", body: entryText("Evil")}), `archive member "shared/../../evil.md" has .. in its name`},
		{"path traversal from the top", with(tarItem{name: "../evil.md", body: entryText("Evil")}), `archive member "../evil.md" has .. in its name`},
		{"absolute name", with(tarItem{name: "/tmp/evil.md", body: entryText("Evil")}), `archive member "/tmp/evil.md" has an absolute name`},
		{"backslash", with(tarItem{name: `shared\evil.md`, body: entryText("Evil")}), `archive member "shared\\evil.md" has a backslash in its name`},
		{"backslash traversal", with(tarItem{name: `shared/..\..\evil.md`, body: entryText("Evil")}), `has a backslash in its name`},
		{"symbolic link", with(tarItem{name: "shared/evil.md", kind: tar.TypeSymlink, link: "/etc/passwd"}), `archive member "shared/evil.md" is a symbolic link; only regular files are allowed`},
		{"hard link", with(tarItem{name: "shared/evil.md", kind: tar.TypeLink, link: "shared/good.md"}), `archive member "shared/evil.md" is a hard link; only regular files are allowed`},
		{"device", with(tarItem{name: "shared/evil.md", kind: tar.TypeChar}), `archive member "shared/evil.md" is a device; only regular files are allowed`},
		{"folder", with(tarItem{name: "shared/", kind: tar.TypeDir}), `archive member "shared/" is a folder; only regular files are allowed`},
		{"named pipe", with(tarItem{name: "shared/evil.md", kind: tar.TypeFifo}), `archive member "shared/evil.md" is not a regular file`},
		{"duplicate name", with(tarItem{name: "shared/good.md", body: entryText("Evil")}), `archive member "shared/good.md" appears twice`},
		{"duplicate export.json", with(infoItem(1)), `archive member "export.json" appears twice`},
		{"oversized entry", with(tarItem{name: "shared/evil.md", body: big + "a"}), `archive member "shared/evil.md" is larger than 1 MiB`},
		{"too many entries", with(many...), `archive has more than 5000 members`},
		{"decompression bomb", with(bomb...), `archive unpacks to more than 32 MiB`},
		{"wrong prefix", with(tarItem{name: "other/evil.md", body: entryText("Evil")}), `archive member "other/evil.md" is not in shared/ or personal/`},
		{"no prefix", with(tarItem{name: "evil.md", body: entryText("Evil")}), `archive member "evil.md" is not in shared/ or personal/`},
		{"prefix with a dot", with(tarItem{name: "./shared/evil.md", body: entryText("Evil")}), `archive member "./shared/evil.md" is not in shared/ or personal/`},
		{"nested folder", with(tarItem{name: "shared/sub/evil.md", body: entryText("Evil")}), `archive member "shared/sub/evil.md" is not named <id>.md`},
		{"name that is not an id", with(tarItem{name: "shared/Evil_File.md", body: entryText("Evil")}), `archive member "shared/Evil_File.md" is not named <id>.md`},
		{"hidden file", with(tarItem{name: "shared/.evil.md", body: entryText("Evil")}), `archive member "shared/.evil.md" is not named <id>.md`},
		{"other extension", with(tarItem{name: "shared/evil.sh", body: "#!/bin/sh\n"}), `archive member "shared/evil.sh" is not named <id>.md`},
		{"unknown version", archiveOf(t, infoItem(2), good), `archive format version 2 is not supported; this cooktuff reads version 1`},
		{"no version", archiveOf(t, tarItem{name: "export.json", body: "{}"}, good), `archive format version 0 is not supported; this cooktuff reads version 1`},
		{"export.json that is not JSON", archiveOf(t, tarItem{name: "export.json", body: "version 1"}, good), `export.json is not valid`},
		{"no export.json", archiveOf(t, good), `archive has no export.json`},
		{"archive too large", strings.Repeat("\x00", memory.MaxArchiveBytes+1), `archive is larger than 16 MiB`},
		{"not gzip", "---\ntitle: Good\n---\n", `archive is not a gzip file`},
		{"cut short", with()[:60], `archive is damaged: unexpected EOF`},
		{"no gzip trailer", with()[:len(with())-8], `archive is damaged: unexpected EOF`},
		{"bad checksum", flipped(with(), 6), `archive is damaged: gzip: invalid checksum`},
		{"trailing data", with() + "GARBAGE", `archive has data after its end`},
		{"second gzip member", with() + with(), `archive has data after its end`},
		{"no tar end marker", gzipText(t, tarText(t, infoItem(1), good)[:4*512]), `archive is cut short: the tar end marker is missing`},
		{"data after the tar end marker", gzipText(t, tarText(t, infoItem(1), good)+tarText(t, tarItem{name: "../evil.md", body: entryText("Evil")})), `archive has data after the tar end marker`},
		{"sparse entries", gzipText(t, sparseTar(memory.MaxArchiveMembers-1)), `archive member "shared/e0.md" is a sparse file; only regular files are allowed`},
		{"device name on Windows", with(tarItem{name: "shared/nul.md", body: entryText("Evil")}), `archive member "shared/nul.md" is named after a device on Windows`},
		{"device name with a number", with(tarItem{name: "personal/com1.md", body: entryText("Evil")}), `archive member "personal/com1.md" is named after a device on Windows`},
		{"empty", "", `archive is not a gzip file`},
	}
	for _, tt := range tests {
		for _, source := range []string{"stdin", "file"} {
			t.Run(tt.name+" from "+source, func(t *testing.T) {
				m := newMemoryTest(t, "repo")
				writeFile(t, filepath.Join(m.dir(), "kept.md"), entryText("Kept"))
				// The archive file is outside the project and the
				// application folder, so both can be compared whole.
				args := []string{"import", "-"}
				if source == "file" {
					file := filepath.Join(t.TempDir(), "hostile.tar.gz")
					writeFile(t, file, tt.archive)
					args = []string{"import", file}
				} else {
					m.withStdin(tt.archive)
				}
				project, app := tree(t, m.env.WorkDir), tree(t, m.env.AppDir)

				code, stdout, stderr := m.run(args...)
				if code != 1 || stdout != "" || !strings.HasPrefix(stderr, "cooktuff: memory import: ") || !strings.Contains(stderr, tt.want) || strings.Count(stderr, "\n") != 1 {
					t.Errorf("code = %d, stdout = %q, stderr = %q; want 1, \"\", one line with %q", code, stdout, stderr, tt.want)
				}
				if got := tree(t, m.env.WorkDir); !reflect.DeepEqual(got, project) {
					t.Errorf("project changed: %v, want %v", slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(project)))
				}
				if got := tree(t, m.env.AppDir); !reflect.DeepEqual(got, app) {
					t.Errorf("application folder changed: %v, want %v", slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(app)))
				}
			})
		}
	}
}

func TestMemoryImportInvalidEntries(t *testing.T) {
	tests := []struct {
		name string
		body string
		want string
	}{
		{"empty", "", "no frontmatter: the first line must be ---"},
		{"not UTF-8", "---\ntitle: \xff\n---\n", "file is not UTF-8"},
		{"unknown field", strings.Replace(entryText("Evil"), "type:", "run: rm -rf\ntype:", 1), `unknown field "run"`},
		{"unknown type", strings.Replace(entryText("Evil"), "type: fact", "type: script", 1), `unknown type "script" (types: decision, convention, fact, gotcha)`},
		{"superseded_by that is not an id", strings.Replace(entryText("Evil"), "---\n\n", "superseded_by: ../evil\n---\n\n", 1), `superseded_by: "../evil" is not an entry id`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newMemoryTest(t, "repo")
			archive := archiveOf(t, infoItem(1), tarItem{name: "shared/evil.md", body: tt.body})
			project, app := tree(t, m.env.WorkDir), tree(t, m.env.AppDir)

			code, stdout, stderr := m.withStdin(archive).run("import", "-")
			wantStdout := "invalid shared/evil: " + tt.want + "\nadd 0, same 0, clash 0, invalid 1\n"
			if code != 1 || stdout != wantStdout || stderr != "cooktuff: memory import: 1 entry not imported (clash 0, invalid 1)\n" {
				t.Errorf("code = %d, stdout = %q, stderr = %q; want 1, %q", code, stdout, stderr, wantStdout)
			}
			if got := tree(t, m.env.WorkDir); !reflect.DeepEqual(got, project) {
				t.Errorf("project changed: %v, want %v", got, project)
			}
			if got := tree(t, m.env.AppDir); !reflect.DeepEqual(got, app) {
				t.Errorf("application folder changed: %v, want %v", got, app)
			}
		})
	}
}

func TestMemoryImportOfAHandEditedEntry(t *testing.T) {
	// An entry that parses but is not in the form the store writes is
	// stored in that form, and importing it again finds it in place.
	edited := "---\r\ntitle: 'Edited'\r\ndescription: About Edited\r\ntype: fact\r\ncreated: 2026-12-01\r\nupdated: 2026-12-02\r\n---\r\nBody of Edited.\r\n\r\n"
	m := newMemoryTest(t, "repo")
	archive := archiveOf(t, infoItem(1), tarItem{name: "shared/edited.md", body: edited})

	if got, want := m.withStdin(archive).ok("import", "-"), "add shared/edited\nadd 1, same 0, clash 0, invalid 0\n"; got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
	if got := readFile(t, filepath.Join(m.dir(), "edited.md")); got != entryText("Edited") {
		t.Errorf("edited.md = %q, want %q", got, entryText("Edited"))
	}
	if got, want := m.withStdin(archive).ok("import", "-"), "add 0, same 1, clash 0, invalid 0\n"; got != want {
		t.Errorf("second import stdout = %q, want %q", got, want)
	}
}

func TestMemoryImportTwiceReportsSame(t *testing.T) {
	head := "---\ntitle: T\ndescription: D\ntype: fact\ncreated: 2026-01-01\nupdated: 2026-01-01\n---\n"
	tests := []struct {
		name string
		body string
	}{
		{"two blank lines after the frontmatter", "\n\nbody\n"},
		{"cr cr lf", "\nx\r\r\ny\n"},
		{"cr cr cr lf", "\nx\r\r\r\ny\n"},
		{"cr at the end", "\nx\r"},
		{"blank lines at the end", "\nbody\n\n\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newMemoryTest(t, "repo")
			archive := archiveOf(t, infoItem(1), tarItem{name: "shared/a.md", body: head + tt.body}, tarItem{name: "personal/a.md", body: head + tt.body})

			if got, want := m.withStdin(archive).ok("import", "-"), "add shared/a\nadd personal/a\nadd 2, same 0, clash 0, invalid 0\n"; got != want {
				t.Fatalf("first import stdout = %q, want %q", got, want)
			}
			stored := tree(t, m.dir())
			if got, want := m.withStdin(archive).ok("import", "-"), "add 0, same 2, clash 0, invalid 0\n"; got != want {
				t.Errorf("second import stdout = %q, want %q", got, want)
			}
			if got := tree(t, m.dir()); !reflect.DeepEqual(got, stored) {
				t.Errorf("second import changed the entry: %q, want %q", got, stored)
			}
			// What export writes from here imports as the same, too.
			code, exported, _ := m.run("export", "--output", "-")
			if got, want := m.withStdin(exported).ok("import", "-"), "add 0, same 2, clash 0, invalid 0\n"; code != 0 || got != want {
				t.Errorf("import of the export: code = %d, stdout = %q, want %q", code, got, want)
			}
		})
	}
}

func TestMemoryExportRefusesAnArchiveThatImportCannotRead(t *testing.T) {
	m := newMemoryTest(t, "repo")
	// 30 entries that gzip cannot make much smaller: 23 MiB of entries,
	// which is allowed, in an archive over the 16 MiB that import reads.
	random := rand.NewChaCha8([32]byte{43})
	for i := range 30 {
		data := make([]byte, 585000)
		_, _ = random.Read(data)
		title := fmt.Sprintf("Entry %d", i)
		writeFile(t, filepath.Join(m.dir(), fmt.Sprintf("entry-%d.md", i)), strings.Replace(entryText(title), "Body of "+title+".", base64.StdEncoding.EncodeToString(data), 1))
	}
	before := tree(t, m.env.WorkDir)

	tests := []struct {
		name string
		args []string
	}{
		{"default file", []string{"export"}},
		{"named file", []string{"export", "--output", "out.tar.gz"}},
		{"stdout", []string{"export", "--output", "-"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := m.run(tt.args...)
			want := "cooktuff: memory export: write archive: the archive takes more than 16 MiB, the most that import reads\n"
			if code != 1 || stdout != "" || stderr != want {
				t.Errorf("code = %d, %d bytes on stdout, stderr = %q; want 1, none, %q", code, len(stdout), stderr, want)
			}
			if after := tree(t, m.env.WorkDir); !reflect.DeepEqual(slices.Sorted(maps.Keys(after)), slices.Sorted(maps.Keys(before))) {
				t.Errorf("files after the refusal = %v, want %v", slices.Sorted(maps.Keys(after)), slices.Sorted(maps.Keys(before)))
			}
		})
	}

	// One layer at a time fits, and import reads it.
	writeFile(t, filepath.Join(m.dir(), "entry-29.md"), entryText("Entry 29"))
	for i := 20; i < 29; i++ {
		writeFile(t, filepath.Join(m.dir(), fmt.Sprintf("entry-%d.md", i)), entryText(fmt.Sprintf("Entry %d", i)))
	}
	m.ok("export", "--output", "fits.tar.gz")
	to := newMemoryTest(t, "repo")
	if got := to.ok("import", filepath.Join(m.env.WorkDir, "fits.tar.gz")); !strings.HasSuffix(got, "add 30, same 0, clash 0, invalid 0\n") {
		t.Errorf("import of the archive that fits: %q", got[max(0, len(got)-80):])
	}
}

func TestMemoryTagLimitAndDeviceNames(t *testing.T) {
	var tags, manyTags []string
	for i := range memory.MaxTags + 1 {
		tags = append(tags, "--tag", fmt.Sprintf("t%d", i))
		manyTags = append(manyTags, fmt.Sprintf("t%d", i))
	}
	tests := []struct {
		name       string
		args       []string
		stdin      string
		wantStderr string
	}{
		{"save with too many tags", append([]string{"save", "--title", "Second", "--description", "Something else entirely", "--type", "gotcha"}, tags...), "", "cooktuff: memory save: an entry has at most 20 tags\n"},
		{"update with too many tags", append([]string{"update", "first"}, tags...), "", "cooktuff: memory update: an entry has at most 20 tags\n"},
		{"save with a device name", []string{"save", "--title", "NUL", "--description", "Where output goes to vanish", "--type", "fact"}, "", "cooktuff: memory save: title \"NUL\" gives the id \"nul\", which is a device name on Windows; choose another title\n"},
		{"save with a numbered device name", []string{"save", "--title", "COM1", "--description", "The serial port of old", "--type", "fact"}, "", "cooktuff: memory save: title \"COM1\" gives the id \"com1\", which is a device name on Windows; choose another title\n"},
		{"show a device name", []string{"show", "aux"}, "", "cooktuff: memory show: no entry \"aux\"\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newMemoryTest(t, "repo")
			m.ok("save", "--title", "First", "--description", "About the first", "--type", "fact", "--tag", "one")
			before := tree(t, m.env.WorkDir)

			code, stdout, stderr := m.run(tt.args...)
			if code == 0 || stdout != "" || stderr != tt.wantStderr {
				t.Errorf("code = %d, stdout = %q, stderr = %q; want a failure with %q", code, stdout, stderr, tt.wantStderr)
			}
			if after := tree(t, m.env.WorkDir); !reflect.DeepEqual(after, before) {
				t.Errorf("project changed: %v, want %v", after, before)
			}
		})
	}

	// An archive entry with too many tags is invalid, however many.
	for _, n := range []int{memory.MaxTags + 1, 130000} {
		t.Run(fmt.Sprintf("import %d tags", n), func(t *testing.T) {
			for len(manyTags) < n {
				manyTags = append(manyTags, fmt.Sprintf("t%d", len(manyTags)))
			}
			body := strings.Replace(entryText("Tagged"), "type: fact", "type: fact\ntags: ["+strings.Join(manyTags[:n], ",")+"]", 1)
			items := []tarItem{infoItem(1)}
			for i := range 8 {
				items = append(items, tarItem{name: fmt.Sprintf("shared/tagged-%d.md", i), body: body})
			}
			m := newMemoryTest(t, "repo")
			start := time.Now()
			code, stdout, stderr := m.withStdin(archiveOf(t, items...)).run("import", "-", "--dry-run")
			if code != 1 || !strings.HasPrefix(stdout, "invalid shared/tagged-0: an entry has at most 20 tags\n") || !strings.Contains(stdout, "add 0, same 0, clash 0, invalid 8\n") || stderr == "" {
				t.Errorf("code = %d, stdout = %.200q, stderr = %q", code, stdout, stderr)
			}
			if spent := time.Since(start); spent > 10*time.Second {
				t.Errorf("took %v", spent)
			}
		})
	}
}
