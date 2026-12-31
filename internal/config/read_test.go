package config_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/zoldecklabs/cooktuff/internal/config"
)

// A project config may come from a repository nobody checked, and git stores
// links. A config is read only when it is, after following links, a regular
// file of a sane size.
func TestLoadReadsOnlyRegularFilesOfASaneSize(t *testing.T) {
	const valid = "harnesses = [\"codex\"]\n"
	dir := t.TempDir()
	target := writeFile(t, filepath.Join(dir, "real.toml"), valid)
	link := func(t *testing.T, name, to string) string {
		t.Helper()
		t.Helper()
		if runtime.GOOS == "windows" {
			t.Skip("needs symbolic links and /dev/null")
		}
		path := filepath.Join(dir, name)
		if err := os.Symlink(to, path); err != nil {
			t.Fatal(err)
		}
		return path
	}
	tests := []struct {
		name string
		path func(t *testing.T) string
		// wantErr is what follows "config <path>: " in the error, or "" when
		// the file loads.
		wantErr string
	}{
		{name: "regular file", path: func(*testing.T) string { return target }},
		// Dotfile managers link the global config from another folder.
		{name: "link to a regular file", path: func(t *testing.T) string { return link(t, "linked.toml", target) }},
		{name: "link to a device", path: func(t *testing.T) string { return link(t, "device.toml", "/dev/null") }, wantErr: "not a regular file"},
		{name: "folder", path: func(*testing.T) string { return dir }, wantErr: "not a regular file"},
		{name: "link to a folder", path: func(t *testing.T) string { return link(t, "folder.toml", dir) }, wantErr: "not a regular file"},
		{
			name: "larger than the limit",
			path: func(t *testing.T) string {
				return writeFile(t, filepath.Join(dir, "big.toml"), valid+"#"+strings.Repeat("x", 1<<20))
			},
			wantErr: "larger than 1 MiB",
		},
		{
			name: "as large as the limit",
			path: func(t *testing.T) string {
				return writeFile(t, filepath.Join(dir, "full.toml"), valid+"#"+strings.Repeat("x", 1<<20-len(valid)-1))
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := tt.path(t)
			for _, paths := range []config.Paths{{Project: path}, {Global: path}} {
				cfg, err := config.Load(paths)
				switch {
				case tt.wantErr == "" && (err != nil || len(cfg.Harnesses) != 1):
					t.Errorf("Load(%+v) = %+v, %v; want the config", paths, cfg, err)
				case tt.wantErr != "" && (err == nil || err.Error() != "config "+path+": "+tt.wantErr):
					t.Errorf("Load(%+v): err = %v, want %q", paths, err, "config "+path+": "+tt.wantErr)
				}
			}
		})
	}
}
