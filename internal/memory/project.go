package memory

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const (
	projectInfoFile = "project.json"
	keyNameLength   = 40
)

// ProjectKey names the machine memory folder of a project: a readable name,
// then eight hex digits of a hash of what identifies the project.
//
// With a git remote, the project is the remote plus prefix, the path of the
// project root inside the repository, so every checkout of a repository
// shares one folder and two projects in one repository do not. Without a
// remote, the project is its root folder.
func ProjectKey(root, remote, prefix string) string {
	identity, name := "path:"+root, filepath.Base(root)
	if remote = normalizeRemote(remote); remote != "" {
		identity, name = "remote:"+remote, path.Base(remote)
		if prefix = strings.Trim(filepath.ToSlash(prefix), "/"); prefix != "" {
			identity += "//" + prefix
			name += "-" + path.Base(prefix)
		}
	}
	name = Slug(name)
	if len(name) > keyNameLength {
		name = strings.TrimRight(name[:keyNameLength], "-")
	}
	if name == "" {
		name = "project"
	}
	return fmt.Sprintf("%s-%x", name, sha256.Sum256([]byte(identity)))[:len(name)+9]
}

// normalizeRemote reduces a git remote URL to host/path, so the SSH and
// HTTPS addresses of one repository are the same project.
func normalizeRemote(remote string) string {
	remote = strings.TrimSpace(remote)
	_, rest, hasScheme := strings.Cut(remote, "://")
	if hasScheme {
		remote = rest
	}
	host, _, _ := strings.Cut(remote, "/")
	if at := strings.LastIndex(host, "@"); at >= 0 {
		remote = remote[at+1:]
		host = host[at+1:]
	}
	// The short SSH form separates host and path with a colon.
	if colon := strings.Index(host, ":"); colon >= 0 && !hasScheme {
		remote = remote[:colon] + "/" + remote[colon+1:]
	}
	remote = strings.TrimSuffix(strings.TrimRight(remote, "/"), ".git")
	return strings.ToLower(strings.TrimRight(remote, "/"))
}

// WriteProjectInfo writes project.json into a machine memory folder, so a
// person can tell which project the folder belongs to. An existing file is
// kept: checkouts of one project share the folder and must not take turns
// rewriting it.
func WriteProjectInfo(dir, root, remote string) error {
	file := filepath.Join(dir, projectInfoFile)
	if _, err := os.Stat(file); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	data, err := json.MarshalIndent(struct {
		Root   string `json:"root"`
		Remote string `json:"remote"`
	}{root, remote}, "", "  ")
	if err != nil {
		return fmt.Errorf("write %s: %w", projectInfoFile, err)
	}
	if err := writeAtomic(file, append(data, '\n')); err != nil {
		return fmt.Errorf("write %s: %w", projectInfoFile, err)
	}
	return nil
}
