package generate

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

// KindSharedJSON is a JSON file that cooktuff shares with the user. Cooktuff
// owns only the parts it adds; everything else in the file is the user's.
const KindSharedJSON Kind = "shared-json"

// Part is one value cooktuff wants inside a shared JSON file. Build it with
// Member or Element.
type Part struct {
	// Keys are the member names that lead from the root object to the part.
	// For a member the last key is its name; for an element the keys name the
	// array that holds it.
	Keys []string
	// Element says that the part is an element of an array. An element has no
	// name, so it is identified by its value.
	Element bool
	// Value is the JSON text of the part.
	Value []byte
}

// Member returns the part that sets the object member at keys to value, which
// is JSON text.
func Member(value []byte, keys ...string) Part {
	return Part{Keys: keys, Value: value}
}

// Element returns the part that puts value, which is JSON text, into the array
// at keys.
func Element(value []byte, keys ...string) Part {
	return Part{Keys: keys, Element: true, Value: value}
}

// SharedJSON returns the output that puts parts into the JSON file at path.
// Several outputs may name the same file; their parts are put together.
func SharedJSON(path string, parts ...Part) Output {
	return Output{Path: path, Kind: KindSharedJSON, Parts: parts}
}

const (
	reasonNotRegular = "is not a regular file"
	reasonTooLarge   = "is larger than 4 MiB"
	reasonWouldGrow  = "would grow larger than 4 MiB"
	reasonNotOnPath  = "a value on the way is not an object"
	reasonNotArray   = "is not an array"
	reasonGone       = "changed or removed since the last sync; no longer tracked"
	reasonMissing    = "changed or removed since the last sync"
)

type partKind string

const (
	partMember  partKind = "member"
	partElement partKind = "element"
)

// partRecord is what the manifest keeps for one part of a shared file. Hash is
// of the canonical form of the value as last written, see hashNode.
type partRecord struct {
	Kind partKind `json:"kind"`
	Path []string `json:"path"`
	Hash string   `json:"hash"`
	// Adopted means the part was in the file before cooktuff, see entry.
	Adopted bool `json:"adopted,omitempty"`
}

// item describes the part to an adapter, with the value found in the file.
func (rec partRecord) item(file string, value *node) Item {
	return Item{Path: file, Kind: KindSharedJSON, Keys: rec.Path, Element: rec.Kind == partElement, Value: value.compact()}
}

// adopted returns the record with the mark that the part was there before.
func (rec partRecord) adopted() partRecord {
	rec.Adopted = true
	return rec
}

// label names the part in an action: a JSON Pointer (RFC 6901), which for an
// element ends in "/-", the pointer's word for "an element of this array".
func (rec partRecord) label() string {
	if rec.Kind == partElement {
		return pointer(rec.Path) + "/-"
	}
	return pointer(rec.Path)
}

func pointer(keys []string) string {
	var b strings.Builder
	for _, k := range keys {
		b.WriteByte('/')
		b.WriteString(strings.NewReplacer("~", "~0", "/", "~1").Replace(k))
	}
	return b.String()
}

// part is a checked Part.
type part struct {
	partRecord
	value *node
}

// addPart checks raw and adds it to the parts wanted in one file. A part that
// is already there is not added twice. Two parts that could change each other
// are an error: no order of writes would satisfy both.
func addPart(parts []part, raw Part) ([]part, error) {
	if len(raw.Keys) == 0 {
		return nil, errors.New("a part has no path")
	}
	p := part{partRecord: partRecord{Kind: partMember, Path: raw.Keys}}
	if raw.Element {
		p.Kind = partElement
	}
	for _, k := range raw.Keys {
		if !utf8.ValidString(k) {
			return nil, fmt.Errorf("part %s: member name %q is not UTF-8", p.label(), k)
		}
	}
	value, err := parseJSON(raw.Value, maxSharedDepth)
	if err != nil {
		return nil, fmt.Errorf("part %s: the value %w", p.label(), err)
	}
	// The file nests one object per key, the array of an element, and the
	// value. Whatever passes here can be read back.
	levels := len(raw.Keys) + value.depth()
	if raw.Element {
		levels++
	}
	if levels > maxSharedDepth {
		return nil, fmt.Errorf("part %s: the file %w", p.label(), errTooDeep)
	}
	p.value, p.Hash = value, hashNode(value)

	for _, other := range parts {
		same := slices.Equal(other.Path, p.Path)
		switch {
		case same && other.Kind == p.Kind && other.Hash == p.Hash:
			return parts, nil
		case same && other.Kind == partElement && p.Kind == partElement:
		case same && other.Kind != p.Kind:
			return nil, fmt.Errorf("part %s is wanted both as a member and as an array of elements", pointer(p.Path))
		case same:
			return nil, fmt.Errorf("part %s is wanted with two different values", p.label())
		case isPrefix(other.Path, p.Path):
			return nil, fmt.Errorf("part %s lies inside part %s", p.label(), other.label())
		case isPrefix(p.Path, other.Path):
			return nil, fmt.Errorf("part %s lies inside part %s", other.label(), p.label())
		}
	}
	return append(parts, p), nil
}

func isPrefix(short, long []string) bool {
	return len(short) < len(long) && slices.Equal(short, long[:len(short)])
}

// sharedPlan is what a run does with one shared file.
type sharedPlan struct {
	path    string
	actions []Action
	// tracked are the parts the manifest holds for the file after the run.
	tracked []partRecord
	// write says that content replaces the file. before is the file as the
	// plan read it, nil when there was none.
	write   bool
	content []byte
	mode    fs.FileMode
	before  []byte
}

// planShared decides what to do with the shared file at p, given the parts
// wanted in it and the parts the manifest tracks. A file the engine cannot
// read as a JSON object is one conflict for the whole file: nothing in it and
// nothing tracked for it changes.
func planShared(r *os.Root, p string, desired []part, tracked []partRecord, claims func(Item) bool, removed []fs.FileInfo) (sharedPlan, error) {
	plan := sharedPlan{path: p, tracked: tracked}
	if len(desired) == 0 && len(tracked) == 0 {
		return plan, nil
	}
	conflict := func(reason string) (sharedPlan, error) {
		plan.actions = []Action{{Path: p, Op: OpConflict, Reason: reason}}
		return plan, nil
	}

	onDisk, err := locate(r, p, removed)
	if err != nil {
		return plan, fmt.Errorf("output %q: %w", p, err)
	}
	replaced := ""
	switch {
	case onDisk.linked:
		replaced = reasonLinked
	case onDisk.blocked:
		replaced = reasonBlocked
	case onDisk.exists && !onDisk.info.Mode().IsRegular():
		// A symlink is not followed: writing would replace the link, and its
		// target may be a file outside the project.
		replaced = reasonNotRegular
	}
	if replaced != "" {
		if len(desired) == 0 {
			// The file cooktuff wrote into is gone and nothing is wanted in
			// what took its place, so there is nothing left to track.
			plan.tracked = nil
		}
		return conflict(replaced)
	}

	root := &node{kind: kindObject}
	mode := fs.FileMode(0o644)
	if onDisk.exists {
		data, err := readShared(r, p)
		if errors.Is(err, errTooLarge) {
			return conflict(reasonTooLarge)
		}
		if err != nil {
			return plan, fmt.Errorf("output %q: %w", p, err)
		}
		if root, err = parseJSON(data, maxSharedDepth); err != nil {
			return conflict(err.Error())
		}
		if root.kind != kindObject {
			return conflict(errNotObject.Error())
		}
		plan.before, mode = data, onDisk.info.Mode().Perm()
	}

	actions, next, changed := mergeParts(p, root, onDisk.exists, desired, tracked, claims)
	if changed {
		content := encode(root)
		if len(content) > maxSharedSize {
			return conflict(reasonWouldGrow)
		}
		plan.write, plan.content, plan.mode = true, content, mode
	}
	plan.actions, plan.tracked = actions, next
	return plan, nil
}

var errTooLarge = errors.New("file is too large")

// readShared returns the content of the regular file at p, or errTooLarge.
func readShared(r *os.Root, p string) ([]byte, error) {
	f, err := r.Open(filepath.FromSlash(p))
	if err != nil {
		return nil, err
	}
	defer f.Close() //nolint:errcheck // the file is only read
	data, err := io.ReadAll(io.LimitReader(f, maxSharedSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxSharedSize {
		return nil, errTooLarge
	}
	// ReadAll never returns nil, so an empty file differs from no file.
	return data, nil
}

// apply writes the planned content. It first checks that the file is still
// what the plan read, so an edit the user saved in the meantime is not lost.
func (plan sharedPlan) apply(r *os.Root) error {
	if !plan.write {
		return nil
	}
	now, err := readShared(r, plan.path)
	if errors.Is(err, fs.ErrNotExist) {
		now, err = nil, nil
	}
	if err != nil {
		return err
	}
	if (now == nil) != (plan.before == nil) || !bytes.Equal(now, plan.before) {
		return errors.New("the file changed during the sync; run sync again")
	}
	return write(r, plan.path, File(plan.path, plan.content, plan.mode))
}

// mergeParts changes root so that it holds the desired parts and no longer
// holds the tracked parts that are not desired. It returns one action per
// part, the parts to track from now on, and whether root changed.
//
// A part is cooktuff's only while its value still has the hash the manifest
// recorded and claims says an adapter generates that value. Anything else is
// the user's and is left as it is. A part is removed only under the
// conditions of keepReason. Parts that are no longer
// desired are removed first, and the desired parts are judged against what
// that leaves, as Sync does for whole paths.
//
// exists says whether the file is on disk; root is then what it holds.
func mergeParts(file string, root *node, exists bool, desired []part, tracked []partRecord, claims func(Item) bool) (actions []Action, next []partRecord, changed bool) {
	act := func(label string, op Op, reason string) {
		actions = append(actions, Action{Path: file, Part: label, Op: op, Reason: reason})
	}
	// An element is known by the array it is in and its value.
	type elementID struct{ array, hash string }
	wantMember := map[string]bool{}
	wantElement := map[elementID]bool{}
	// arrays lists, per array, the desired elements by their index in desired.
	arrays := map[string][]int{}
	arrayKeys := map[string][]string{}
	for i, d := range desired {
		ptr := pointer(d.Path)
		if d.Kind == partMember {
			wantMember[ptr] = true
			continue
		}
		wantElement[elementID{ptr, d.Hash}] = true
		arrays[ptr] = append(arrays[ptr], i)
		arrayKeys[ptr] = d.Path
	}

	ownMember := map[string]partRecord{}
	ownElement := map[elementID]partRecord{}
	// stale holds, per array, the tracked elements that are no longer desired.
	stale := map[string][]partRecord{}
	for _, t := range tracked {
		ptr := pointer(t.Path)
		if t.Kind == partElement {
			ownElement[elementID{ptr, t.Hash}] = t
			if !wantElement[elementID{ptr, t.Hash}] {
				stale[ptr] = append(stale[ptr], t)
				arrayKeys[ptr] = t.Path
			}
			continue
		}
		ownMember[ptr] = t
		if wantMember[ptr] {
			continue
		}
		parent, name := t.Path[:len(t.Path)-1], t.Path[len(t.Path)-1]
		obj, rest, blocked := descend(root, parent)
		var current *node
		if !blocked && len(rest) == 0 {
			current = obj.get(name)
		}
		switch {
		case current == nil:
			// Already gone: nothing to remove and nothing to report.
		case hashNode(current) == t.Hash:
			if reason := keepReason(t.Adopted, claims, t.item(file, current)); reason != "" {
				act(ptr, OpConflict, reason)
				continue
			}
			// The parent object stays, even when it is now empty: the manifest
			// does not say who created it.
			obj.remove(name)
			changed = true
			act(ptr, OpDelete, "")
		default:
			act(ptr, OpConflict, reasonOrphaned)
		}
	}

	type verdict struct {
		op     Op
		reason string
	}
	verdicts := make([]verdict, len(desired))
	for _, ptr := range slices.Sorted(maps.Keys(arrayKeys)) {
		label := ptr + "/-"
		array, reason := findArray(root, arrayKeys[ptr])
		var hashes []string
		if array != nil {
			for _, e := range array.elements {
				hashes = append(hashes, hashNode(e))
			}
		}
		// replaceable are the positions of stale elements that may be removed.
		// Of several equal elements the last one is cooktuff's: it appends, so
		// an equal element before it is one the user added.
		var replaceable []int
		for _, t := range stale[ptr] {
			i := lastIndex(hashes, t.Hash)
			if i < 0 {
				act(label, OpConflict, reasonGone)
			} else if keep := keepReason(t.Adopted, claims, t.item(file, array.elements[i])); keep != "" {
				act(label, OpConflict, keep)
			} else {
				replaceable = append(replaceable, i)
			}
		}
		slices.Sort(replaceable)
		for _, i := range arrays[ptr] {
			d := desired[i]
			present := slices.Contains(hashes, d.Hash)
			_, isTracked := ownElement[elementID{ptr, d.Hash}]
			switch {
			case reason != "":
				verdicts[i] = verdict{OpConflict, reason}
			case present && isTracked:
				verdicts[i] = verdict{op: OpUnchanged}
			case present:
				verdicts[i] = verdict{op: OpAdopt}
			case isTracked && exists:
				// The user edited or removed the element. Adding it again
				// would put it next to their version. In a file that is gone
				// there is no such version, so there it is written again.
				verdicts[i] = verdict{OpConflict, reasonMissing}
			case len(replaceable) > 0:
				// A new element takes the place of an old one, so a hook keeps
				// its position among the user's hooks when it changes.
				array.elements[replaceable[0]] = d.value
				replaceable = replaceable[1:]
				changed = true
				verdicts[i] = verdict{op: OpUpdate}
			default:
				verdicts[i] = verdict{op: OpCreate}
			}
		}
		for _, i := range slices.Backward(replaceable) {
			array.elements = slices.Delete(array.elements, i, i+1)
			changed = true
			act(label, OpDelete, "")
		}
	}

	for i, d := range desired {
		ptr := pointer(d.Path)
		parent, name := d.Path[:len(d.Path)-1], d.Path[len(d.Path)-1]
		if d.Kind == partElement {
			v := verdicts[i]
			own, isTracked := ownElement[elementID{ptr, d.Hash}]
			switch {
			case v.op == OpCreate:
				obj, rest, _ := descend(root, parent)
				obj = makeObjects(obj, rest)
				array := obj.get(name)
				if array == nil {
					array = &node{kind: kindArray}
					obj.set(name, array)
				}
				array.elements = append(array.elements, d.value)
				changed = true
				next = append(next, d.partRecord)
			case v.op == OpUpdate:
				next = append(next, d.partRecord)
			case v.op == OpAdopt:
				next = append(next, d.adopted())
			case isTracked:
				// Unchanged, or a conflict that leaves the record as it is.
				next = append(next, own)
			}
			act(d.label(), v.op, v.reason)
			continue
		}

		kept, isTracked := ownMember[ptr]
		obj, rest, blocked := descend(root, parent)
		if blocked {
			if isTracked {
				next = append(next, kept)
			}
			act(ptr, OpConflict, reasonNotOnPath)
			continue
		}
		var current *node
		currentHash := ""
		if len(rest) == 0 {
			if current = obj.get(name); current != nil {
				currentHash = hashNode(current)
			}
		}
		ours := isTracked && currentHash == kept.Hash
		switch {
		case current == nil:
			makeObjects(obj, rest).set(name, d.value)
			changed = true
			next = append(next, d.partRecord)
			act(ptr, OpCreate, "")
		case currentHash == d.Hash && ours:
			next = append(next, kept)
			act(ptr, OpUnchanged, "")
		case currentHash == d.Hash:
			next = append(next, d.adopted())
			act(ptr, OpAdopt, "")
		case ours && !claimed(claims, kept.item(file, current)):
			// As for a whole path: the manifest alone does not make the value
			// cooktuff's, so it is not overwritten and no longer tracked.
			act(ptr, OpConflict, reasonNoClaim)
		case ours:
			obj.set(name, d.value)
			changed = true
			next = append(next, d.partRecord)
			act(ptr, OpUpdate, "")
		case isTracked:
			next = append(next, kept)
			act(ptr, OpConflict, reasonEdited)
		default:
			act(ptr, OpConflict, reasonForeign)
		}
	}
	return actions, next, changed
}

// descend follows keys through nested objects, starting at root. It returns
// the last object it reached and the keys it could not follow because the
// member is missing. blocked means a member on the way exists and is not an
// object.
func descend(root *node, keys []string) (obj *node, rest []string, blocked bool) {
	obj = root
	for i, k := range keys {
		child := obj.get(k)
		if child == nil {
			return obj, keys[i:], false
		}
		if child.kind != kindObject {
			return obj, keys[i:], true
		}
		obj = child
	}
	return obj, nil, false
}

// makeObjects adds a chain of nested empty objects to obj, one per key, and
// returns the innermost.
func makeObjects(obj *node, keys []string) *node {
	for _, k := range keys {
		child := &node{kind: kindObject}
		obj.set(k, child)
		obj = child
	}
	return obj
}

// findArray returns the array at keys, nil when there is none. reason says why
// there cannot be one: a value of another type is in its place or on the way.
func findArray(root *node, keys []string) (array *node, reason string) {
	obj, rest, blocked := descend(root, keys[:len(keys)-1])
	if blocked {
		return nil, reasonNotOnPath
	}
	if len(rest) > 0 {
		return nil, ""
	}
	array = obj.get(keys[len(keys)-1])
	if array != nil && array.kind != kindArray {
		return nil, reasonNotArray
	}
	return array, ""
}

// lastIndex returns the index of the last hash equal to h, or -1.
func lastIndex(hashes []string, h string) int {
	for i, got := range slices.Backward(hashes) {
		if got == h {
			return i
		}
	}
	return -1
}

// sortParts puts records in the order the manifest lists them.
func sortParts(parts []partRecord) {
	slices.SortFunc(parts, func(a, b partRecord) int {
		return strings.Compare(a.sortKey(), b.sortKey())
	})
}

func (rec partRecord) sortKey() string {
	return pointer(rec.Path) + "\x00" + string(rec.Kind) + "\x00" + rec.Hash
}
