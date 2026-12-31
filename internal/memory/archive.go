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
	"path/filepath"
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
	// The archive is built whole, so that one too large to read back is
	// refused before any of it is written.
	var archive bytes.Buffer
	zw := gzip.NewWriter(&archive)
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
	if archive.Len() > MaxArchiveBytes {
		return info, fmt.Errorf("write archive: the archive takes more than %s, the most that import reads", mebibytes(MaxArchiveBytes))
	}
	if _, err := w.Write(archive.Bytes()); err != nil {
		return info, fmt.Errorf("write archive: %w", err)
	}
	return info, nil
}

var errArchiveTotal = fmt.Errorf("archive unpacks to more than %s", mebibytes(MaxArchiveTotalBytes))

// ReadArchive reads an archive and checks all of it: the limits, the gzip
// checksum, the kind and the name of every member, the tar end marker, and
// the format version. An archive is not trusted: a member name is never
// used as a path, only split into the layer and the id it must consist of.
// Any failed check is an error, and no entries are returned. The entries
// come back in archive order, their content not yet parsed.
func ReadArchive(r io.Reader) (ArchiveInfo, []ArchiveEntry, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxArchiveBytes+1))
	if err != nil {
		return ArchiveInfo{}, nil, fmt.Errorf("read archive: %w", err)
	}
	if len(data) > MaxArchiveBytes {
		return ArchiveInfo{}, nil, fmt.Errorf("archive is larger than %s", mebibytes(MaxArchiveBytes))
	}
	stream, err := gunzip(data)
	if err != nil {
		return ArchiveInfo{}, nil, err
	}
	source := bytes.NewReader(stream)
	tr := tar.NewReader(source)

	var entries []ArchiveEntry
	var meta []byte
	seen := map[string]bool{}
	// end is where the last member stops in the stream, and total is the
	// content read so far. The stream is limited already; counting the
	// content too keeps the limit when a member reads as more bytes than
	// it takes in the stream.
	end, total := 0, 0
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		// The tar package may refuse an unsafe name itself; the checks
		// below refuse it with a message that names the member.
		if err != nil && (header == nil || !errors.Is(err, tar.ErrInsecurePath)) {
			return ArchiveInfo{}, nil, fmt.Errorf("archive is damaged: %w", err)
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
		tooLarge := fmt.Errorf("archive member %q is larger than %s", header.Name, mebibytes(MaxArchiveEntryBytes))
		if header.Size > MaxArchiveEntryBytes {
			return ArchiveInfo{}, nil, tooLarge
		}
		// The tar reader does not read ahead: the content starts here.
		start := len(stream) - source.Len()
		content, err := io.ReadAll(io.LimitReader(tr, MaxArchiveEntryBytes+1))
		if err != nil {
			return ArchiveInfo{}, nil, fmt.Errorf("archive is damaged: %w", err)
		}
		if len(content) > MaxArchiveEntryBytes {
			return ArchiveInfo{}, nil, tooLarge
		}
		if total += len(content); total > MaxArchiveTotalBytes {
			return ArchiveInfo{}, nil, errArchiveTotal
		}
		// Content is padded to whole blocks of 512 bytes.
		end = start + (len(content)+511)/512*512
		if id == "" {
			meta = content
			continue
		}
		entries = append(entries, ArchiveEntry{Layer: layer, ID: id, Data: content})
	}

	// The tar reader also stops, without an error, where the stream stops
	// between two members, and it reads nothing after the end marker.
	// Only zeros may follow the last member: two blocks or more.
	rest := stream[min(end, len(stream)):]
	if len(bytes.TrimLeft(rest, "\x00")) > 0 {
		return ArchiveInfo{}, nil, errors.New("archive has data after the tar end marker")
	}
	if len(rest) < 1024 {
		return ArchiveInfo{}, nil, errors.New("archive is cut short: the tar end marker is missing")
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

// gunzip unpacks the one gzip member that data must be, up to the unpacked
// limit. It reads to the end of the member, so the checksum and the length
// in the gzip trailer are verified.
func gunzip(data []byte) ([]byte, error) {
	// A bytes.Reader gives single bytes, so the gzip reader takes nothing
	// past the end of the member, and what is left can be counted.
	source := bytes.NewReader(data)
	zr, err := gzip.NewReader(source)
	if err != nil {
		return nil, fmt.Errorf("archive is not a gzip file: %w", err)
	}
	zr.Multistream(false)
	stream, err := io.ReadAll(io.LimitReader(zr, MaxArchiveTotalBytes+1))
	if err != nil {
		return nil, fmt.Errorf("archive is damaged: %w", err)
	}
	if len(stream) > MaxArchiveTotalBytes {
		return nil, errArchiveTotal
	}
	if source.Len() > 0 {
		return nil, errors.New("archive has data after its end")
	}
	return stream, nil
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
		case tar.TypeGNUSparse:
			kind = "a sparse file"
		}
		if kind == "not a regular file" {
			return "", "", fmt.Errorf("archive member %q is %s", name, kind)
		}
		return "", "", fmt.Errorf("archive member %q is %s; only regular files are allowed", name, kind)
	}
	// A sparse file reads as more bytes than it takes in the archive. The
	// newer sparse formats keep the type of a regular file and say so in
	// extended header records.
	for key := range header.PAXRecords {
		if strings.HasPrefix(key, "GNU.sparse.") {
			return "", "", fmt.Errorf("archive member %q is a sparse file; only regular files are allowed", name)
		}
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
	if ok && deviceName(id) {
		return "", "", fmt.Errorf("archive member %q is named after a device on Windows", name)
	}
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
	e.Body = canonicalBody(e.Body)
	if !s.taken(id) {
		return e, ImportAdd, nil
	}
	// A file that is there but is not a readable entry still takes the id.
	existing, err := s.read(id)
	if err != nil {
		return e, ImportClash, nil
	}
	existing.Body = canonicalBody(existing.Body)
	if !bytes.Equal(Format(existing), Format(e)) {
		return e, ImportClash, nil
	}
	return e, ImportSame, nil
}

// canonicalBody returns the body that a file written with it reads back
// as. One pass is not enough: "\r\r\n" becomes "\r\n", which the next
// read turns into "\n", and a "\r" at the end meets the line end that the
// writer adds. Check and Add both use this form, so an entry that was
// imported is the same when it is imported again.
func canonicalBody(body string) string {
	for {
		next := strings.Trim(strings.ReplaceAll(body+"\n", "\r\n", "\n"), "\n")
		if next == body {
			return body
		}
		body = next
	}
}

// Add writes an entry that came from elsewhere, with its id and dates as
// they are. It never replaces a file: a taken id gives an *ExistsError.
func (s Store) Add(e Entry) error { return s.add(e, nil) }

// add is Add. A test passes afterCheck to act between the check of the id
// and the write.
func (s Store) add(e Entry, afterCheck func()) error {
	if !validID(e.ID) {
		return invalid("%q is not an entry id", e.ID)
	}
	if err := e.normalize(); err != nil {
		return err
	}
	e.Body = canonicalBody(e.Body)
	if s.taken(e.ID) {
		return &ExistsError{ID: e.ID, Layer: s.Layer}
	}
	if afterCheck != nil {
		afterCheck()
	}
	// The id can be taken since the check above: the write itself refuses
	// a name that exists.
	err := writeExclusive(s.path(e.ID), Format(e))
	if errors.Is(err, fs.ErrExist) {
		return &ExistsError{ID: e.ID, Layer: s.Layer}
	}
	if err != nil {
		return fmt.Errorf("write entry %s: %w", e.ID, err)
	}
	return nil
}

// writeExclusive writes a file that must not exist. The content goes to a
// temporary file first, as in writeAtomic. A hard link then gives it its
// name, and unlike a rename, a link fails when the name is taken, also by
// a symbolic link.
func writeExclusive(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, err = tmp.Write(data)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), 0o644)
	}
	if err == nil {
		err = os.Link(tmp.Name(), path)
	}
	return err
}

// taken reports whether anything has the file name of the id: an entry, a
// file that does not parse, or a link, which must not be followed and
// written through.
func (s Store) taken(id string) bool {
	_, err := os.Lstat(s.path(id))
	return !errors.Is(err, fs.ErrNotExist)
}
