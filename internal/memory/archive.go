package memory

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"
)

// An archive is a gzip-compressed tar with one member per entry, named
// <layer>/<id>.md, and export.json, which describes the archive.

const (
	// ArchiveVersion is the archive format this package writes and reads.
	ArchiveVersion = 1
	// MaxArchiveBytes is the largest archive, compressed, that is read.
	MaxArchiveBytes = 16 << 20
	// MaxArchiveMembers is the most members an archive may have.
	MaxArchiveMembers = 5000
	// MaxArchiveEntryBytes is the largest size of one member.
	MaxArchiveEntryBytes = 1 << 20
	// MaxArchiveTotalBytes is the most an archive may unpack to.
	MaxArchiveTotalBytes = 32 << 20

	archiveInfoName = "export.json"
)

// ArchiveLayers lists the layer names an archive may hold, in the order
// their entries are written.
var ArchiveLayers = []string{"shared", "personal"}

// ArchiveInfo is the content of export.json.
type ArchiveInfo struct {
	FormatVersion   int    `json:"format_version"`
	CooktuffVersion string `json:"cooktuff_version"`
	Project         string `json:"project"`
	// Date is the day of the export, YYYY-MM-DD.
	Date string `json:"date"`
	// Entries is the number of entries of each layer.
	Entries map[string]int `json:"entries"`
}

// ArchiveEntry is the file of one entry, as stored.
type ArchiveEntry struct {
	Layer string
	ID    string
	Data  []byte
}

// Export returns the file of every entry, ordered by id. A file that is not
// a readable entry, or is too large for an archive, is returned as a problem.
func (s Store) Export() ([]ArchiveEntry, []Problem, error) {
	names, err := s.files()
	if err != nil {
		return nil, nil, err
	}
	var entries []ArchiveEntry
	var problems []Problem
	for _, name := range names {
		id := strings.TrimSuffix(name, extension)
		if !validID(id) {
			problems = append(problems, Problem{File: name, Err: errors.New("the file name is not an entry id")})
			continue
		}
		data, err := os.ReadFile(s.path(id))
		if err == nil {
			_, err = Parse(data)
		}
		if err == nil && len(data) > MaxArchiveEntryBytes {
			err = fmt.Errorf("the file is larger than %s, the most an archive holds for one entry", mebibytes(MaxArchiveEntryBytes))
		}
		if err != nil {
			problems = append(problems, Problem{File: name, Err: err})
			continue
		}
		entries = append(entries, ArchiveEntry{Layer: s.Layer, ID: id, Data: data})
	}
	slices.SortFunc(entries, func(a, b ArchiveEntry) int { return strings.Compare(a.ID, b.ID) })
	return entries, problems, nil
}

// WriteArchive writes an archive of the entries and returns info with the
// format version and the entry counts filled in. The same info and entries
// give the same bytes: the members are ordered by layer and id, and nothing
// in a header comes from the machine.
func WriteArchive(w io.Writer, info ArchiveInfo, entries []ArchiveEntry) (ArchiveInfo, error) {
	date, err := time.Parse(dateLayout, info.Date)
	if err != nil {
		return info, fmt.Errorf("write archive: date %q is not a date like 2026-12-29", info.Date)
	}
	info.FormatVersion = ArchiveVersion
	info.Entries = map[string]int{}
	for _, layer := range ArchiveLayers {
		info.Entries[layer] = 0
	}
	entries = slices.Clone(entries)
	slices.SortStableFunc(entries, func(a, b ArchiveEntry) int {
		if a.Layer != b.Layer {
			return slices.Index(ArchiveLayers, a.Layer) - slices.Index(ArchiveLayers, b.Layer)
		}
		return strings.Compare(a.ID, b.ID)
	})

	// The limits of ReadArchive hold here too, so every archive that is
	// written can be read back.
	total := 0
	for _, e := range entries {
		if !slices.Contains(ArchiveLayers, e.Layer) || !validID(e.ID) {
			return info, fmt.Errorf("write archive: %s/%s is not a layer and an entry id", e.Layer, e.ID)
		}
		info.Entries[e.Layer]++
		total += len(e.Data)
	}
	if len(entries) >= MaxArchiveMembers {
		return info, fmt.Errorf("write archive: %d entries, and an archive holds fewer than %d", len(entries), MaxArchiveMembers)
	}
	// Each member also takes a header and padding, at most 1024 bytes.
	if total+1024*(len(entries)+2) > MaxArchiveTotalBytes {
		return info, fmt.Errorf("write archive: the entries take more than %s", mebibytes(MaxArchiveTotalBytes))
	}

	meta, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return info, fmt.Errorf("write archive: %w", err)
	}
	zw := gzip.NewWriter(w)
	tw := tar.NewWriter(zw)
	member := func(name string, data []byte) error {
		header := &tar.Header{Typeflag: tar.TypeReg, Name: name, Size: int64(len(data)), Mode: 0o644, ModTime: date, Format: tar.FormatUSTAR}
		if err := tw.WriteHeader(header); err != nil {
			return err
		}
		_, err := tw.Write(data)
		return err
	}
	err = member(archiveInfoName, append(meta, '\n'))
	for _, e := range entries {
		if err == nil {
			err = member(e.Layer+"/"+e.ID+extension, e.Data)
		}
	}
	if err == nil {
		err = tw.Close()
	}
	if err == nil {
		err = zw.Close()
	}
	if err != nil {
		return info, fmt.Errorf("write archive: %w", err)
	}
	return info, nil
}

var errArchiveTotal = fmt.Errorf("archive unpacks to more than %s", mebibytes(MaxArchiveTotalBytes))

// cappedReader fails once more than left bytes were read through it. It
// stops an archive that is small on disk and huge unpacked.
type cappedReader struct {
	r    io.Reader
	left int
}

func (c *cappedReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if c.left -= n; c.left < 0 {
		return n, errArchiveTotal
	}
	return n, err
}

// ReadArchive reads an archive and checks all of it: the limits, the kind
// and the name of every member, and the format version. An archive is not
// trusted: a member name is never used as a path, only split into the layer
// and the id it must consist of. Any failed check is an error, and no
// entries are returned. The entries come back in archive order, their
// content not yet parsed.
func ReadArchive(r io.Reader) (ArchiveInfo, []ArchiveEntry, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxArchiveBytes+1))
	if err != nil {
		return ArchiveInfo{}, nil, fmt.Errorf("read archive: %w", err)
	}
	if len(data) > MaxArchiveBytes {
		return ArchiveInfo{}, nil, fmt.Errorf("archive is larger than %s", mebibytes(MaxArchiveBytes))
	}
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return ArchiveInfo{}, nil, fmt.Errorf("archive is not a gzip file: %w", err)
	}
	tr := tar.NewReader(&cappedReader{r: zr, left: MaxArchiveTotalBytes})

	var entries []ArchiveEntry
	var meta []byte
	seen := map[string]bool{}
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		// The tar package may refuse an unsafe name itself; the checks
		// below refuse it with a message that names the member.
		if err != nil && (header == nil || !errors.Is(err, tar.ErrInsecurePath)) {
			if errors.Is(err, errArchiveTotal) {
				return ArchiveInfo{}, nil, errArchiveTotal
			}
			return ArchiveInfo{}, nil, fmt.Errorf("read archive: %w", err)
		}
		if len(seen) == MaxArchiveMembers {
			return ArchiveInfo{}, nil, fmt.Errorf("archive has more than %d members", MaxArchiveMembers)
		}
		layer, id, err := archiveMember(header)
		if err != nil {
			return ArchiveInfo{}, nil, err
		}
		if seen[header.Name] {
			return ArchiveInfo{}, nil, fmt.Errorf("archive member %q appears twice", header.Name)
		}
		seen[header.Name] = true
		if header.Size > MaxArchiveEntryBytes {
			return ArchiveInfo{}, nil, fmt.Errorf("archive member %q is larger than %s", header.Name, mebibytes(MaxArchiveEntryBytes))
		}
		content, err := io.ReadAll(io.LimitReader(tr, MaxArchiveEntryBytes))
		if errors.Is(err, errArchiveTotal) {
			return ArchiveInfo{}, nil, errArchiveTotal
		}
		if err != nil {
			return ArchiveInfo{}, nil, fmt.Errorf("read archive: %w", err)
		}
		if id == "" {
			meta = content
			continue
		}
		entries = append(entries, ArchiveEntry{Layer: layer, ID: id, Data: content})
	}

	if !seen[archiveInfoName] {
		return ArchiveInfo{}, nil, fmt.Errorf("archive has no %s: it was not made by cooktuff memory export", archiveInfoName)
	}
	var info ArchiveInfo
	if err := json.Unmarshal(meta, &info); err != nil {
		return ArchiveInfo{}, nil, fmt.Errorf("archive: %s is not valid: %w", archiveInfoName, err)
	}
	if info.FormatVersion != ArchiveVersion {
		return ArchiveInfo{}, nil, fmt.Errorf("archive format version %d is not supported; this cooktuff reads version %d", info.FormatVersion, ArchiveVersion)
	}
	return info, entries, nil
}

// archiveMember checks the kind and the name of one member. It returns the
// layer and the id of an entry, or two empty strings for export.json.
func archiveMember(header *tar.Header) (layer, id string, err error) {
	name := header.Name
	if header.Typeflag != tar.TypeReg {
		kind := "not a regular file"
		switch header.Typeflag {
		case tar.TypeSymlink:
			kind = "a symbolic link"
		case tar.TypeLink:
			kind = "a hard link"
		case tar.TypeChar, tar.TypeBlock:
			kind = "a device"
		case tar.TypeDir:
			kind = "a folder"
		}
		if kind == "not a regular file" {
			return "", "", fmt.Errorf("archive member %q is %s", name, kind)
		}
		return "", "", fmt.Errorf("archive member %q is %s; only regular files are allowed", name, kind)
	}
	switch {
	case strings.Contains(name, `\`):
		return "", "", fmt.Errorf("archive member %q has a backslash in its name", name)
	case strings.HasPrefix(name, "/"):
		return "", "", fmt.Errorf("archive member %q has an absolute name", name)
	case slices.Contains(strings.Split(name, "/"), ".."):
		return "", "", fmt.Errorf("archive member %q has .. in its name", name)
	case name == archiveInfoName:
		return "", "", nil
	}
	layer, file, _ := strings.Cut(name, "/")
	if !slices.Contains(ArchiveLayers, layer) {
		return "", "", fmt.Errorf("archive member %q is not in shared/ or personal/", name)
	}
	// What follows the layer must be the whole file name: an id has no
	// slash and no dot, so no folder and no hidden file passes.
	id, ok := strings.CutSuffix(file, extension)
	if !ok || !validID(id) {
		return "", "", fmt.Errorf("archive member %q is not named <id>%s", name, extension)
	}
	return layer, id, nil
}

func mebibytes(n int) string { return fmt.Sprintf("%d MiB", n>>20) }

// ImportStatus says what importing one entry does.
type ImportStatus string

// The import statuses.
const (
	// ImportAdd: the id is free, and the entry can be written.
	ImportAdd ImportStatus = "add"
	// ImportSame: the store holds an entry with this id and this content.
	ImportSame ImportStatus = "same"
	// ImportClash: the id is taken by other content.
	ImportClash ImportStatus = "clash"
	// ImportInvalid: the content is not a valid entry.
	ImportInvalid ImportStatus = "invalid"
)

// Check says what importing data as the entry id would do, and writes
// nothing. It returns the parsed entry unless the status is ImportInvalid;
// then the error says why. Two entries are the same when they are equal in
// the form the store writes, so line ends and quoting do not make a clash.
func (s Store) Check(id string, data []byte) (Entry, ImportStatus, error) {
	if !validID(id) {
		return Entry{}, ImportInvalid, invalid("%q is not an entry id", id)
	}
	e, err := Parse(data)
	if err != nil {
		return Entry{}, ImportInvalid, err
	}
	e.ID, e.Layer = id, s.Layer
	if !s.taken(id) {
		return e, ImportAdd, nil
	}
	// A file that is there but is not a readable entry still takes the id.
	if existing, err := s.read(id); err != nil || !bytes.Equal(Format(existing), Format(e)) {
		return e, ImportClash, nil
	}
	return e, ImportSame, nil
}

// Add writes an entry that came from elsewhere, with its id and dates as
// they are. It never replaces a file: a taken id gives an *ExistsError.
func (s Store) Add(e Entry) error {
	if !validID(e.ID) {
		return invalid("%q is not an entry id", e.ID)
	}
	if err := e.normalize(); err != nil {
		return err
	}
	e.Body = normalizeBody(e.Body)
	if s.taken(e.ID) {
		return &ExistsError{ID: e.ID, Layer: s.Layer}
	}
	return s.write(e)
}

// taken reports whether anything has the file name of the id: an entry, a
// file that does not parse, or a link, which must not be followed and
// written through.
func (s Store) taken(id string) bool {
	_, err := os.Lstat(s.path(id))
	return !errors.Is(err, fs.ErrNotExist)
}
