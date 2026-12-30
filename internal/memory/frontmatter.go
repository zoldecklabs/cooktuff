package memory

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// The frontmatter is a YAML subset: one `key: value` per line, values that
// are scalars or, for tags, a list in brackets. Reading is strict, so a file
// this package cannot write back unchanged is refused instead of guessed at.

// Format renders an entry as the content of its file.
func Format(e Entry) []byte {
	var b strings.Builder
	b.WriteString("---\n")
	fmt.Fprintf(&b, "title: %s\n", formatScalar(e.Title))
	fmt.Fprintf(&b, "description: %s\n", formatScalar(e.Description))
	fmt.Fprintf(&b, "type: %s\ncreated: %s\nupdated: %s\n", e.Type, e.Created, e.Updated)
	if len(e.Tags) > 0 {
		fmt.Fprintf(&b, "tags: [%s]\n", strings.Join(e.Tags, ", "))
	}
	if e.SupersededBy != "" {
		fmt.Fprintf(&b, "superseded_by: %s\n", e.SupersededBy)
	}
	b.WriteString("---\n")
	if e.Body != "" {
		b.WriteString("\n" + e.Body + "\n")
	}
	return []byte(b.String())
}

// Parse reads the content of an entry file. It does not set the ID, which
// comes from the file name.
func Parse(data []byte) (Entry, error) {
	if !utf8.Valid(data) {
		return Entry{}, errors.New("file is not UTF-8")
	}
	rest, ok := strings.CutPrefix(strings.ReplaceAll(string(data), "\r\n", "\n"), "---\n")
	if !ok {
		return Entry{}, errors.New("no frontmatter: the first line must be ---")
	}

	var e Entry
	seen := map[string]bool{}
	for {
		line, after, more := strings.Cut(rest, "\n")
		rest = after
		if line == "---" {
			break
		}
		if !more && line == "" {
			return Entry{}, errors.New("frontmatter is not closed: no --- line after the fields")
		}
		if strings.TrimSpace(line) == "" {
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok || (value != "" && value[0] != ' ') {
			return Entry{}, fmt.Errorf("frontmatter line %q is not `key: value`", line)
		}
		if seen[key] {
			return Entry{}, fmt.Errorf("field %q is set twice", key)
		}
		seen[key] = true

		value = strings.TrimSpace(value)
		var err error
		switch key {
		case "title":
			e.Title, err = parseScalar(value)
		case "description":
			e.Description, err = parseScalar(value)
		case "type":
			e.Type, err = parseScalar(value)
		case "created":
			e.Created, err = parseScalar(value)
		case "updated":
			e.Updated, err = parseScalar(value)
		case "superseded_by":
			e.SupersededBy, err = parseScalar(value)
		case "tags":
			e.Tags, err = parseList(value)
		default:
			return Entry{}, fmt.Errorf("unknown field %q", key)
		}
		if err != nil {
			return Entry{}, fmt.Errorf("%s: %w", key, err)
		}
	}

	for _, key := range []string{"title", "description", "type", "created", "updated"} {
		if !seen[key] {
			return Entry{}, fmt.Errorf("%s is missing", key)
		}
	}
	if err := e.normalize(); err != nil {
		return Entry{}, err
	}
	e.Body = strings.TrimRight(strings.TrimPrefix(rest, "\n"), "\n")
	return e, nil
}

// notText matches plain values that YAML reads as a number, a date or a time.
var notText = regexp.MustCompile(`^[-+.0-9][-+.0-9eExXoOa-fA-F:_]*$`)

// plain reports whether s means the same with and without quotes, both here
// and to a YAML reader.
func plain(s string) bool {
	if s == "" || s != strings.TrimSpace(s) {
		return false
	}
	if strings.ContainsRune("[]{}&*!|>%@`\"'#,", rune(s[0])) {
		return false
	}
	if strings.ContainsRune("-?:", rune(s[0])) && (len(s) == 1 || s[1] == ' ') {
		return false
	}
	return !strings.Contains(s, ": ") && !strings.Contains(s, " #") && !strings.HasSuffix(s, ":")
}

func formatScalar(s string) string {
	ambiguous := notText.MatchString(s)
	switch strings.ToLower(s) {
	case "true", "false", "yes", "no", "on", "off", "null", "~":
		ambiguous = true
	}
	if plain(s) && !ambiguous {
		return s
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

func parseScalar(v string) (string, error) {
	switch {
	case v == "":
		return "", nil
	case v[0] == '"':
		return parseDoubleQuoted(v)
	case v[0] == '\'':
		inner := v[1:]
		if !strings.HasSuffix(inner, "'") {
			return "", errors.New("single quote is not closed at the end of the line")
		}
		inner = strings.TrimSuffix(inner, "'")
		if strings.Contains(strings.ReplaceAll(inner, "''", ""), "'") {
			return "", errors.New("a single quote inside single quotes is written twice")
		}
		return strings.ReplaceAll(inner, "''", "'"), nil
	case !plain(v):
		return "", fmt.Errorf("value %q needs quotes", v)
	}
	return v, nil
}

func parseDoubleQuoted(v string) (string, error) {
	var b strings.Builder
	for i := 1; i < len(v); i++ {
		switch v[i] {
		case '"':
			if i != len(v)-1 {
				return "", errors.New("text after the closing quote")
			}
			return b.String(), nil
		case '\\':
			i++
			if i == len(v) || (v[i] != '\\' && v[i] != '"') {
				return "", errors.New(`inside quotes, a backslash is followed by \ or "`)
			}
			b.WriteByte(v[i])
		default:
			b.WriteByte(v[i])
		}
	}
	return "", errors.New("double quote is not closed")
}

func parseList(v string) ([]string, error) {
	inner, ok := strings.CutPrefix(v, "[")
	if ok {
		inner, ok = strings.CutSuffix(inner, "]")
	}
	if !ok {
		return nil, errors.New("must be a list like [git, workflow]")
	}
	if strings.TrimSpace(inner) == "" {
		return nil, nil
	}
	var items []string
	for _, item := range strings.Split(inner, ",") {
		items = append(items, strings.TrimSpace(item))
	}
	return items, nil
}
