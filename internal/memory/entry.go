// Package memory stores project memory as one markdown file per entry.
package memory

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	// MaxDescriptionLength is the most characters a description may have.
	MaxDescriptionLength = 150
	// MaxTags is the most tags an entry may have.
	MaxTags = 20
	// MaxIDLength is the most characters an id may have.
	MaxIDLength = 60
	// LongBodyLength is the body length, in characters, above which an
	// entry is better split.
	LongBodyLength = 4000

	dateLayout = "2006-01-02"
)

// Types lists the entry types.
var Types = []string{"decision", "convention", "fact", "gotcha"}

var (
	idPattern  = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	tagPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
	// Windows keeps these names for devices, with any extension, so a
	// file named after one cannot be made there.
	devicePattern = regexp.MustCompile(`^(con|prn|aux|nul|com[1-9]|lpt[1-9])$`)
)

// Entry is one memory entry.
type Entry struct {
	// ID is the file name without ".md". It never changes.
	ID          string
	Title       string
	Description string
	Type        string
	// Created and Updated are dates, YYYY-MM-DD.
	Created string
	Updated string
	Tags    []string
	// SupersededBy is the id of the entry that replaces this one, or "".
	SupersededBy string
	Body         string

	// Layer names the store the entry was read from. It is not stored.
	Layer string
	// Overrides names the layer whose entry of the same id this one hides,
	// or "". Merge sets it; it is not stored.
	Overrides string
}

// ValidationError reports a value that an entry cannot hold.
type ValidationError struct{ msg string }

func (e *ValidationError) Error() string { return e.msg }

func invalid(format string, args ...any) error {
	return &ValidationError{msg: fmt.Sprintf(format, args...)}
}

// ExistsError reports that an id is already taken.
type ExistsError struct {
	ID string
	// Layer names the store that holds the entry.
	Layer string
	// Title is the existing entry's title, or "" when its file does not parse.
	Title string
}

func (e *ExistsError) Error() string { return fmt.Sprintf("entry %q already exists", e.ID) }

// NearMatchError reports entries that look like the one being saved.
type NearMatchError struct{ Matches []Entry }

func (e *NearMatchError) Error() string { return "similar entries exist" }

// NotFoundError reports an id that names no entry.
type NotFoundError struct {
	ID string
	// Closest holds up to three existing ids that resemble ID.
	Closest []string
}

func (e *NotFoundError) Error() string { return fmt.Sprintf("no entry %q", e.ID) }

func validID(id string) bool {
	return len(id) <= MaxIDLength && idPattern.MatchString(id) && !deviceName(id)
}

// deviceName reports whether an id is a device name on Windows. Such an id
// is refused on every system, so memory can be shared with any teammate.
func deviceName(id string) bool { return devicePattern.MatchString(id) }

// Slug makes an id from a title: lower-case ASCII letters and digits, with
// one hyphen wherever anything else was. It returns "" when the title has
// nothing to make an id from.
func Slug(title string) string {
	var b strings.Builder
	gap := false
	for _, r := range fold(title) {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') {
			gap = true
			continue
		}
		if gap && b.Len() > 0 {
			b.WriteByte('-')
		}
		gap = false
		b.WriteRune(r)
	}
	id := b.String()
	if len(id) > MaxIDLength {
		id = strings.TrimRight(id[:MaxIDLength], "-")
	}
	return id
}

// normalize trims and checks every field except ID and Body.
func (e *Entry) normalize() error {
	e.Title = strings.TrimSpace(e.Title)
	switch {
	case e.Title == "":
		return invalid("title is empty")
	case strings.ContainsFunc(e.Title, unicode.IsControl):
		return invalid("title must be one line")
	}

	e.Description = strings.TrimSpace(e.Description)
	switch n := utf8.RuneCountInString(e.Description); {
	case n == 0:
		return invalid("description is empty")
	case strings.ContainsFunc(e.Description, unicode.IsControl):
		return invalid("description must be one line")
	case n > MaxDescriptionLength:
		return invalid("description is %d characters; the limit is %d", n, MaxDescriptionLength)
	}

	if !slices.Contains(Types, e.Type) {
		return invalid("unknown type %q (types: %s)", e.Type, strings.Join(Types, ", "))
	}
	for name, date := range map[string]string{"created": e.Created, "updated": e.Updated} {
		if _, err := time.Parse(dateLayout, date); err != nil {
			return invalid("%s: %q is not a date like 2026-12-29", name, date)
		}
	}

	var tags []string
	seen := map[string]bool{}
	for _, tag := range e.Tags {
		tag = strings.ToLower(strings.TrimSpace(tag))
		if !tagPattern.MatchString(tag) {
			return invalid("tag %q: a tag is one lower-case word of letters, digits, - and _", tag)
		}
		if seen[tag] {
			continue
		}
		if len(tags) == MaxTags {
			return invalid("an entry has at most %d tags", MaxTags)
		}
		seen[tag] = true
		tags = append(tags, tag)
	}
	e.Tags = tags

	if e.SupersededBy != "" && !validID(e.SupersededBy) {
		return invalid("superseded_by: %q is not an entry id", e.SupersededBy)
	}
	return nil
}

// normalizeBody gives a body Unix line ends and no blank lines around it.
func normalizeBody(body string) string {
	return strings.Trim(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
}
