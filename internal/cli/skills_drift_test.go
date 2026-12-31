package cli_test

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/zoldecklabs/cooktuff/internal/cli"
	"github.com/zoldecklabs/cooktuff/internal/skills"
)

var (
	codeSpan = regexp.MustCompile("`([^`]+)`")
	// A command line starts the code or follows a shell operator.
	commandLine = regexp.MustCompile(`(?:^|[|;&(]\s*)cooktuff((?:[ \t]+[^\s|;&)]+)*)`)
)

// skillCode returns the code in a skill: the lines of fenced blocks and the
// inline code spans.
func skillCode(text string) []string {
	var code []string
	fenced := false
	for _, line := range strings.Split(text, "\n") {
		switch {
		case strings.HasPrefix(strings.TrimSpace(line), "```"):
			fenced = !fenced
		case fenced:
			code = append(code, strings.TrimSpace(line))
		default:
			for _, span := range codeSpan.FindAllStringSubmatch(line, -1) {
				code = append(code, strings.TrimSpace(span[1]))
			}
		}
	}
	return code
}

// probe runs cooktuff where there is no project, so nothing is read or
// written, and returns what it says about its arguments.
func probe(t *testing.T, args ...string) string {
	t.Helper()
	missing := errors.New("not available in this test")
	env := cli.Env{
		WorkDir:    t.TempDir(),
		AppDir:     t.TempDir(),
		LookPath:   func(string) (string, error) { return "", missing },
		RunProgram: func(string, ...string) (string, error) { return "", missing },
	}
	var stdout, stderr bytes.Buffer
	cli.Run(args, env, &stdout, &stderr)
	return stdout.String() + stderr.String()
}

// skillDrift returns what the code in a skill names that the command line
// does not have: a command, a memory subcommand, or a flag. A flag that
// stands alone must be a flag of a memory subcommand the skill uses.
func skillDrift(t *testing.T, text string) []string {
	t.Helper()
	problems := []string{}
	help := probe(t, "--help")
	var subcommands, loneFlags []string

	for _, code := range skillCode(text) {
		if strings.HasPrefix(code, "--") {
			loneFlags = append(loneFlags, strings.Trim(strings.Fields(code)[0], "[]."))
		}
		for _, match := range commandLine.FindAllStringSubmatch(code, -1) {
			var words, flags []string
			for _, token := range strings.Fields(match[1]) {
				token = strings.Trim(token, "[].")
				if name, _, _ := strings.Cut(token, "="); strings.HasPrefix(name, "--") {
					flags = append(flags, name)
				} else if len(flags) == 0 {
					// What follows a flag may be its value.
					words = append(words, token)
				}
			}
			line := "cooktuff" + match[1]

			switch {
			case len(words) == 0:
				problems = append(problems, fmt.Sprintf("%s: no command", line))
			case !strings.Contains(help, "\n  "+words[0]+" "):
				problems = append(problems, fmt.Sprintf("%s: unknown command %q", line, words[0]))
			case words[0] != "memory":
				// Only memory lists its flags in a way this test can ask for.
				if len(flags) > 0 {
					problems = append(problems, fmt.Sprintf("%s: this test cannot check the flags of %q; teach it that command", line, words[0]))
				}
			case len(words) == 1:
				if len(flags) > 0 {
					problems = append(problems, fmt.Sprintf("%s: flags without a memory subcommand", line))
				}
			default:
				sub := words[1]
				if strings.Contains(probe(t, "memory", sub), "unknown subcommand") {
					problems = append(problems, fmt.Sprintf("%s: unknown memory subcommand %q", line, sub))
					continue
				}
				subcommands = append(subcommands, sub)
				for _, flag := range flags {
					if strings.Contains(probe(t, "memory", sub, flag), "unknown flag") {
						problems = append(problems, fmt.Sprintf("%s: memory %s has no flag %s", line, sub, flag))
					}
				}
			}
		}
	}

	for _, flag := range loneFlags {
		known := slices.ContainsFunc(subcommands, func(sub string) bool {
			return !strings.Contains(probe(t, "memory", sub, flag), "unknown flag")
		})
		if !known {
			problems = append(problems, fmt.Sprintf("%s: no memory subcommand that the skill uses has this flag", flag))
		}
	}
	return problems
}

// The check itself must catch drift, or the test below proves nothing.
func TestSkillDriftCheck(t *testing.T) {
	tests := []struct {
		name string
		text string
		want []string
	}{
		{
			name: "real commands and flags",
			text: "Run `cooktuff memory list --all`, then `cooktuff memory show <id>`.\n" +
				"`cooktuff memory save --title <t> --description <d> --type <type> [--tag <tag>]... [--supersedes <id>] [--force]`\n" +
				"Add `--personal` or `--json`. Also `cooktuff sync` and `cooktuff memory`.\n",
			want: []string{},
		},
		{
			name: "cooktuff named outside code is not a command",
			text: "cooktuff remember --everything is not code. Neither is `the cooktuff remember idea`.\n",
			want: []string{},
		},
		{
			name: "unknown command",
			text: "Run `cooktuff remember this`.\n",
			want: []string{`cooktuff remember this: unknown command "remember"`},
		},
		{
			name: "unknown memory subcommand",
			text: "Run `cooktuff memory forget <id>`.\n",
			want: []string{`cooktuff memory forget <id>: unknown memory subcommand "forget"`},
		},
		{
			name: "unknown flag",
			text: "Run `cooktuff memory list --everything`.\n",
			want: []string{"cooktuff memory list --everything: memory list has no flag --everything"},
		},
		{
			name: "flag of another subcommand",
			text: "Run `cooktuff memory show <id> --supersedes=<old>`.\n",
			want: []string{"cooktuff memory show <id> --supersedes=<old>: memory show has no flag --supersedes"},
		},
		{
			name: "unknown flag in a fenced block, after a pipe",
			text: "```sh\nprintf 'text' | cooktuff memory save --title <t> --stdin\n```\n",
			want: []string{"cooktuff memory save --title <t> --stdin: memory save has no flag --stdin"},
		},
		{
			name: "flag that stands alone",
			text: "Run `cooktuff memory list`. Pass `--supersedes <id>` to replace an entry.\n",
			want: []string{"--supersedes: no memory subcommand that the skill uses has this flag"},
		},
		{
			name: "flags of a command the check does not know",
			text: "Run `cooktuff sync --dry-run`.\n",
			want: []string{`cooktuff sync --dry-run: this test cannot check the flags of "sync"; teach it that command`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := skillDrift(t, tt.text); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("skillDrift() = %q, want %q", got, tt.want)
			}
		})
	}
}

// A built-in skill tells agents which commands to run, so every command,
// subcommand, and flag it names must exist in this binary.
func TestBuiltinSkillsNameRealCommands(t *testing.T) {
	all, err := skills.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	for _, skill := range all {
		t.Run(skill.Name, func(t *testing.T) {
			if !strings.Contains(string(skill.Content), "cooktuff ") {
				t.Skip("the skill names no command")
			}
			for _, problem := range skillDrift(t, string(skill.Content)) {
				t.Error(problem)
			}
		})
	}
}
