// Package generate writes the files that coding-agent harnesses read and
// tracks which of them cooktuff owns.
package generate

import (
	"cmp"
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

// Kind tells the outputs apart: a file, a symlink, or parts of a shared file.
type Kind string

// Output kinds.
const (
	KindFile    Kind = "file"
	KindSymlink Kind = "symlink"
)

// Output is one file or symlink a harness reads, or the parts cooktuff adds to
// a file it shares with the user. Build it with File, Symlink, or SharedJSON.
type Output struct {
	// Path is relative to the project root and uses forward slashes.
	Path string
	Kind Kind
	// Content and Mode apply to a file.
	Content []byte
	Mode    fs.FileMode
	// Target applies to a symlink and is stored as given.
	Target string
	// Parts applies to a shared JSON file.
	Parts []Part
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
	// Claims reports whether item, which is what is on disk now, is something
	// this adapter generates, with any config. Sync asks before it updates or
	// deletes anything: the manifest is a file in the repository, so what it
	// says cooktuff wrote is not proof. An adapter claims as little as it
	// can: the path and, where it has one, the content, such as the target of
	// a link or the value of a part.
	//
	// When a version of cooktuff changes what it generates at a path, Claims
	// must still recognize the older form. Otherwise sync treats the outputs
	// of the older version as the user's, and never updates or removes them.
	Claims(item Item) bool
}

// Item is something on disk that the manifest says cooktuff wrote and that no
// output wants any more.
type Item struct {
	// Path is relative to the project root and uses forward slashes.
	Path string
	// Kind is KindFile or KindSymlink for a whole path and KindSharedJSON for
	// a part of a shared file.
	Kind Kind
	// Target is the target of a symlink, with forward slashes.
	Target string
	// Keys, Element, and Value describe a part as Part does. Value is the
	// JSON text found in the file, without whitespace.
	Keys    []string
	Element bool
	Value   []byte
}

// Advisor is an Adapter that can say what the user may do about a conflict
// on one of its outputs.
type Advisor interface {
	// Advice returns a short hint for a conflict on path, or "" when path
	// is not an output of this adapter.
	Advice(path string) string
}

// registry holds the adapters of harnesses, and always those that take part
// in every sync. Both are keyed by name.
var (
	registry = map[string]Adapter{}
	always   = map[string]Adapter{}
)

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

// RegisterAlways makes an adapter take part in every sync, whatever harnesses
// the config enables, and returns a function that removes it. Its name is not
// a harness id, so Lookup does not find it. It is not safe for concurrent use.
func RegisterAlways(a Adapter) (unregister func()) {
	always[a.Name()] = a
	return func() { delete(always, a.Name()) }
}

// Always returns the adapters that take part in every sync, ordered by name.
func Always() []Adapter {
	list := make([]Adapter, 0, len(always))
	for _, name := range slices.Sorted(maps.Keys(always)) {
		list = append(list, always[name])
	}
	return list
}

// Claimed reports whether any registered adapter claims item. Adapters of
// harnesses that the config no longer enables are asked too, because their
// outputs are the ones to clean up.
func Claimed(item Item) bool {
	for _, adapters := range []map[string]Adapter{registry, always} {
		for _, a := range adapters {
			if a.Claims(item) {
				return true
			}
		}
	}
	return false
}

// Advice returns what a registered adapter says the user may do about a
// conflict on path, or "" when none has a hint.
func Advice(path string) string {
	for _, adapters := range []map[string]Adapter{registry, always} {
		for _, a := range adapters {
			advisor, ok := a.(Advisor)
			if !ok {
				continue
			}
			if advice := advisor.Advice(path); advice != "" {
				return advice
			}
		}
	}
	return ""
}

// Op is what Sync does, or would do, with one path or one part of a shared
// file.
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

// Action is the outcome for one path, or for one part of a shared file.
type Action struct {
	Path string
	// Part names a part of the shared file at Path as a JSON Pointer, for
	// example "/hooks/PreToolUse/-" for an element of that array. It is empty
	// for a whole path.
	Part string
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
	reasonExisted  = "existed before cooktuff; left in place and no longer tracked"
	reasonNoClaim  = "no adapter claims it; left in place and no longer tracked"
)

// Sync makes the project at root hold the desired outputs and returns one
// action per path, ordered by path. It never overwrites or deletes a path it
// did not write itself, or one that changed since it wrote it; those are
// reported as conflicts. With dryRun it reports the same actions and writes
// nothing.
//
// Changing what is on disk needs more than the manifest's word. Sync
// overwrites or deletes something only if it is as cooktuff wrote it and
// claims says an adapter generates what is there now. It deletes only what
// cooktuff created: what it adopted was there before and is never deleted.
// Otherwise it leaves it, stops tracking it, and reports a conflict. Creating
// and adopting change nothing that exists, so they need no claim. A nil
// claims claims nothing.
//
// In a shared JSON file the same holds per part: Sync adds, updates, and
// removes only the members and elements it wrote, and leaves the rest of the
// file to the user. It returns one action per part, and never deletes the
// file.
//
// Every path is checked before the first write, so an unsafe output or a
// corrupt manifest fails the call with the disk untouched.
func Sync(root string, outputs []Output, claims func(Item) bool, dryRun bool) ([]Action, error) {
	// os.Root refuses any path that leaves the project, also through a
	// symlink in a parent folder, so every read and write goes through it.
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, fmt.Errorf("open project folder: %w", err)
	}
	defer r.Close() //nolint:errcheck // nothing is buffered in a root

	desired, shared, err := index(outputs)
	if err != nil {
		return nil, err
	}
	owned, manifestBytes, err := loadManifest(r)
	if err != nil {
		return nil, err
	}
	next := ownership{outputs: maps.Clone(owned.outputs), shared: maps.Clone(owned.shared)}

	// Removals are decided first and applied first. Every other path is then
	// judged against the disk as the removals leave it, so a run does not act
	// on a state it is about to change, and the dry run predicts the real run.
	var whole []Action
	var removed []fs.FileInfo
	for _, p := range slices.Sorted(maps.Keys(owned.outputs)) {
		if _, wanted := desired[p]; wanted {
			continue
		}
		onDisk, err := inspect(r, p, nil)
		if err != nil {
			return nil, fmt.Errorf("output %q: %w", p, err)
		}
		switch {
		case onDisk.exists && onDisk.record == owned.outputs[p].record:
			item := Item{Path: p, Kind: onDisk.record.Kind, Target: onDisk.target}
			if reason := keepReason(owned.outputs[p].Adopted, claims, item); reason != "" {
				delete(next.outputs, p)
				whole = append(whole, Action{Path: p, Op: OpConflict, Reason: reason})
				continue
			}
			whole = append(whole, Action{Path: p, Op: OpDelete})
			removed = append(removed, onDisk.info)
		case onDisk.exists:
			delete(next.outputs, p)
			whole = append(whole, Action{Path: p, Op: OpConflict, Reason: reasonOrphaned})
		default:
			delete(next.outputs, p)
		}
	}

	for p, out := range desired {
		onDisk, err := inspect(r, p, removed)
		if err != nil {
			return nil, fmt.Errorf("output %q: %w", p, err)
		}
		last, tracked := owned.outputs[p]
		ours := tracked && onDisk.exists && onDisk.record == last.record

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
		case ours && !claimed(claims, Item{Path: p, Kind: onDisk.record.Kind, Target: onDisk.target}):
			// The manifest says cooktuff wrote what is there, and no adapter
			// generates it: it is the user's, and it is not overwritten.
			delete(next.outputs, p)
			a.Op, a.Reason = OpConflict, reasonNoClaim
		case ours:
			a.Op = OpUpdate
		case tracked:
			a.Op, a.Reason = OpConflict, reasonEdited
		default:
			a.Op, a.Reason = OpConflict, reasonForeign
		}
		whole = append(whole, a)
	}

	plans, err := planAllShared(r, desired, shared, next, claims, removed)
	if err != nil {
		return nil, err
	}
	actions := whole
	for _, plan := range plans {
		actions = append(actions, plan.actions...)
	}
	// The sort is stable, so the parts of one array keep the order in which
	// they were decided.
	slices.SortStableFunc(actions, func(a, b Action) int {
		return cmp.Or(strings.Compare(a.Path, b.Path), strings.Compare(a.Part, b.Part))
	})
	if dryRun {
		return actions, nil
	}

	// The manifest is saved even when an action fails, so it always matches
	// what was really written.
	applyErr := apply(r, whole, desired, plans, next)
	if err := saveManifest(r, next, manifestBytes); err != nil {
		return nil, errors.Join(applyErr, err)
	}
	if applyErr != nil {
		return nil, applyErr
	}
	return actions, nil
}

// planAllShared plans every shared file that has desired or tracked parts, in
// the order of their paths. It drops from next the tracked files that the
// shared-file logic no longer handles.
func planAllShared(r *os.Root, desired map[string]Output, shared map[string][]part, next ownership, claims func(Item) bool, removed []fs.FileInfo) ([]sharedPlan, error) {
	wholeFolded := map[string]bool{}
	for p := range desired {
		wholeFolded[fold(p)] = true
	}
	sharedFolded := map[string]string{}
	for p := range shared {
		sharedFolded[fold(p)] = p
	}

	tracked := maps.Clone(next.shared)
	// respelled are tracked files that are not the file of the new spelling.
	respelled := map[string]bool{}
	for _, p := range slices.Sorted(maps.Keys(tracked)) {
		if _, wanted := shared[p]; wanted {
			continue
		}
		if wholeFolded[fold(p)] {
			// The path is now a whole file or a symlink. That logic judges
			// the file as it is, so the parts in it are no longer removed.
			delete(tracked, p)
			delete(next.shared, p)
			continue
		}
		// A path whose letter case changed may still name the same file. Its
		// parts then move to the new spelling instead of being removed under
		// one name and adopted under the other.
		q, renamed := sharedFolded[fold(p)]
		if !renamed {
			continue
		}
		same, err := sameFile(r, p, q, removed)
		if err != nil {
			return nil, err
		}
		if same {
			// The manifest never holds two spellings, so q has no parts yet.
			tracked[q], next.shared[q] = tracked[p], tracked[p]
			delete(tracked, p)
			delete(next.shared, p)
		} else {
			respelled[p] = true
		}
	}

	paths := slices.Collect(maps.Keys(shared))
	for p := range tracked {
		if _, wanted := shared[p]; !wanted {
			paths = append(paths, p)
		}
	}
	slices.Sort(paths)
	var plans []sharedPlan
	for _, p := range paths {
		plan, err := planShared(r, p, shared[p], tracked[p], claims, removed)
		if err != nil {
			return nil, err
		}
		if respelled[p] {
			// Tracking stops even if the file could not be read, so the
			// manifest never holds two spellings of one path.
			plan.tracked = nil
		}
		plans = append(plans, plan)
	}
	return plans, nil
}

// sameFile reports whether p and q exist and are one file.
func sameFile(r *os.Root, p, q string, removed []fs.FileInfo) (bool, error) {
	a, err := locate(r, p, removed)
	if err != nil {
		return false, fmt.Errorf("output %q: %w", p, err)
	}
	b, err := locate(r, q, removed)
	if err != nil {
		return false, fmt.Errorf("output %q: %w", q, err)
	}
	return a.exists && b.exists && os.SameFile(a.info, b.info), nil
}

// keepReason says why a tracked item that is no longer desired, and is still
// as cooktuff wrote it, must stay on disk. It is empty when the item may be
// deleted.
func keepReason(adopted bool, claims func(Item) bool, item Item) string {
	switch {
	case adopted:
		return reasonExisted
	case !claimed(claims, item):
		return reasonNoClaim
	}
	return ""
}

// claimed reports whether claims says an adapter generates item. A nil claims
// claims nothing.
func claimed(claims func(Item) bool, item Item) bool {
	return claims != nil && claims(item)
}

// apply carries out the actions on whole paths and the plans for shared
// files, removals first, and records each one in tracked as soon as it is
// done.
func apply(r *os.Root, actions []Action, desired map[string]Output, plans []sharedPlan, next ownership) error {
	tracked := next.outputs
	for _, a := range actions {
		if a.Op != OpDelete {
			continue
		}
		if err := r.Remove(filepath.FromSlash(a.Path)); err != nil {
			return fmt.Errorf("%s %s: %w", a.Op, a.Path, err)
		}
		delete(tracked, a.Path)
	}
	for _, plan := range plans {
		if err := plan.apply(r); err != nil {
			return fmt.Errorf("update %s: %w", plan.path, err)
		}
		if len(plan.tracked) == 0 {
			delete(next.shared, plan.path)
		} else {
			next.shared[plan.path] = plan.tracked
		}
	}
	for _, a := range actions {
		out := desired[a.Path]
		switch a.Op {
		case OpCreate, OpUpdate:
			if err := write(r, a.Path, out); err != nil {
				return fmt.Errorf("%s %s: %w", a.Op, a.Path, err)
			}
			tracked[a.Path] = entry{record: recordOf(out)}
		case OpAdopt:
			tracked[a.Path] = entry{record: recordOf(out), Adopted: true}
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
func index(outputs []Output) (map[string]Output, map[string][]part, error) {
	desired := map[string]Output{}
	shared := map[string][]part{}
	// folded maps a path without regard to letter case to the path as given.
	folded := map[string]string{}
	for _, out := range outputs {
		clean, err := cleanPath(out.Path)
		if err != nil {
			return nil, nil, fmt.Errorf("output %q: %w", out.Path, err)
		}
		if out.Kind != KindFile && out.Kind != KindSymlink && out.Kind != KindSharedJSON {
			return nil, nil, fmt.Errorf("output %q: unknown kind %q", out.Path, out.Kind)
		}
		_, isWhole := desired[clean]
		parts, isShared := shared[clean]
		if isWhole || isShared && out.Kind != KindSharedJSON {
			return nil, nil, fmt.Errorf("output %q is generated more than once", clean)
		}
		if isShared || out.Kind == KindSharedJSON {
			// Several adapters may add parts to one shared file.
			for _, raw := range out.Parts {
				if parts, err = addPart(parts, raw); err != nil {
					return nil, nil, fmt.Errorf("output %q: %w", clean, err)
				}
			}
		}
		if isShared {
			shared[clean] = parts
			continue
		}
		if other, dup := folded[fold(clean)]; dup {
			return nil, nil, fmt.Errorf("outputs %q and %q differ only by letter case", other, clean)
		}
		if out.Kind == KindSharedJSON {
			shared[clean] = parts
		} else {
			desired[clean] = out
		}
		folded[fold(clean)] = clean
	}
	for key, p := range folded {
		for parent := path.Dir(key); parent != "."; parent = path.Dir(parent) {
			if other, ok := folded[parent]; ok {
				return nil, nil, fmt.Errorf("output %q lies inside output %q", p, other)
			}
		}
	}
	return desired, shared, nil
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
		return linkRecord(slashed(out.Target, filepath.Separator))
	}
	return record{Kind: KindFile, Hash: hash(out.Content)}
}

// linkRecord returns the record of a symlink whose target, in slashed form,
// is target.
func linkRecord(target string) record {
	return record{Kind: KindSymlink, Hash: hash([]byte(target))}
}

// slashed returns a symlink target with forward slashes, on a system whose
// path separator is separator. Windows hands back a target with backslashes
// whatever was written, and the manifest is shared between systems, so
// targets are compared and hashed in this one form. Where the separator is
// already a slash the target is returned as it is: a backslash is then part
// of a name.
func slashed(target string, separator rune) string {
	if separator == '/' {
		return target
	}
	return strings.ReplaceAll(target, string(separator), "/")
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
	// target is the target of a symlink, with forward slashes.
	target string
	// info identifies what is at the path when it exists.
	info fs.FileInfo
}

// inspect reports what a run finds at p once it has removed the files in
// removed, with the record of what is there.
func inspect(r *os.Root, p string, removed []fs.FileInfo) (diskState, error) {
	state, err := locate(r, p, removed)
	if err != nil || !state.exists {
		return state, err
	}
	return inspectLast(r, filepath.FromSlash(p), state.info)
}

// locate reports whether a run finds something at p once it has removed the
// files in removed. It does not read what is there. It looks at every folder
// on the way and stops at the first one that is missing, removed, or not a
// real folder.
//
// Removed files are told apart by identity, not by name, because the
// filesystem decides whether "a.md" and "A.md" are one file.
func locate(r *os.Root, p string, removed []fs.FileInfo) (diskState, error) {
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
			return diskState{exists: true, info: info}, nil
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
		target = slashed(target, filepath.Separator)
		return diskState{exists: true, info: info, record: linkRecord(target), target: target}, nil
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
