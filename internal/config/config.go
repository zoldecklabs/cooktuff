// Package config loads the cooktuff configuration.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// SchemaVersion is the config file version this build reads.
const SchemaVersion = 1

// Supported harnesses.
const (
	HarnessClaudeCode = "claude-code"
	HarnessCodex      = "codex"
)

// Memory locations.
const (
	MemoryRepo    = "repo"
	MemoryMachine = "machine"
)

const (
	appName     = "cooktuff"
	projectDir  = ".cooktuff"
	fileName    = "config.toml"
	projectFile = projectDir + string(filepath.Separator) + fileName
)

var supportedHarnesses = []string{HarnessClaudeCode, HarnessCodex}

// Config is the effective configuration.
type Config struct {
	Version   int
	Harnesses []string
	Memory    Memory
	Update    Update
}

// Memory configures project memory.
type Memory struct {
	// Location is MemoryRepo or MemoryMachine.
	Location string
}

// Update configures the check for newer releases.
type Update struct {
	// Check is false when the user turned the passive check off.
	Check bool
}

// Paths names the config files to load. An empty path is skipped.
type Paths struct {
	Global  string
	Project string
}

// file mirrors a config file. Pointers tell an unset field from a zero value,
// so a file only overrides what it sets.
type file struct {
	Version   *int      `toml:"version"`
	Harnesses *[]string `toml:"harnesses"`
	Memory    struct {
		Location *string `toml:"location"`
	} `toml:"memory"`
	Update struct {
		Check *bool `toml:"check"`
	} `toml:"update"`
}

// Default returns the configuration used when no file sets a value.
func Default() Config {
	return Config{Version: SchemaVersion, Memory: Memory{Location: MemoryMachine}, Update: Update{Check: true}}
}

// Load reads the global config, then the project config. A value set in the
// project file replaces the global one; lists are replaced, not merged.
// A missing file is not an error.
func Load(paths Paths) (Config, error) {
	cfg := Default()
	for _, path := range []string{paths.Global, paths.Project} {
		if path == "" {
			continue
		}
		if err := apply(&cfg, path); err != nil {
			return Config{}, err
		}
	}
	return cfg, nil
}

func apply(cfg *Config, path string) error {
	var f file
	md, err := toml.DecodeFile(path, &f)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("parse config %s: %w", path, err)
	}
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		return fmt.Errorf("config %s: unknown field %q", path, undecoded[0].String())
	}

	if f.Version != nil && *f.Version != SchemaVersion {
		return fmt.Errorf("config %s: version: unsupported version %d (this cooktuff supports %d)", path, *f.Version, SchemaVersion)
	}
	if f.Harnesses != nil {
		for _, h := range *f.Harnesses {
			if !slices.Contains(supportedHarnesses, h) {
				return fmt.Errorf("config %s: harnesses: unknown harness %q (supported: %s)", path, h, strings.Join(supportedHarnesses, ", "))
			}
		}
		cfg.Harnesses = *f.Harnesses
	}
	if loc := f.Memory.Location; loc != nil {
		if *loc != MemoryRepo && *loc != MemoryMachine {
			return fmt.Errorf("config %s: memory.location: must be %q or %q, got %q", path, MemoryRepo, MemoryMachine, *loc)
		}
		cfg.Memory.Location = *loc
	}
	if check := f.Update.Check; check != nil {
		cfg.Update.Check = *check
	}
	return nil
}

// FindProject returns the path of the nearest project config file in dir or
// one of its parents, or "" when there is none.
func FindProject(dir string) string {
	for {
		candidate := filepath.Join(dir, projectFile)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// AppDir returns the per-user folder that holds the global config and
// machine memory.
func AppDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("find application folder: %w", err)
	}
	return filepath.Join(base, appName), nil
}

// GlobalFile returns the global config file inside appDir.
func GlobalFile(appDir string) string {
	return filepath.Join(appDir, fileName)
}
