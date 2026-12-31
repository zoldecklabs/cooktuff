package generate_test

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/zoldecklabs/cooktuff/internal/config"
	"github.com/zoldecklabs/cooktuff/internal/generate"
)

const manifestPath = ".cooktuff/manifest.json"

func file(path, content string) generate.Output {
	return generate.File(path, []byte(content), 0o644)
}

func write(t *testing.T, root, path, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func remove(t *testing.T, root, path string) {
	t.Helper()
	if err := os.Remove(filepath.Join(root, filepath.FromSlash(path))); err != nil {
		t.Fatal(err)
	}
}

func link(t *testing.T, root, path, target string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, full); err != nil {
		t.Fatal(err)
	}
}

// disk describes what is at path: "absent", "dir", "file:<content>" or
// "symlink:<target>".
func disk(t *testing.T, root, path string) string {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(path))
	info, err := os.Lstat(full)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "absent"
	case err != nil:
		t.Fatal(err)
	case info.Mode()&fs.ModeSymlink != 0:
		target, err := os.Readlink(full)
		if err != nil {
			t.Fatal(err)
		}
		// Windows hands the target back with backslashes.
		return "symlink:" + filepath.ToSlash(target)
	case info.IsDir():
		return "dir"
	}
	content, err := os.ReadFile(full)
	if err != nil {
		t.Fatal(err)
	}
	return "file:" + string(content)
}

// tracked returns the paths recorded in the manifest, sorted.
func tracked(t *testing.T, root string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(manifestPath)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Outputs map[string]struct {
			Kind string `json:"kind"`
			Hash string `json:"hash"`
		} `json:"outputs"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("manifest is not valid JSON: %v", err)
	}
	return slices.Sorted(maps.Keys(m.Outputs))
}

// snapshot maps every path under root to its disk description.
func snapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	got := map[string]string{}
	err := filepath.WalkDir(root, func(full string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, full)
		if err != nil {
			return err
		}
		got[filepath.ToSlash(rel)] = disk(t, root, rel)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// claimAll stands for adapters that generate everything the tests sync.
func claimAll(generate.Item) bool { return true }

func mustSync(t *testing.T, root string, outputs []generate.Output) []generate.Action {
	t.Helper()
	actions, err := generate.Sync(root, outputs, claimAll, false)
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	return actions
}

func TestSync(t *testing.T) {
	const (
		foreign  = "exists and was not created by cooktuff"
		edited   = "changed since the last sync"
		orphaned = "changed since the last sync; left in place and no longer tracked"
	)

	tests := []struct {
		name string
		// first is synced before the case to record ownership.
		first []generate.Output
		// change edits the disk between the first sync and the one under test.
		change      func(t *testing.T, root string)
		outputs     []generate.Output
		want        []generate.Action
		wantDisk    map[string]string
		wantTracked []string
	}{
		{
			name:        "absent path is created with its parent folders",
			outputs:     []generate.Output{file("a/b/c.md", "one")},
			want:        []generate.Action{{Path: "a/b/c.md", Op: generate.OpCreate}},
			wantDisk:    map[string]string{"a/b/c.md": "file:one"},
			wantTracked: []string{"a/b/c.md"},
		},
		{
			name:        "own file with the desired content is unchanged",
			first:       []generate.Output{file("a.md", "one")},
			outputs:     []generate.Output{file("a.md", "one")},
			want:        []generate.Action{{Path: "a.md", Op: generate.OpUnchanged}},
			wantDisk:    map[string]string{"a.md": "file:one"},
			wantTracked: []string{"a.md"},
		},
		{
			name:        "own file with different desired content is updated",
			first:       []generate.Output{file("a.md", "one")},
			outputs:     []generate.Output{file("a.md", "two")},
			want:        []generate.Action{{Path: "a.md", Op: generate.OpUpdate}},
			wantDisk:    map[string]string{"a.md": "file:two"},
			wantTracked: []string{"a.md"},
		},
		{
			name:        "file edited by the user is a conflict and is not touched",
			first:       []generate.Output{file("a.md", "one")},
			change:      func(t *testing.T, root string) { write(t, root, "a.md", "mine") },
			outputs:     []generate.Output{file("a.md", "two")},
			want:        []generate.Action{{Path: "a.md", Op: generate.OpConflict, Reason: edited}},
			wantDisk:    map[string]string{"a.md": "file:mine"},
			wantTracked: []string{"a.md"},
		},
		{
			name:        "file edited to the desired content is adopted again",
			first:       []generate.Output{file("a.md", "one")},
			change:      func(t *testing.T, root string) { write(t, root, "a.md", "two") },
			outputs:     []generate.Output{file("a.md", "two")},
			want:        []generate.Action{{Path: "a.md", Op: generate.OpAdopt}},
			wantDisk:    map[string]string{"a.md": "file:two"},
			wantTracked: []string{"a.md"},
		},
		{
			name:        "file deleted by the user is created again",
			first:       []generate.Output{file("a.md", "one")},
			change:      func(t *testing.T, root string) { remove(t, root, "a.md") },
			outputs:     []generate.Output{file("a.md", "one")},
			want:        []generate.Action{{Path: "a.md", Op: generate.OpCreate}},
			wantDisk:    map[string]string{"a.md": "file:one"},
			wantTracked: []string{"a.md"},
		},
		{
			name:        "foreign file equal to the desired output is adopted",
			change:      func(t *testing.T, root string) { write(t, root, "a.md", "one") },
			outputs:     []generate.Output{file("a.md", "one")},
			want:        []generate.Action{{Path: "a.md", Op: generate.OpAdopt}},
			wantDisk:    map[string]string{"a.md": "file:one"},
			wantTracked: []string{"a.md"},
		},
		{
			name:     "foreign file that differs is a conflict and is not touched",
			change:   func(t *testing.T, root string) { write(t, root, "a.md", "mine") },
			outputs:  []generate.Output{file("a.md", "one")},
			want:     []generate.Action{{Path: "a.md", Op: generate.OpConflict, Reason: foreign}},
			wantDisk: map[string]string{"a.md": "file:mine"},
		},
		{
			name:        "output no longer desired is deleted when untouched",
			first:       []generate.Output{file("a.md", "one"), file("b.md", "two")},
			outputs:     []generate.Output{file("b.md", "two")},
			want:        []generate.Action{{Path: "a.md", Op: generate.OpDelete}, {Path: "b.md", Op: generate.OpUnchanged}},
			wantDisk:    map[string]string{"a.md": "absent", "b.md": "file:two"},
			wantTracked: []string{"b.md"},
		},
		{
			name:     "output no longer desired but edited is kept and dropped from the manifest",
			first:    []generate.Output{file("a.md", "one")},
			change:   func(t *testing.T, root string) { write(t, root, "a.md", "mine") },
			want:     []generate.Action{{Path: "a.md", Op: generate.OpConflict, Reason: orphaned}},
			wantDisk: map[string]string{"a.md": "file:mine"},
		},
		{
			name:     "output no longer desired and already gone is dropped from the manifest",
			first:    []generate.Output{file("a.md", "one")},
			change:   func(t *testing.T, root string) { remove(t, root, "a.md") },
			wantDisk: map[string]string{"a.md": "absent"},
		},
		{
			name:        "symlink is created",
			outputs:     []generate.Output{generate.Symlink(".claude/skills", "../.agents/skills")},
			want:        []generate.Action{{Path: ".claude/skills", Op: generate.OpCreate}},
			wantDisk:    map[string]string{".claude/skills": "symlink:../.agents/skills"},
			wantTracked: []string{".claude/skills"},
		},
		{
			name:        "own symlink with a different desired target is updated",
			first:       []generate.Output{generate.Symlink("skills", "old")},
			outputs:     []generate.Output{generate.Symlink("skills", "new")},
			want:        []generate.Action{{Path: "skills", Op: generate.OpUpdate}},
			wantDisk:    map[string]string{"skills": "symlink:new"},
			wantTracked: []string{"skills"},
		},
		{
			name:        "foreign symlink with the desired target is adopted",
			change:      func(t *testing.T, root string) { link(t, root, "skills", "target") },
			outputs:     []generate.Output{generate.Symlink("skills", "target")},
			want:        []generate.Action{{Path: "skills", Op: generate.OpAdopt}},
			wantDisk:    map[string]string{"skills": "symlink:target"},
			wantTracked: []string{"skills"},
		},
		{
			name:     "real folder at a symlink path is a conflict and is not touched",
			change:   func(t *testing.T, root string) { write(t, root, "skills/mine.md", "mine") },
			outputs:  []generate.Output{generate.Symlink("skills", "target")},
			want:     []generate.Action{{Path: "skills", Op: generate.OpConflict, Reason: foreign}},
			wantDisk: map[string]string{"skills": "dir", "skills/mine.md": "file:mine"},
		},
		{
			name:        "own symlink replaced by a real folder is a conflict",
			first:       []generate.Output{generate.Symlink("skills", "target")},
			change:      func(t *testing.T, root string) { remove(t, root, "skills"); write(t, root, "skills/mine.md", "mine") },
			outputs:     []generate.Output{generate.Symlink("skills", "target")},
			want:        []generate.Action{{Path: "skills", Op: generate.OpConflict, Reason: edited}},
			wantDisk:    map[string]string{"skills": "dir", "skills/mine.md": "file:mine"},
			wantTracked: []string{"skills"},
		},
		{
			name:        "own file is replaced when the desired output becomes a symlink",
			first:       []generate.Output{file("skills", "one")},
			outputs:     []generate.Output{generate.Symlink("skills", "target")},
			want:        []generate.Action{{Path: "skills", Op: generate.OpUpdate}},
			wantDisk:    map[string]string{"skills": "symlink:target"},
			wantTracked: []string{"skills"},
		},
		{
			name:     "file where a parent folder is needed is a conflict",
			change:   func(t *testing.T, root string) { write(t, root, "a", "mine") },
			outputs:  []generate.Output{file("a/b.md", "one")},
			want:     []generate.Action{{Path: "a/b.md", Op: generate.OpConflict, Reason: "a parent path is not a folder"}},
			wantDisk: map[string]string{"a": "file:mine"},
		},
		{
			name:        "actions are ordered by path",
			outputs:     []generate.Output{file("c.md", "3"), file("a.md", "1"), file("b/x.md", "2")},
			want:        []generate.Action{{Path: "a.md", Op: generate.OpCreate}, {Path: "b/x.md", Op: generate.OpCreate}, {Path: "c.md", Op: generate.OpCreate}},
			wantDisk:    map[string]string{"a.md": "file:1", "b/x.md": "file:2", "c.md": "file:3"},
			wantTracked: []string{"a.md", "b/x.md", "c.md"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			if tt.first != nil {
				mustSync(t, root, tt.first)
			}
			if tt.change != nil {
				tt.change(t, root)
			}

			got := mustSync(t, root, tt.outputs)

			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("actions = %+v, want %+v", got, tt.want)
			}
			for path, want := range tt.wantDisk {
				if got := disk(t, root, path); got != want {
					t.Errorf("disk %s = %q, want %q", path, got, want)
				}
			}
			if got := tracked(t, root); !slices.Equal(got, tt.wantTracked) {
				t.Errorf("manifest paths = %v, want %v", got, tt.wantTracked)
			}
		})
	}
}

func TestSyncAppliesFilePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not keep permission bits")
	}
	root := t.TempDir()

	mustSync(t, root, []generate.Output{generate.File("run.sh", []byte("#!/bin/sh\n"), 0o755)})

	info, err := os.Stat(filepath.Join(root, "run.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o755 {
		t.Errorf("permissions = %o, want 755", got)
	}
}

func TestSyncIsIdempotent(t *testing.T) {
	root := t.TempDir()
	outputs := []generate.Output{file("a/one.md", "one"), generate.Symlink("skills", "a")}
	mustSync(t, root, outputs)
	manifest := filepath.Join(root, filepath.FromSlash(manifestPath))
	paths := []string{manifest, filepath.Join(root, "a", "one.md"), filepath.Join(root, "skills")}
	before := map[string]fs.FileInfo{}
	for _, path := range paths {
		info, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		before[path] = info
	}
	manifestBefore, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}

	got := mustSync(t, root, outputs)

	want := []generate.Action{{Path: "a/one.md", Op: generate.OpUnchanged}, {Path: "skills", Op: generate.OpUnchanged}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("actions = %+v, want %+v", got, want)
	}
	manifestAfter, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if string(manifestAfter) != string(manifestBefore) {
		t.Errorf("manifest changed:\n%s\nwas:\n%s", manifestAfter, manifestBefore)
	}
	for _, path := range paths {
		info, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		// A rewrite replaces the file, so the same file proves there was none.
		if !os.SameFile(before[path], info) || !info.ModTime().Equal(before[path].ModTime()) {
			t.Errorf("%s was rewritten", path)
		}
	}
}

func TestSyncManifestIsStable(t *testing.T) {
	root := t.TempDir()

	mustSync(t, root, []generate.Output{file("b.md", "two"), generate.Symlink("a", "b.md")})

	got, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(manifestPath)))
	if err != nil {
		t.Fatal(err)
	}
	want := `{
  "version": 2,
  "outputs": {
    "a": {
      "kind": "symlink",
      "hash": "sha256:11dd481a3da4aeae885606cdbde0921c891443bd4edb5adaac199a5d0262ad6a"
    },
    "b.md": {
      "kind": "file",
      "hash": "sha256:3fc4ccfe745870e2c0d99f71f30ff0656c8dedd41cc1d7d3d376b0dbe685e2f3"
    }
  }
}
`
	if string(got) != want {
		t.Errorf("manifest =\n%s\nwant:\n%s", got, want)
	}
}

func TestSyncDryRunChangesNothing(t *testing.T) {
	root := t.TempDir()
	mustSync(t, root, []generate.Output{file("update.md", "one"), file("delete.md", "one")})
	write(t, root, "adopt.md", "one")
	outputs := []generate.Output{file("update.md", "two"), file("create/new.md", "one"), file("adopt.md", "one"), generate.Symlink("link", "create")}
	before := snapshot(t, root)

	got, err := generate.Sync(root, outputs, claimAll, true)
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}

	if after := snapshot(t, root); !reflect.DeepEqual(after, before) {
		t.Errorf("disk changed: %v, was %v", after, before)
	}
	want := []generate.Action{
		{Path: "adopt.md", Op: generate.OpAdopt},
		{Path: "create/new.md", Op: generate.OpCreate},
		{Path: "delete.md", Op: generate.OpDelete},
		{Path: "link", Op: generate.OpCreate},
		{Path: "update.md", Op: generate.OpUpdate},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("actions = %+v, want %+v", got, want)
	}
	if applied := mustSync(t, root, outputs); !reflect.DeepEqual(applied, want) {
		t.Errorf("real run actions = %+v, want the dry run's %+v", applied, want)
	}
}

func TestSyncDryRunWithoutManifestCreatesNone(t *testing.T) {
	root := t.TempDir()

	if _, err := generate.Sync(root, []generate.Output{file("a.md", "one")}, claimAll, true); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	if got := snapshot(t, root); !reflect.DeepEqual(got, map[string]string{".": "dir"}) {
		t.Errorf("disk = %v, want an empty project", got)
	}
}

func TestSyncWithNothingToTrackWritesNoManifest(t *testing.T) {
	root := t.TempDir()

	if got := mustSync(t, root, nil); len(got) != 0 {
		t.Errorf("actions = %+v, want none", got)
	}

	if got := disk(t, root, manifestPath); got != "absent" {
		t.Errorf("manifest = %q, want absent", got)
	}
}

func TestSyncRejectsUnsafePaths(t *testing.T) {
	abs := "/etc/cooktuff-test"
	if runtime.GOOS == "windows" {
		abs = `C:\cooktuff-test`
	}

	tests := []struct {
		name string
		// prepare may place symlinks in root that point at outside.
		prepare func(t *testing.T, root, outside string)
		output  generate.Output
	}{
		{name: "absolute path", output: file(abs, "x")},
		{name: "parent folder", output: file("../escape.md", "x")},
		{name: "parent folder after cleaning", output: file("a/../../escape.md", "x")},
		{name: "empty path", output: file("", "x")},
		{name: "project root", output: file(".", "x")},
		{name: "symlink path that escapes", output: generate.Symlink("../escape", "x")},
		{name: "the manifest itself", output: file(manifestPath, "x")},
		{name: "the manifest in another letter case", output: file(".cooktuff/Manifest.json", "x")},
		{name: "another file in the cooktuff folder", output: file(".cooktuff/notes.md", "x")},
		{name: "the cooktuff folder in another letter case", output: file(".Cooktuff/notes.md", "x")},
		{name: "the cooktuff folder itself", output: generate.Symlink(".cooktuff", "elsewhere")},
		{
			name: "symlinked parent folder that leaves the project",
			prepare: func(t *testing.T, root, outside string) {
				link(t, root, "out", outside)
			},
			output: file("out/escape.md", "x"),
		},
		{
			name: "symlinked parent folder with missing folders below it",
			prepare: func(t *testing.T, root, outside string) {
				link(t, root, "out", outside)
			},
			output: file("out/deep/er/escape.md", "x"),
		},
		{
			name: "relative symlinked parent folder that leaves the project",
			prepare: func(t *testing.T, root, _ string) {
				link(t, root, "a/out", "../../outside")
			},
			output: file("a/out/escape.md", "x"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			base := t.TempDir()
			root := filepath.Join(base, "project")
			outside := filepath.Join(base, "outside")
			for _, dir := range []string{root, outside} {
				if err := os.Mkdir(dir, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if tt.prepare != nil {
				tt.prepare(t, root, outside)
			}
			before := snapshot(t, base)

			// The safe output sorts first, so a write before validation would show.
			actions, err := generate.Sync(root, []generate.Output{file("a-safe.md", "x"), tt.output}, claimAll, false)

			if err == nil {
				t.Fatalf("Sync succeeded with actions %+v, want an error", actions)
			}
			if after := snapshot(t, base); !reflect.DeepEqual(after, before) {
				t.Errorf("disk changed: %v, was %v", after, before)
			}
		})
	}
}

func TestSyncDoesNotWriteThroughSymlinkedParent(t *testing.T) {
	const reason = "a parent path is a symlink"

	tests := []struct {
		name   string
		output generate.Output
	}{
		{name: "file that exists behind the link", output: file("alias/mine.md", "GEN")},
		{name: "file that is absent behind the link", output: file("alias/new.md", "GEN")},
		{name: "file in a missing folder behind the link", output: file("alias/deep/new.md", "GEN")},
		{name: "symlink behind the link", output: generate.Symlink("alias/link", "mine.md")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			write(t, root, "real/mine.md", "USER")
			link(t, root, "alias", "real")
			before := snapshot(t, root)
			want := []generate.Action{{Path: tt.output.Path, Op: generate.OpConflict, Reason: reason}}

			for _, dryRun := range []bool{true, false} {
				got, err := generate.Sync(root, []generate.Output{tt.output}, claimAll, dryRun)
				if err != nil {
					t.Fatalf("Sync(dryRun=%v): %v", dryRun, err)
				}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("dryRun=%v: actions = %+v, want %+v", dryRun, got, want)
				}
			}

			if after := snapshot(t, root); !reflect.DeepEqual(after, before) {
				t.Errorf("disk changed: %v, was %v", after, before)
			}
		})
	}
}

func TestSyncRejectsOutputInsideAnotherOutput(t *testing.T) {
	tests := []struct {
		name string
		// first is synced before the case to record ownership.
		first   []generate.Output
		outputs []generate.Output
		// wantInError lists both paths the message must name.
		wantInError []string
	}{
		{
			name:        "file inside a new symlink whose target holds a user file",
			outputs:     []generate.Output{generate.Symlink("skills", "mine"), file("skills/notes.md", "GEN")},
			wantInError: []string{`"skills/notes.md"`, `"skills"`},
		},
		{
			name:        "file inside a symlink to the project root",
			outputs:     []generate.Output{generate.Symlink("a", "."), file("a/notes.md", "GEN")},
			wantInError: []string{`"a/notes.md"`, `"a"`},
		},
		{
			name:        "file inside a tracked symlink that gets a new target",
			first:       []generate.Output{generate.Symlink("skills", "gone")},
			outputs:     []generate.Output{generate.Symlink("skills", "mine"), file("skills/notes.md", "GEN")},
			wantInError: []string{`"skills/notes.md"`, `"skills"`},
		},
		{
			name:        "file deep inside a symlink",
			outputs:     []generate.Output{file("skills/deep/er/notes.md", "GEN"), generate.Symlink("skills", "mine")},
			wantInError: []string{`"skills/deep/er/notes.md"`, `"skills"`},
		},
		{
			name:        "file inside a symlink named in another letter case",
			outputs:     []generate.Output{generate.Symlink("Skills", "mine"), file("skills/notes.md", "GEN")},
			wantInError: []string{`"skills/notes.md"`, `"Skills"`},
		},
		{
			name:        "file inside a file",
			outputs:     []generate.Output{file("a", "GEN"), file("a/notes.md", "GEN")},
			wantInError: []string{`"a/notes.md"`, `"a"`},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			write(t, root, "mine/notes.md", "USER")
			write(t, root, "notes.md", "USER")
			if tt.first != nil {
				mustSync(t, root, tt.first)
			}
			before := snapshot(t, root)

			for _, dryRun := range []bool{true, false} {
				actions, err := generate.Sync(root, tt.outputs, claimAll, dryRun)
				if err == nil {
					t.Fatalf("Sync(dryRun=%v) succeeded with actions %+v, want an error", dryRun, actions)
				}
				for _, want := range tt.wantInError {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("dryRun=%v: error = %q, want it to name %s", dryRun, err, want)
					}
				}
			}

			if after := snapshot(t, root); !reflect.DeepEqual(after, before) {
				t.Errorf("disk changed: %v, was %v", after, before)
			}
		})
	}
}

// entryExists reports whether the folder that holds path lists its last
// element with exactly that spelling. A plain stat cannot tell, because it
// ignores letter case on some filesystems.
func entryExists(t *testing.T, root, path string) bool {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(path))
	entries, err := os.ReadDir(filepath.Dir(full))
	if err != nil {
		t.Fatal(err)
	}
	return slices.ContainsFunc(entries, func(e fs.DirEntry) bool { return e.Name() == filepath.Base(full) })
}

func TestSyncConvergesInOneRun(t *testing.T) {
	tests := []struct {
		name string
		// prepare runs before the first sync.
		prepare func(t *testing.T, root string)
		first   []generate.Output
		outputs []generate.Output
		want    []generate.Action
		// wantDisk lists every desired output and anything that must survive.
		wantDisk map[string]string
	}{
		{
			name:     "file renamed to upper case only",
			first:    []generate.Output{file("a.md", "x")},
			outputs:  []generate.Output{file("A.md", "x")},
			want:     []generate.Action{{Path: "A.md", Op: generate.OpCreate}, {Path: "a.md", Op: generate.OpDelete}},
			wantDisk: map[string]string{"A.md": "file:x"},
		},
		{
			name:     "file renamed to lower case only",
			first:    []generate.Output{file("A.md", "x")},
			outputs:  []generate.Output{file("a.md", "x")},
			want:     []generate.Action{{Path: "A.md", Op: generate.OpDelete}, {Path: "a.md", Op: generate.OpCreate}},
			wantDisk: map[string]string{"a.md": "file:x"},
		},
		{
			name:     "tracked symlink replaced by a folder whose file already matches behind the link",
			prepare:  func(t *testing.T, root string) { write(t, root, "real/a.md", "x") },
			first:    []generate.Output{generate.Symlink("link", "real")},
			outputs:  []generate.Output{file("link/a.md", "x")},
			want:     []generate.Action{{Path: "link", Op: generate.OpDelete}, {Path: "link/a.md", Op: generate.OpCreate}},
			wantDisk: map[string]string{"link": "dir", "link/a.md": "file:x", "real/a.md": "file:x"},
		},
		{
			name:     "tracked file replaced by a folder with a file in it",
			first:    []generate.Output{file("a", "x")},
			outputs:  []generate.Output{file("a/b", "y")},
			want:     []generate.Action{{Path: "a", Op: generate.OpDelete}, {Path: "a/b", Op: generate.OpCreate}},
			wantDisk: map[string]string{"a": "dir", "a/b": "file:y"},
		},
		{
			name:     "tracked file replaced by a deeper folder",
			first:    []generate.Output{file("a", "x")},
			outputs:  []generate.Output{generate.Symlink("a/b/c", "target")},
			want:     []generate.Action{{Path: "a", Op: generate.OpDelete}, {Path: "a/b/c", Op: generate.OpCreate}},
			wantDisk: map[string]string{"a/b/c": "symlink:target"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			if tt.prepare != nil {
				tt.prepare(t, root)
			}
			mustSync(t, root, tt.first)

			predicted, err := generate.Sync(root, tt.outputs, claimAll, true)
			if err != nil {
				t.Fatalf("dry run: %v", err)
			}
			got := mustSync(t, root, tt.outputs)

			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("actions = %+v, want %+v", got, tt.want)
			}
			if !reflect.DeepEqual(predicted, got) {
				t.Errorf("dry run predicted %+v, the real run did %+v", predicted, got)
			}
			for path, want := range tt.wantDisk {
				if got := disk(t, root, path); got != want {
					t.Errorf("disk %s = %q, want %q", path, got, want)
				}
			}
			var unchanged []generate.Action
			var paths []string
			for _, out := range tt.outputs {
				if !entryExists(t, root, out.Path) {
					t.Errorf("%s is missing after a sync without conflict", out.Path)
				}
				unchanged = append(unchanged, generate.Action{Path: out.Path, Op: generate.OpUnchanged})
				paths = append(paths, out.Path)
			}
			if got := tracked(t, root); !slices.Equal(got, paths) {
				t.Errorf("manifest paths = %v, want %v", got, paths)
			}
			manifest := disk(t, root, manifestPath)

			again := mustSync(t, root, tt.outputs)

			if !reflect.DeepEqual(again, unchanged) {
				t.Errorf("second run actions = %+v, want %+v", again, unchanged)
			}
			if got := disk(t, root, manifestPath); got != manifest {
				t.Errorf("second run changed the manifest: %s, was %s", got, manifest)
			}
		})
	}
}

func TestSyncRejectsDuplicatePaths(t *testing.T) {
	tests := []struct {
		name        string
		outputs     []generate.Output
		wantInError []string
	}{
		{
			name:        "same path written two ways",
			outputs:     []generate.Output{file("a.md", "one"), file("./a.md", "two")},
			wantInError: []string{`"a.md"`},
		},
		{
			name:        "paths that differ only by letter case",
			outputs:     []generate.Output{file("A.md", "one"), file("a.md", "two")},
			wantInError: []string{`"A.md"`, `"a.md"`},
		},
		{
			name:        "nested paths that differ only by letter case",
			outputs:     []generate.Output{file("docs/Guide.md", "one"), generate.Symlink("Docs/guide.md", "x")},
			wantInError: []string{`"docs/Guide.md"`, `"Docs/guide.md"`},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()

			for _, dryRun := range []bool{true, false} {
				actions, err := generate.Sync(root, tt.outputs, claimAll, dryRun)
				if err == nil {
					t.Fatalf("Sync(dryRun=%v) succeeded with actions %+v, want an error", dryRun, actions)
				}
				for _, want := range tt.wantInError {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("dryRun=%v: error = %q, want it to name %s", dryRun, err, want)
					}
				}
			}

			if got := snapshot(t, root); !reflect.DeepEqual(got, map[string]string{".": "dir"}) {
				t.Errorf("disk = %v, want an empty project", got)
			}
		})
	}
}

func TestSyncFailsOnBadManifest(t *testing.T) {
	// sha256 of "x", so a manifest entry can claim a file that holds "x".
	const hashX = "sha256:2d711642b726b04401627ca9fbac32f5c8530fb1903cc4db02258717921a4881"

	tests := []struct {
		name     string
		manifest string
	}{
		{name: "not JSON", manifest: "not json"},
		{name: "truncated", manifest: `{"version": 1, "outputs": {"a.md": {"kind": "file"`},
		{name: "unsupported version", manifest: `{"version": 3, "outputs": {}}`},
		{name: "missing version", manifest: `{"outputs": {}}`},
		{name: "unknown kind", manifest: `{"version": 1, "outputs": {"a.md": {"kind": "folder", "hash": "` + hashX + `"}}}`},
		{name: "path outside the project", manifest: `{"version": 1, "outputs": {"../outside/victim.md": {"kind": "file", "hash": "` + hashX + `"}}}`},
		{name: "absolute path", manifest: `{"version": 1, "outputs": {"/outside/victim.md": {"kind": "file", "hash": "` + hashX + `"}}}`},
		{name: "paths that differ only by letter case", manifest: `{"version": 1, "outputs": {"a.md": {"kind": "file", "hash": "` + hashX + `"}, "A.md": {"kind": "file", "hash": "` + hashX + `"}}}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			base := t.TempDir()
			root := filepath.Join(base, "project")
			write(t, root, manifestPath, tt.manifest)
			write(t, base, "outside/victim.md", "x")
			before := snapshot(t, base)

			_, err := generate.Sync(root, []generate.Output{file("a.md", "one")}, claimAll, false)

			if err == nil || !strings.Contains(err.Error(), "manifest "+manifestPath) {
				t.Errorf("error = %v, want one that names the manifest", err)
			}
			if after := snapshot(t, base); !reflect.DeepEqual(after, before) {
				t.Errorf("disk changed: %v, was %v", after, before)
			}
		})
	}
}

func TestSyncDoesNotDeleteThroughEscapingSymlink(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "project")
	outside := filepath.Join(base, "outside")
	mustMkdir(t, root)
	mustMkdir(t, outside)
	mustMkdir(t, filepath.Join(root, "out"))
	mustSync(t, root, []generate.Output{file("out/a.md", "one")})
	// The folder is swapped for a symlink to a folder that holds the same file.
	if err := os.Rename(filepath.Join(root, "out", "a.md"), filepath.Join(outside, "a.md")); err != nil {
		t.Fatal(err)
	}
	remove(t, root, "out")
	link(t, root, "out", outside)

	_, err := generate.Sync(root, nil, claimAll, false)

	if err == nil {
		t.Error("Sync succeeded, want an error")
	}
	if got := disk(t, outside, "a.md"); got != "file:one" {
		t.Errorf("outside file = %q, want it untouched", got)
	}
}

func mustMkdir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
}

type fakeAdapter struct{ name string }

func (f fakeAdapter) Name() string { return f.name }

func (f fakeAdapter) Outputs(config.Config, string) ([]generate.Output, error) {
	return nil, nil
}

func (f fakeAdapter) Claims(item generate.Item) bool { return item.Path == f.name }

func TestRegistry(t *testing.T) {
	if _, ok := generate.Lookup(config.HarnessCodex); ok {
		t.Fatal("codex adapter registered before the test")
	}

	unregister := generate.Register(fakeAdapter{name: config.HarnessCodex})

	got, ok := generate.Lookup(config.HarnessCodex)
	if !ok || got.Name() != config.HarnessCodex {
		t.Errorf("Lookup = %v, %v; want the registered adapter", got, ok)
	}
	if _, ok := generate.Lookup(config.HarnessClaudeCode); ok {
		t.Error("Lookup found an adapter that was not registered")
	}
	unregister()
	if _, ok := generate.Lookup(config.HarnessCodex); ok {
		t.Error("adapter still registered after unregister")
	}
}
