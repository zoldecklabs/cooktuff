package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/zoldecklabs/cooktuff/internal/memory"
	"github.com/zoldecklabs/cooktuff/internal/version"
)

func init() {
	memorySubcommands["export"] = memorySubcommand{flags: map[string]flagKind{"output": flagValue}, run: memoryExport}
	memorySubcommands["import"] = memorySubcommand{flags: map[string]flagKind{"dry-run": flagSwitch}, run: memoryImport}
}

// inWorkDir resolves a file name from the command line.
func (c *memoryCall) inWorkDir(name string) string {
	if filepath.IsAbs(name) {
		return name
	}
	return filepath.Join(c.env.WorkDir, name)
}

func memoryExport(c *memoryCall) int {
	if len(c.flags.args) > 0 {
		return c.usage("unexpected argument %q", c.flags.args[0])
	}
	output := c.flags.value("output")
	if c.flags.has("output") && output == "" {
		return c.usage("--output needs a file name, or - for stdout")
	}
	if !c.open() {
		return exitError
	}

	layers := []string{layerShared, layerPersonal}
	if c.layer != "" {
		layers = []string{c.layer}
	}
	var entries []memory.ArchiveEntry
	for _, layer := range layers {
		found, problems, err := c.stores[layer].Export()
		c.report(layer, problems)
		if err != nil {
			return c.fail("%v", err)
		}
		entries = append(entries, found...)
	}

	// The shared layer is <root>/.cooktuff/memory.
	project := filepath.Base(filepath.Dir(filepath.Dir(c.stores[layerShared].Dir)))
	date := c.stores[layerShared].Now().Format(time.DateOnly)
	// The archive is built whole before any file is made, so a failure
	// leaves no partial file behind.
	var archive bytes.Buffer
	info, err := memory.WriteArchive(&archive, memory.ArchiveInfo{CooktuffVersion: version.Version, Project: project, Date: date}, entries)
	if err != nil {
		return c.fail("%v", err)
	}

	// With the archive on stdout, the report goes to stderr.
	report, path, where := c.stdout, "-", "standard output"
	if output == "-" {
		report = c.stderr
		if _, err := c.stdout.Write(archive.Bytes()); err != nil {
			return c.fail("write the archive: %v", err)
		}
	} else {
		if output == "" {
			name := memory.Slug(project)
			if name == "" {
				name = "project"
			}
			output = fmt.Sprintf("cooktuff-memory-%s-%s.tar.gz", name, date)
		}
		path = c.inWorkDir(output)
		where = path
		if err := writeNewFile(path, archive.Bytes()); errors.Is(err, fs.ErrExist) {
			return c.fail("%s already exists; export never overwrites a file", path)
		} else if err != nil {
			return c.fail("write the archive: %v", err)
		}
	}

	if c.flags.has("json") {
		c.stdout = report
		return c.printJSON(struct {
			Path    string         `json:"path"`
			Project string         `json:"project"`
			Date    string         `json:"date"`
			Entries map[string]int `json:"entries"`
		}{path, project, date, info.Entries})
	}
	fmt.Fprintf(report, "exported %s to %s\nshared %d, personal %d\n", entryCount(len(entries)), where, info.Entries[layerShared], info.Entries[layerPersonal])
	return exitOK
}

func entryCount(n int) string {
	if n == 1 {
		return "1 entry"
	}
	return fmt.Sprintf("%d entries", n)
}

// writeNewFile writes a file that must not exist yet. The check and the
// creation are one step, so no file is ever replaced.
func writeNewFile(path string, data []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(path)
	}
	return err
}

// importResult is one archive entry in the output of import.
type importResult struct {
	ID     string `json:"id"`
	Layer  string `json:"layer"`
	Status string `json:"status"`
	// Reason says why the status is clash or invalid.
	Reason string `json:"reason"`
}

// danglingReference is an imported entry whose superseded_by names an
// entry that the layer does not hold.
type danglingReference struct {
	ID           string `json:"id"`
	Layer        string `json:"layer"`
	SupersededBy string `json:"superseded_by"`
}

func memoryImport(c *memoryCall) int {
	if len(c.flags.args) != 1 {
		return c.usage("needs one archive file, or - for stdin")
	}
	if !c.open() {
		return exitError
	}
	var source io.Reader
	if name := c.flags.args[0]; name == "-" {
		if c.env.Stdin == nil || c.env.StdinIsTerminal {
			return c.fail("no archive on stdin")
		}
		source = c.env.Stdin
	} else {
		file, err := os.Open(c.inWorkDir(name))
		if err != nil {
			return c.fail("%v", err)
		}
		defer func() { _ = file.Close() }()
		source = file
	}
	// The whole archive is checked here, before anything is written.
	_, entries, err := memory.ReadArchive(source)
	if err != nil {
		return c.fail("%v", err)
	}

	// First decide what happens to every entry, then write. planned holds
	// the entries to add, by layer and id, in the form the store writes.
	results := []importResult{}
	var adds []memory.Entry
	planned := map[string][]byte{}
	counts := map[memory.ImportStatus]int{}
	for _, archived := range entries {
		layer := archived.Layer
		if c.layer != "" {
			layer = c.layer
		}
		e, status, invalid := c.stores[layer].Check(archived.ID, archived.Data)
		reason := ""
		key := layer + "/" + archived.ID
		switch earlier, twice := planned[key]; {
		case status == memory.ImportInvalid:
			reason = invalid.Error()
		case status == memory.ImportClash:
			reason = "an entry with this id and other content exists"
		case status == memory.ImportAdd && !twice:
			planned[key] = memory.Format(e)
			adds = append(adds, e)
		// With --shared or --personal, two entries of the archive can
		// have one id.
		case status == memory.ImportAdd && bytes.Equal(earlier, memory.Format(e)):
			status = memory.ImportSame
		case status == memory.ImportAdd:
			status, reason = memory.ImportClash, "another entry in the archive has this id and other content"
		}
		counts[status]++
		results = append(results, importResult{ID: archived.ID, Layer: layer, Status: string(status), Reason: reason})
	}

	dangling := []danglingReference{}
	for _, e := range adds {
		if e.SupersededBy == "" {
			continue
		}
		if _, arriving := planned[e.Layer+"/"+e.SupersededBy]; arriving {
			continue
		}
		if present, _ := c.has(e.Layer, e.SupersededBy); !present {
			dangling = append(dangling, danglingReference{ID: e.ID, Layer: e.Layer, SupersededBy: e.SupersededBy})
		}
	}

	dryRun := c.flags.has("dry-run")
	if !dryRun {
		toPersonal := false
		for _, e := range adds {
			if err := c.stores[e.Layer].Add(e); err != nil {
				return c.fail("%v; entries before %s/%s are imported", err, e.Layer, e.ID)
			}
			toPersonal = toPersonal || e.Layer == layerPersonal
		}
		if toPersonal {
			if err := c.describeProject(); err != nil {
				return c.fail("the entries are imported, but: %v", err)
			}
		}
	}

	add, same, clash, invalid := counts[memory.ImportAdd], counts[memory.ImportSame], counts[memory.ImportClash], counts[memory.ImportInvalid]
	if c.flags.has("json") {
		code := c.printJSON(struct {
			DryRun   bool                `json:"dry_run"`
			Entries  []importResult      `json:"entries"`
			Add      int                 `json:"add"`
			Same     int                 `json:"same"`
			Clash    int                 `json:"clash"`
			Invalid  int                 `json:"invalid"`
			Dangling []danglingReference `json:"dangling"`
		}{dryRun, results, add, same, clash, invalid, dangling})
		if code != exitOK {
			return code
		}
	} else {
		at := 0
		for _, r := range results {
			switch {
			case r.Status == string(memory.ImportSame):
			case r.Reason != "":
				fmt.Fprintf(c.stdout, "%s %s/%s: %s\n", r.Status, r.Layer, r.ID, r.Reason)
			default:
				fmt.Fprintf(c.stdout, "%s %s/%s\n", r.Status, r.Layer, r.ID)
				// dangling is in the order of the added entries.
				if at < len(dangling) && dangling[at].ID == r.ID && dangling[at].Layer == r.Layer {
					fmt.Fprintf(c.stdout, "dangling %s/%s: superseded_by names %s, which is not in the %s layer\n", r.Layer, r.ID, dangling[at].SupersededBy, r.Layer)
					at++
				}
			}
		}
		fmt.Fprintf(c.stdout, "add %d, same %d, clash %d, invalid %d\n", add, same, clash, invalid)
		if dryRun {
			fmt.Fprintln(c.stdout, "dry run: nothing written")
		}
	}
	if clash+invalid > 0 {
		return c.fail("%s not imported (clash %d, invalid %d)", entryCount(clash+invalid), clash, invalid)
	}
	return exitOK
}
