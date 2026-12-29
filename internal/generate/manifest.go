package generate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// ownDir is the folder that holds the config and the manifest. Adapters never
// generate into it.
const ownDir = ".cooktuff"

// manifestPath is where the manifest lives, relative to the project root.
const manifestPath = ownDir + "/manifest.json"

const manifestVersion = 1

// manifest records every path cooktuff wrote and what it wrote there. It is
// the marker of ownership, because formats such as JSON cannot carry a
// comment.
type manifest struct {
	Version int `json:"version"`
	// Outputs is keyed by project-relative path. encoding/json writes map
	// keys in sorted order, which keeps the file stable.
	Outputs map[string]record `json:"outputs"`
}

// loadManifest returns the recorded outputs and the manifest bytes as read.
// A missing manifest is an empty one; an invalid manifest is an error, because
// guessing ownership could destroy user files.
func loadManifest(r *os.Root) (map[string]record, []byte, error) {
	data, err := r.ReadFile(filepath.FromSlash(manifestPath))
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]record{}, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("read manifest %s: %w", manifestPath, err)
	}

	var m manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, nil, fmt.Errorf("manifest %s is corrupt: %w", manifestPath, err)
	}
	if m.Version != manifestVersion {
		return nil, nil, fmt.Errorf("manifest %s: unsupported version %d (this cooktuff supports %d)", manifestPath, m.Version, manifestVersion)
	}
	for p, rec := range m.Outputs {
		// The manifest decides what may be deleted, so its paths get the same
		// checks as outputs.
		if clean, err := cleanPath(p); err != nil || clean != p {
			return nil, nil, fmt.Errorf("manifest %s is corrupt: invalid path %q", manifestPath, p)
		}
		if rec.Kind != KindFile && rec.Kind != KindSymlink {
			return nil, nil, fmt.Errorf("manifest %s is corrupt: %s: unknown kind %q", manifestPath, p, rec.Kind)
		}
	}
	if m.Outputs == nil {
		m.Outputs = map[string]record{}
	}
	return m.Outputs, data, nil
}

// saveManifest writes the manifest unless that would change nothing. existing
// holds the bytes on disk, nil when there is no manifest.
func saveManifest(r *os.Root, outputs map[string]record, existing []byte) error {
	if existing == nil && len(outputs) == 0 {
		return nil
	}
	data, err := json.MarshalIndent(manifest{Version: manifestVersion, Outputs: outputs}, "", "  ")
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
