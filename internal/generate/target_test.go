package generate

import "testing"

// The separator is passed in, so the Windows case runs on every system.
func TestSlashed(t *testing.T) {
	tests := []struct {
		name      string
		target    string
		separator rune
		want      string
	}{
		{name: "Windows target as read from disk", target: `..\.agents\skills`, separator: '\\', want: "../.agents/skills"},
		{name: "Windows target as an adapter gives it", target: "../.agents/skills", separator: '\\', want: "../.agents/skills"},
		{name: "Windows target with both separators", target: `..\a/b\c`, separator: '\\', want: "../a/b/c"},
		{name: "Windows absolute target", target: `C:\Users\me\skills`, separator: '\\', want: "C:/Users/me/skills"},
		{name: "Unix target is kept", target: "../.agents/skills", separator: '/', want: "../.agents/skills"},
		{name: "Unix backslash is part of a name and is kept", target: `a\b`, separator: '/', want: `a\b`},
		{name: "empty target", target: "", separator: '\\', want: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := slashed(tt.target, tt.separator); got != tt.want {
				t.Errorf("slashed(%q, %q) = %q, want %q", tt.target, tt.separator, got, tt.want)
			}
		})
	}
}

// A symlink read back from a Windows disk has the record of the desired
// output, so the second sync finds it unchanged.
func TestSymlinkRecordIgnoresSeparator(t *testing.T) {
	desired := recordOf(Symlink(".claude/skills", "../.agents/skills"))
	// The hash that manifests written on macOS and Linux already hold.
	const want = "sha256:3c74c93317f015d16370349a76529b6f8332c808bdd589e7640eeba6a1b1b874"
	if desired.Hash != want {
		t.Errorf("hash of the desired target = %s, want %s", desired.Hash, want)
	}

	if got := linkRecord(slashed(`..\.agents\skills`, '\\')); got != desired {
		t.Errorf("record of the link on disk = %+v, want the desired %+v", got, desired)
	}
}
