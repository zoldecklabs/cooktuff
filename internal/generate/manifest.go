package generate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
)

// ownDir is the folder that holds the config and the manifest. Adapters never
// generate into it.
const ownDir = ".cooktuff"

// manifestPath is where the manifest lives, relative to the project root.
const manifestPath = ownDir + "/manifest.json"

// manifestVersion is the version written. Version 1 had no shared files and
// is still read.
const manifestVersion = 2

// manifest records every path cooktuff wrote and what it wrote there. It is
// the marker of ownership, because formats such as JSON cannot carry a
// comment.
type manifest struct {
	Version int `json:"version"`
	// Outputs is keyed by project-relative path. encoding/json writes map
	// keys in sorted order, which keeps the file stable.
	Outputs map[string]entry `json:"outputs"`
	// Shared lists, per shared file, the parts of it that cooktuff wrote.
	Shared map[string][]partRecord `json:"shared,omitempty"`
}

// entry is what the manifest keeps for one whole path.
type entry struct {
	record
	// Adopted means the path was on disk before cooktuff, equal to the
	// output. It is tracked so that it can be updated, and it is never
	// deleted. A manifest from before this mark has none, and its entries
	// count as created.
	Adopted bool `json:"adopted,omitempty"`
}

// ownership is what the manifest says cooktuff owns: whole paths, and parts
// of shared files.
type ownership struct {
	outputs map[string]entry
	shared  map[string][]partRecord
}

// loadManifest returns the recorded ownership and the manifest bytes as read.
// A missing manifest is an empty one; an invalid manifest is an error, because
// guessing ownership could destroy user files.
func loadManifest(r *os.Root) (ownership, []byte, error) {
	owned := ownership{outputs: map[string]entry{}, shared: map[string][]partRecord{}}
	data, err := r.ReadFile(filepath.FromSlash(manifestPath))
	if errors.Is(err, fs.ErrNotExist) {
		return owned, nil, nil
	}
	if err != nil {
		return owned, nil, fmt.Errorf("read manifest %s: %w", manifestPath, err)
	}
	corrupt := func(format string, args ...any) (ownership, []byte, error) {
		return owned, nil, fmt.Errorf("manifest %s is corrupt: %s", manifestPath, fmt.Sprintf(format, args...))
	}

	var m manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return corrupt("%v", err)
	}
	if m.Version != 1 && m.Version != manifestVersion {
		return owned, nil, fmt.Errorf("manifest %s: unsupported version %d (this cooktuff supports up to %d)", manifestPath, m.Version, manifestVersion)
	}
	if m.Version == 1 {
		m.Shared = nil
	}
	// Two spellings of one path would be planned as two files, which on a
	// filesystem that ignores letter case are one. Outputs are checked the
	// same way.
	folded := map[string]string{}
	for _, p := range slices.Concat(slices.Sorted(maps.Keys(m.Outputs)), slices.Sorted(maps.Keys(m.Shared))) {
		if other, dup := folded[fold(p)]; dup && other != p {
			return corrupt("paths %q and %q differ only by letter case", other, p)
		}
		folded[fold(p)] = p
	}
	for p, rec := range m.Outputs {
		// The manifest decides what may be deleted, so its paths get the same
		// checks as outputs.
		if clean, err := cleanPath(p); err != nil || clean != p {
			return corrupt("invalid path %q", p)
		}
		if rec.Kind != KindFile && rec.Kind != KindSymlink {
			return corrupt("%s: unknown kind %q", p, rec.Kind)
		}
		owned.outputs[p] = rec
	}
	for p, parts := range m.Shared {
		if clean, err := cleanPath(p); err != nil || clean != p {
			return corrupt("invalid path %q", p)
		}
		if _, whole := m.Outputs[p]; whole {
			return corrupt("%s is both a whole path and a shared file", p)
		}
		seen := map[string]bool{}
		for _, rec := range parts {
			if rec.Kind != partMember && rec.Kind != partElement {
				return corrupt("%s: unknown part kind %q", p, rec.Kind)
			}
			if len(rec.Path) == 0 || rec.Hash == "" {
				return corrupt("%s: a part has no path or no hash", p)
			}
			// A member is recorded once; an element once per value.
			id := rec.label()
			if rec.Kind == partElement {
				id += rec.Hash
			}
			if seen[id] {
				return corrupt("%s: part %s is recorded twice", p, rec.label())
			}
			seen[id] = true
		}
		owned.shared[p] = parts
	}
	return owned, data, nil
}

// saveManifest writes the manifest unless that would change nothing. existing
// holds the bytes on disk, nil when there is no manifest.
func saveManifest(r *os.Root, owned ownership, existing []byte) error {
	if existing == nil && len(owned.outputs) == 0 && len(owned.shared) == 0 {
		return nil
	}
	for _, parts := range owned.shared {
		sortParts(parts)
	}
	data, err := json.MarshalIndent(manifest{Version: manifestVersion, Outputs: owned.outputs, Shared: owned.shared}, "", "  ")
	if err != nil {
		return fmt.Errorf("encode manifest: %w", err)
	}
	data = append(data, '\n')
	if bytes.Equal(data, existing) {
		return nil
	}
	if err := write(r, manifestPath, File(manifestPath, data, 0o644)); err != nil {
		return fmt.Errorf("write manifest %s: %w", manifestPath, err)
	}
	return nil
}
