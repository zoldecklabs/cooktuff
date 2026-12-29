package cli_test

import (
	"bytes"
	"testing"

	"github.com/zoldecklabs/cooktuff/internal/cli"
	"github.com/zoldecklabs/cooktuff/internal/version"
)

func TestRun(t *testing.T) {
	usage := "Usage: cooktuff <command>\n\nCommands:\n  version   Print the version\n"

	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{name: "version command", args: []string{"version"}, wantStdout: "cooktuff " + version.Version + "\n"},
		{name: "version flag", args: []string{"--version"}, wantStdout: "cooktuff " + version.Version + "\n"},
		{name: "help flag", args: []string{"--help"}, wantStdout: usage},
		{name: "no arguments", args: nil, wantCode: 2, wantStderr: usage},
		{
			name:       "unknown command",
			args:       []string{"bake"},
			wantCode:   2,
			wantStderr: "cooktuff: unknown command \"bake\"\n\n" + usage,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer

			code := cli.Run(tt.args, &stdout, &stderr)

			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d", code, tt.wantCode)
			}
			if got := stdout.String(); got != tt.wantStdout {
				t.Errorf("stdout = %q, want %q", got, tt.wantStdout)
			}
			if got := stderr.String(); got != tt.wantStderr {
				t.Errorf("stderr = %q, want %q", got, tt.wantStderr)
			}
		})
	}
}
