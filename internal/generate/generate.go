// Package generate writes the files that coding-agent harnesses read and
// tracks which of them cooktuff owns.
package generate

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/zoldecklabs/cooktuff/internal/config"
)

// Kind tells a file output from a symlink output.
type Kind string

// Output kinds.
const (
	KindFile    Kind = "file"
	KindSymlink Kind = "symlink"
)

// Output is one file or symlink a harness reads. Build it with File or
// Symlink.
type Output struct {
	// Path is relative to the project root and uses forward slashes.
	Path string
	Kind Kind
	// Content and Mode apply to a file.
	Content []byte
	Mode    fs.FileMode
	// Target applies to a symlink and is stored as given.
	Target string
}

// File returns a file output.
func File(path string, content []byte, mode fs.FileMode) Output {
	return Output{Path: path, Kind: KindFile, Content: content, Mode: mode}
}

// Symlink returns a symlink output.
func Symlink(path, target string) Output {
	return Output{Path: path, Kind: KindSymlink, Target: target}
}

// Adapter decides what one harness needs on disk.
type Adapter interface {
	// Name is the harness id used in the config, for example "claude-code".
	Name() string
	// Outputs returns the outputs the harness needs for cfg in the project
	// at root. It must not write anything.
	Outputs(cfg config.Config, root string) ([]Output, error)
}

var registry = map[string]Adapter{}

// Register makes an adapter available under its name and returns a function
// that removes it. It is not safe for concurrent use.
func Register(a Adapter) (unregister func()) {
	registry[a.Name()] = a
	return func() { delete(registry, a.Name()) }
}

// Lookup returns the adapter registered for a harness id.
func Lookup(name string) (Adapter, bool) {
	a, ok := registry[name]
	return a, ok
}

// Op is what Sync does, or would do, with one path.
type Op string

// Operations.
const (
	OpCreate    Op = "create"
	OpUpdate    Op = "update"
	OpUnchanged Op = "unchanged"
	OpAdopt     Op = "adopt"
	OpDelete    Op = "delete"
	OpConflict  Op = "conflict"
)

// Action is the outcome for one path.
type Action struct {
	Path string
	Op   Op
	// Reason says why Op is OpConflict.
	Reason string
}

const (
	reasonForeign  = "exists and was not created by cooktuff"
	reasonEdited   = "changed since the last sync"
	reasonOrphaned = "changed since the last sync; left in place and no longer tracked"
	reasonBlocked  = "a parent path is not a folder"
	reasonLinked   = "a parent path is a symlink"
)

// Sync makes the project at root hold the desired outputs and returns one
// action per path, ordered by path. It never overwrites or deletes a path it
// did not write itself, or one that changed since it wrote it; those are
// reported as conflicts. With dryRun it reports the same actions and writes
// nothing.
//
// Every path is checked before the first write, so an unsafe output or a
// corrupt manifest fails the call with the disk untouched.
func Sync(root string, outputs []Output, dryRun bool) ([]Action, error) {
	// os.Root refuses any path that leaves the project, also through a
	// symlink in a parent folder, so every read and write goes through it.
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, fmt.Errorf("open project folder: %w", err)
	}
	defer r.Close() //nolint:errcheck // nothing is buffered in a root

	desired, err := index(outputs)
	if err != nil {
		return nil, err
	}
	owned, manifestBytes, err := loadManifest(r)
	if err != nil {
		return nil, err
	}

	// Removals are decided first and applied first. Every other path is then
	// judged against the disk as the removals leave it, so a run does not act
	// on a state it is about to change, and the dry run predicts the real run.
	next := maps.Clone(owned)
	var actions []Action
	var removed []fs.FileInfo
	for _, p := range slices.Sorted(maps.Keys(owned)) {
		if _, wanted := desired[p]; wanted {
			continue
		}
		onDisk, err := inspect(r, p, nil)
		if err != nil {
			return nil, fmt.Errorf("output %q: %w", p, err)
		}
		switch {
		case onDisk.exists && onDisk.record == owned[p]:
			actions = append(actions, Action{Path: p, Op: OpDelete})
			removed = append(removed, onDisk.info)
		case onDisk.exists:
			delete(next, p)
			actions = append(actions, Action{Path: p, Op: OpConflict, Reason: reasonOrphaned})
		default:
			delete(next, p)
		}
	}

	for p, out := range desired {
		onDisk, err := inspect(r, p, removed)
		if err != nil {
			return nil, fmt.Errorf("output %q: %w", p, err)
		}
		last, tracked := owned[p]
		ours := tracked && onDisk.exists && onDisk.record == last

		a := Action{Path: p}
		switch {
		case onDisk.linked:
			a.Op, a.Reason = OpConflict, reasonLinked
		case onDisk.blocked:
			a.Op, a.Reason = OpConflict, reasonBlocked
		case !onDisk.exists:
			a.Op = OpCreate
		case onDisk.record == recordOf(out) && ours:
			a.Op = OpUnchanged
		case onDisk.record == recordOf(out):
			a.Op = OpAdopt
		case ours:
			a.Op = OpUpdate
		case tracked:
			a.Op, a.Reason = OpConflict, reasonEdited
		default:
			a.Op, a.Reason = OpConflict, reasonForeign
		}
		actions = append(actions, a)
	}
	slices.SortFunc(actions, func(a, b Action) int { return strings.Compare(a.Path, b.Path) })
	if dryRun {
		return actions, nil
	}

	// The manifest is saved even when an action fails, so it always matches
	// what was really written.
	applyErr := apply(r, actions, desired, next)
	if err := saveManifest(r, next, manifestBytes); err != nil {
		return nil, errors.Join(applyErr, err)
	}
	if applyErr != nil {
		return nil, applyErr
	}
	return actions, nil
}

// apply carries out the actions, removals first, and records each one in
// tracked as soon as it is done.
func apply(r *os.Root, actions []Action, desired map[string]Output, tracked map[string]record) error {
	for _, a := range actions {
		if a.Op != OpDelete {
			continue
		}
		if err := r.Remove(filepath.FromSlash(a.Path)); err != nil {
			return fmt.Errorf("%s %s: %w", a.Op, a.Path, err)
		}
		delete(tracked, a.Path)
	}
	for _, a := range actions {
		out := desired[a.Path]
		switch a.Op {
		case OpCreate, OpUpdate:
			if err := write(r, a.Path, out); err != nil {
				return fmt.Errorf("%s %s: %w", a.Op, a.Path, err)
			}
			tracked[a.Path] = recordOf(out)
		case OpAdopt:
			tracked[a.Path] = recordOf(out)
		}
	}
	return nil
}

// index checks the outputs and returns them by clean path. It rejects a set
// in which two outputs could meet on disk, so that no output changes what
// another one finds:
//   - two paths that differ at most by letter case, which name one file on
//     macOS and Windows;
//   - a path inside another output. Inside a symlink it would be written
//     through the link, over a file the run never looked at.
func index(outputs []Output) (map[string]Output, error) {
	desired := map[string]Output{}
	// folded maps a path without regard to letter case to the path as given.
	folded := map[string]string{}
	for _, out := range outputs {
		clean, err := cleanPath(out.Path)
		if err != nil {
			return nil, fmt.Errorf("output %q: %w", out.Path, err)
		}
		if out.Kind != KindFile && out.Kind != KindSymlink {
			return nil, fmt.Errorf("output %q: unknown kind %q", out.Path, out.Kind)
		}
		if _, dup := desired[clean]; dup {
			return nil, fmt.Errorf("output %q is generated more than once", clean)
		}
		if other, dup := folded[fold(clean)]; dup {
			return nil, fmt.Errorf("outputs %q and %q differ only by letter case", other, clean)
		}
		desired[clean] = out
		folded[fold(clean)] = clean
	}
	for key, p := range folded {
		for parent := path.Dir(key); parent != "."; parent = path.Dir(parent) {
			if other, ok := folded[parent]; ok {
				return nil, fmt.Errorf("output %q lies inside output %q", p, other)
			}
		}
	}
	return desired, nil
}

// fold returns p in a form that is equal for paths that differ only by letter
// case.
func fold(p string) string {
	return strings.ToLower(p)
}

// cleanPath returns the normal form of a project-relative path, or an error
// when the path could name something outside the project.
func cleanPath(p string) (string, error) {
	clean := path.Clean(filepath.ToSlash(p))
	if p == "" || clean == "." || !filepath.IsLocal(filepath.FromSlash(clean)) {
		return "", errors.New("path must be relative and inside the project")
	}
	if first, _, _ := strings.Cut(fold(clean), "/"); first == ownDir {
		return "", errors.New("path is reserved for cooktuff")
	}
	return clean, nil
}

// record is what the manifest keeps for one path. Two equal records mean the
// same kind and the same content or symlink target.
type record struct {
	Kind Kind   `json:"kind"`
	Hash string `json:"hash"`
}

func recordOf(out Output) record {
	if out.Kind == KindSymlink {
		return record{Kind: KindSymlink, Hash: hash([]byte(out.Target))}
	}
	return record{Kind: KindFile, Hash: hash(out.Content)}
}

func hash(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

type diskState struct {
	exists bool
	// blocked means a parent of the path exists and is not a folder.
	blocked bool
	// linked means a parent of the path is a symlink.
	linked bool
	// record is zero for anything that is not a regular file or a symlink,
	// so it never equals a manifest or desired record.
	record record
	// info identifies what is at the path when it exists.
	info fs.FileInfo
}

// inspect reports what a run finds at p once it has removed the files in
// removed. It looks at every folder on the way and stops at the first one
// that is missing, removed, or not a real folder.
//
// Removed files are told apart by identity, not by name, because the
// filesystem decides whether "a.md" and "A.md" are one file.
func inspect(r *os.Root, p string, removed []fs.FileInfo) (diskState, error) {
	name := filepath.FromSlash(p)
	for end := 0; end < len(p); {
		if next := strings.IndexByte(p[end+1:], '/'); next >= 0 {
			end += 1 + next
		} else {
			end = len(p)
		}
		info, err := r.Lstat(name[:end])
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return diskState{}, nil
		case errors.Is(err, syscall.ENOTDIR):
			return diskState{blocked: true}, nil
		case err != nil:
			return diskState{}, err
		}
		if slices.ContainsFunc(removed, func(gone fs.FileInfo) bool { return os.SameFile(gone, info) }) {
			return diskState{}, nil
		}
		if end == len(p) {
			return inspectLast(r, name, info)
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			// Looking through the link makes the root refuse one that leaves
			// the project, which fails the run instead of reporting a conflict.
			if _, err := r.Lstat(name); err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
				return diskState{}, err
			}
			return diskState{linked: true}, nil
		}
		if !info.IsDir() {
			return diskState{blocked: true}, nil
		}
	}
	return diskState{}, nil
}

func inspectLast(r *os.Root, name string, info fs.FileInfo) (diskState, error) {
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		target, err := r.Readlink(name)
		if err != nil {
			return diskState{}, err
		}
		return diskState{exists: true, info: info, record: record{Kind: KindSymlink, Hash: hash([]byte(target))}}, nil
	case info.Mode().IsRegular():
		content, err := r.ReadFile(name)
		if err != nil {
			return diskState{}, err
		}
		return diskState{exists: true, info: info, record: record{Kind: KindFile, Hash: hash(content)}}, nil
	}
	return diskState{exists: true, info: info}, nil
}

// write puts out at p. It builds the output under a temporary name and renames
// it into place, so a failure never leaves a half-written output.
func write(r *os.Root, p string, out Output) error {
	if err := r.MkdirAll(filepath.FromSlash(path.Dir(p)), 0o755); err != nil {
		return err
	}
	// A random name cannot collide with a file the user owns.
	tmp := filepath.FromSlash(path.Join(path.Dir(p), "."+path.Base(p)+"."+rand.Text()+".tmp"))

	var err error
	if out.Kind == KindSymlink {
		err = r.Symlink(out.Target, tmp)
	} else {
		err = writeFile(r, tmp, out.Content, out.Mode)
	}
	if err == nil {
		err = r.Rename(tmp, filepath.FromSlash(p))
	}
	if err != nil {
		return errors.Join(err, removeTemp(r, tmp))
	}
	return nil
}

func writeFile(r *os.Root, name string, content []byte, mode fs.FileMode) error {
	f, err := r.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, err = f.Write(content)
	if err == nil {
		// The mode passed to OpenFile is cut down by the umask.
		err = f.Chmod(mode)
	}
	return errors.Join(err, f.Close())
}

func removeTemp(r *os.Root, name string) error {
	if err := r.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
