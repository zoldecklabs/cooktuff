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

	desired := map[string]Output{}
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
		desired[clean] = out
	}

	owned, manifestBytes, err := loadManifest(r)
	if err != nil {
		return nil, err
	}

	paths := slices.Collect(maps.Keys(desired))
	for p := range owned {
		if _, ok := desired[p]; !ok {
			paths = append(paths, p)
		}
	}
	slices.Sort(paths)

	next := maps.Clone(owned)
	var actions []Action
	for _, p := range paths {
		onDisk, err := inspect(r, p)
		if err != nil {
			return nil, fmt.Errorf("output %q: %w", p, err)
		}
		out, wanted := desired[p]
		last, tracked := owned[p]
		ours := tracked && onDisk.exists && onDisk.record == last

		switch {
		case !wanted && ours:
			actions = append(actions, Action{Path: p, Op: OpDelete})
		case !wanted:
			delete(next, p)
			if onDisk.exists {
				actions = append(actions, Action{Path: p, Op: OpConflict, Reason: reasonOrphaned})
			}
		case onDisk.blocked:
			actions = append(actions, Action{Path: p, Op: OpConflict, Reason: reasonBlocked})
		case !onDisk.exists:
			actions = append(actions, Action{Path: p, Op: OpCreate})
		case onDisk.record == recordOf(out) && ours:
			actions = append(actions, Action{Path: p, Op: OpUnchanged})
		case onDisk.record == recordOf(out):
			actions = append(actions, Action{Path: p, Op: OpAdopt})
		case ours:
			actions = append(actions, Action{Path: p, Op: OpUpdate})
		case tracked:
			actions = append(actions, Action{Path: p, Op: OpConflict, Reason: reasonEdited})
		default:
			actions = append(actions, Action{Path: p, Op: OpConflict, Reason: reasonForeign})
		}
	}
	if dryRun {
		return actions, nil
	}

	// The manifest is saved even when an action fails, so it always matches
	// what was really written.
	var applyErr error
	for _, a := range actions {
		out := desired[a.Path]
		switch a.Op {
		case OpCreate, OpUpdate:
			applyErr = write(r, a.Path, out)
		case OpDelete:
			applyErr = r.Remove(filepath.FromSlash(a.Path))
		}
		if applyErr != nil {
			applyErr = fmt.Errorf("%s %s: %w", a.Op, a.Path, applyErr)
			break
		}
		switch a.Op {
		case OpCreate, OpUpdate, OpAdopt:
			next[a.Path] = recordOf(out)
		case OpDelete:
			delete(next, a.Path)
		}
	}
	if err := saveManifest(r, next, manifestBytes); err != nil {
		return nil, errors.Join(applyErr, err)
	}
	if applyErr != nil {
		return nil, applyErr
	}
	return actions, nil
}

// cleanPath returns the normal form of a project-relative path, or an error
// when the path could name something outside the project.
func cleanPath(p string) (string, error) {
	clean := path.Clean(filepath.ToSlash(p))
	if p == "" || clean == "." || !filepath.IsLocal(filepath.FromSlash(clean)) {
		return "", errors.New("path must be relative and inside the project")
	}
	if clean == manifestPath {
		return "", errors.New("path is reserved for the manifest")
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
	// record is zero for anything that is not a regular file or a symlink,
	// so it never equals a manifest or desired record.
	record record
}

func inspect(r *os.Root, p string) (diskState, error) {
	name := filepath.FromSlash(p)
	info, err := r.Lstat(name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return diskState{}, nil
	case errors.Is(err, syscall.ENOTDIR):
		return diskState{blocked: true}, nil
	case err != nil:
		return diskState{}, err
	}

	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		target, err := r.Readlink(name)
		if err != nil {
			return diskState{}, err
		}
		return diskState{exists: true, record: record{Kind: KindSymlink, Hash: hash([]byte(target))}}, nil
	case info.Mode().IsRegular():
		content, err := r.ReadFile(name)
		if err != nil {
			return diskState{}, err
		}
		return diskState{exists: true, record: record{Kind: KindFile, Hash: hash(content)}}, nil
	}
	return diskState{exists: true}, nil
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
