package config

import (
	"bytes"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

// ProjectFile returns the project config file of the project at root.
func ProjectFile(root string) string {
	return filepath.Join(root, projectFile)
}

// CheckHarness reports why name is not a supported harness, in the words the
// loader uses for the harnesses field.
func CheckHarness(name string) error {
	if !slices.Contains(supportedHarnesses, name) {
		return fmt.Errorf("harnesses: unknown harness %q (supported: %s)", name, strings.Join(supportedHarnesses, ", "))
	}
	return nil
}

// CheckMemoryLocation reports why location is not a memory location, in the
// words the loader uses for the memory.location field.
func CheckMemoryLocation(location string) error {
	if location != MemoryRepo && location != MemoryMachine {
		return fmt.Errorf("memory.location: must be %q or %q, got %q", MemoryRepo, MemoryMachine, location)
	}
	return nil
}

// Render returns cfg as a project config file: the version, the harnesses,
// the memory location and the built-in skills switch, each under a comment
// that names the allowed values.
// It leaves update.check out, so that setting keeps coming from the global
// config. A value the loader would reject is an error.
func Render(cfg Config) ([]byte, error) {
	if cfg.Version != SchemaVersion {
		return nil, fmt.Errorf("version: unsupported version %d (this cooktuff supports %d)", cfg.Version, SchemaVersion)
	}
	for _, h := range cfg.Harnesses {
		if err := CheckHarness(h); err != nil {
			return nil, err
		}
	}
	if err := CheckMemoryLocation(cfg.Memory.Location); err != nil {
		return nil, err
	}

	// Every value passed the checks above, so it is plain ASCII and %q writes
	// a valid TOML string.
	var b bytes.Buffer
	fmt.Fprintf(&b, "# Config file version. Allowed: %d.\nversion = %d\n\n", SchemaVersion, cfg.Version)
	fmt.Fprintf(&b, "# Harnesses that cooktuff sets up. Allowed: %s.\nharnesses = [%s]\n\n", quoted(supportedHarnesses), quoted(cfg.Harnesses))
	fmt.Fprintf(&b, "[memory]\n# Where project memory is kept. Allowed: %q (in this repository), %q (on this computer only).\nlocation = %q\n",
		MemoryRepo, MemoryMachine, cfg.Memory.Location)
	fmt.Fprintf(&b, "\n[skills]\n# Whether sync writes the skills that cooktuff ships to .agents/skills. Allowed: true, false.\nbuiltin = %t\n", cfg.Skills.Builtin)
	return b.Bytes(), nil
}

func quoted(values []string) string {
	list := make([]string, len(values))
	for i, v := range values {
		list[i] = fmt.Sprintf("%q", v)
	}
	return strings.Join(list, ", ")
}
