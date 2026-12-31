package memory

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const extension = ".md"

// MaxEntrySize is the most bytes an entry file may have. It is far above
// LongBodyLength, so no entry a person would write comes near it; it only
// keeps a command from reading a huge file into memory.
const MaxEntrySize = 256 << 10

var (
	errNotRegular = errors.New("not a regular file")
	errTooLarge   = errors.New("larger than 256 KiB")
)

// readEntryFile returns the content of the entry file at path. A memory
// folder may come from a repository nobody checked, and git stores links, so
// the file must be a regular file itself: a link is not followed, and a
// device or a pipe, which could block or never end, is never opened.
func readEntryFile(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errNotRegular
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close() //nolint:errcheck // the file is only read
	// The file may have been replaced since Lstat looked at it.
	if info, err = f.Stat(); err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errNotRegular
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxEntrySize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxEntrySize {
		return nil, errTooLarge
	}
	return data, nil
}

// fits refuses an entry whose file readEntryFile would refuse.
func fits(e Entry) error {
	if n := len(Format(e)); n > MaxEntrySize {
		return invalid("entry is %d KiB; the limit is %d KiB", n>>10, MaxEntrySize>>10)
	}
	return nil
}

// Store reads and writes the entries of one folder.
type Store struct {
	// Dir is the folder that holds the entry files. It need not exist yet.
	Dir string
	// Now is the clock that dates entries.
	Now func() time.Time
	// Layer is a name for this folder, copied into every entry read from
	// it. It may be empty.
	Layer string
}

// Problem is a file in the folder that is not a readable entry.
type Problem struct {
	// File is the file name inside the folder.
	File string
	Err  error
}

func (s Store) path(id string) string { return filepath.Join(s.Dir, id+extension) }

func (s Store) today() string { return s.Now().Format(dateLayout) }

// files returns the names of the entry files, sorted. Hidden files, such as
// a temporary file of a write in progress, are not entries.
func (s Store) files() ([]string, error) {
	list, err := os.ReadDir(s.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read memory folder: %w", err)
	}
	var names []string
	for _, f := range list {
		name := f.Name()
		if !f.IsDir() && strings.HasSuffix(name, extension) && !strings.HasPrefix(name, ".") {
			names = append(names, name)
		}
	}
	return names, nil
}

// All returns every entry, ordered by id. A file that is not a readable
// entry is left alone and returned as a problem.
func (s Store) All() ([]Entry, []Problem, error) {
	names, err := s.files()
	if err != nil {
		return nil, nil, err
	}
	var entries []Entry
	var problems []Problem
	for _, name := range names {
		id := strings.TrimSuffix(name, extension)
		if !validID(id) {
			problems = append(problems, Problem{File: name, Err: errors.New("the file name is not an entry id")})
			continue
		}
		e, err := s.read(id)
		if err != nil {
			problems = append(problems, Problem{File: name, Err: err})
			continue
		}
		entries = append(entries, e)
	}
	return entries, problems, nil
}

func (s Store) read(id string) (Entry, error) {
	data, err := readEntryFile(s.path(id))
	if err != nil {
		return Entry{}, err
	}
	e, err := Parse(data)
	if err != nil {
		return Entry{}, err
	}
	e.ID, e.Layer = id, s.Layer
	return e, nil
}

// Get returns one entry. An id that names no entry gives a *NotFoundError.
func (s Store) Get(id string) (Entry, error) {
	if validID(id) {
		e, err := s.read(id)
		if err == nil {
			return e, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return Entry{}, fmt.Errorf("%s: %w", s.path(id), err)
		}
	}
	names, err := s.files()
	if err != nil {
		return Entry{}, err
	}
	for i, name := range names {
		names[i] = strings.TrimSuffix(name, extension)
	}
	return Entry{}, &NotFoundError{ID: id, Closest: closest(names, id)}
}

// SaveInput describes a new entry.
type SaveInput struct {
	Title       string
	Description string
	Type        string
	Tags        []string
	Body        string
	// Supersedes is the id of an entry the new one replaces, or "".
	Supersedes string
	// Force saves even when similar entries exist.
	Force bool
	// Others holds the entries of other layers. They are checked for
	// similar entries too, and never written.
	Others []Entry
}

// Save writes a new entry and returns it. It refuses with an *ExistsError
// when the id is taken and, unless forced, with a *NearMatchError when live
// entries look like the new one. Either way nothing is written.
func (s Store) Save(in SaveInput) (Entry, []Problem, error) {
	today := s.today()
	e := Entry{
		Title:       in.Title,
		Description: in.Description,
		Type:        in.Type,
		Created:     today,
		Updated:     today,
		Tags:        in.Tags,
		Body:        normalizeBody(in.Body),
		Layer:       s.Layer,
	}
	if err := e.normalize(); err != nil {
		return Entry{}, nil, err
	}
	if err := fits(e); err != nil {
		return Entry{}, nil, err
	}
	if e.ID = Slug(e.Title); e.ID == "" {
		return Entry{}, nil, invalid("title %q has no ASCII letters or digits to make an id from", e.Title)
	}
	if deviceName(e.ID) {
		return Entry{}, nil, invalid("title %q gives the id %q, which is a device name on Windows; choose another title", e.Title, e.ID)
	}
	if in.Supersedes != "" && !validID(in.Supersedes) {
		return Entry{}, nil, invalid("--supersedes: %q is not an entry id", in.Supersedes)
	}

	switch existing, err := s.read(e.ID); {
	case err == nil:
		return Entry{}, nil, &ExistsError{ID: e.ID, Layer: s.Layer, Title: existing.Title}
	case !errors.Is(err, fs.ErrNotExist):
		// The file is there but is not a readable entry: still taken.
		return Entry{}, nil, &ExistsError{ID: e.ID, Layer: s.Layer}
	}

	var old Entry
	if in.Supersedes != "" {
		var err error
		if old, err = s.Get(in.Supersedes); err != nil {
			return Entry{}, nil, err
		}
	}
	entries, problems, err := s.All()
	if err != nil {
		return Entry{}, nil, err
	}
	if !in.Force {
		// The entry being replaced is in this layer, so only here is its
		// id left out.
		near := nearMatches(entries, e.Title, e.Description, in.Supersedes)
		if near = append(near, nearMatches(in.Others, e.Title, e.Description, "")...); len(near) > 0 {
			SortNewest(near)
			return Entry{}, problems, &NearMatchError{Matches: near}
		}
	}

	if err := s.write(e); err != nil {
		return Entry{}, problems, err
	}
	if in.Supersedes != "" {
		old.SupersededBy = e.ID
		if err := s.write(old); err != nil {
			return Entry{}, problems, fmt.Errorf("entry %s is saved, but marking %s as superseded failed: %w", e.ID, old.ID, err)
		}
	}
	return e, problems, nil
}

// UpdateInput holds the fields to change. A nil field is left as it is.
type UpdateInput struct {
	Title       *string
	Description *string
	Type        *string
	// Tags replaces the whole list. An empty list clears it.
	Tags *[]string
	Body *string
}

// Update changes the given fields of an entry, dates the change, and returns
// the entry. The id stays, even when the title changes.
func (s Store) Update(id string, in UpdateInput) (Entry, error) {
	if in.Title == nil && in.Description == nil && in.Type == nil && in.Tags == nil && in.Body == nil {
		return Entry{}, invalid("nothing to change")
	}
	e, err := s.Get(id)
	if err != nil {
		return Entry{}, err
	}
	if in.Title != nil {
		e.Title = *in.Title
	}
	if in.Description != nil {
		e.Description = *in.Description
	}
	if in.Type != nil {
		e.Type = *in.Type
	}
	if in.Tags != nil {
		e.Tags = *in.Tags
	}
	if in.Body != nil {
		e.Body = normalizeBody(*in.Body)
	}
	e.Updated = s.today()
	if err := e.normalize(); err != nil {
		return Entry{}, err
	}
	if err := s.write(e); err != nil {
		return Entry{}, err
	}
	return e, nil
}

// Remove deletes an entry. Entries that named it in superseded_by are live
// again: the field is cleared in them and their ids are returned.
func (s Store) Remove(id string) (cleared []string, problems []Problem, err error) {
	if _, err := s.Get(id); err != nil {
		return nil, nil, err
	}
	entries, problems, err := s.All()
	if err != nil {
		return nil, nil, err
	}
	if err := os.Remove(s.path(id)); err != nil {
		return nil, problems, fmt.Errorf("remove entry: %w", err)
	}
	for _, e := range entries {
		if e.SupersededBy != id {
			continue
		}
		e.SupersededBy = ""
		if err := s.write(e); err != nil {
			return cleared, problems, fmt.Errorf("entry %s is removed, but clearing superseded_by in %s failed: %w", id, e.ID, err)
		}
		cleared = append(cleared, e.ID)
	}
	return cleared, problems, nil
}

func (s Store) write(e Entry) error {
	if err := fits(e); err != nil {
		return err
	}
	if err := writeAtomic(s.path(e.ID), Format(e)); err != nil {
		return fmt.Errorf("write entry %s: %w", e.ID, err)
	}
	return nil
}

// writeAtomic writes through a temporary file in the same folder, so a
// reader sees the old content or the new, never part of a file.
func writeAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		// CreateTemp makes a private file; entries are meant to be shared.
		err = os.Chmod(tmp.Name(), 0o644)
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}
