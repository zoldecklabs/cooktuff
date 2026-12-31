package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zoldecklabs/cooktuff/internal/config"
	"github.com/zoldecklabs/cooktuff/internal/memory"
)

func init() {
	register(command{
		name:    "memory",
		summary: "Save and find project memory",
		run:     runMemory,
	})
}

const memoryUsage = `Usage: cooktuff memory <subcommand>

Subcommands:
  save --title <t> --description <d> --type <type> [--tag <tag>]... [--supersedes <id>] [--body <text>] [--force]
  list [--type <type>] [--tag <tag>] [--all]
  search <words...> [--type <type>] [--tag <tag>] [--all]
  show <id>
  update <id> [--title <t>] [--description <d>] [--type <type>] [--tag <tag>]... [--no-tags] [--body <text>]
  remove <id>
  export [--output <file>]
  import <file> [--dry-run]

Types: decision, convention, fact, gotcha.
The body of save and update comes from --body, or from stdin when --body is absent.
export writes a .tar.gz archive and import reads one; - as the file means stdout or stdin.
Memory has two layers: shared (in the repository) and personal (on this machine).
Every subcommand accepts --shared or --personal to pick one layer, and --json.
`

const (
	layerShared   = "shared"
	layerPersonal = "personal"

	listLimit   = 200
	searchLimit = 20
)

// memorySubcommand is one `cooktuff memory` subcommand: the flags it takes
// besides the ones every subcommand takes, and what it does.
type memorySubcommand struct {
	flags map[string]flagKind
	run   func(c *memoryCall) int
}

var memorySubcommands = map[string]memorySubcommand{
	"save": {
		flags: map[string]flagKind{
			"title": flagValue, "description": flagValue, "type": flagValue, "tag": flagList,
			"supersedes": flagValue, "body": flagValue, "force": flagSwitch,
		},
		run: memorySave,
	},
	"list":   {flags: map[string]flagKind{"type": flagValue, "tag": flagValue, "all": flagSwitch}, run: memoryList},
	"search": {flags: map[string]flagKind{"type": flagValue, "tag": flagValue, "all": flagSwitch}, run: memorySearch},
	"show":   {run: memoryShow},
	"update": {
		flags: map[string]flagKind{
			"title": flagValue, "description": flagValue, "type": flagValue, "tag": flagList,
			"no-tags": flagSwitch, "body": flagValue,
		},
		run: memoryUpdate,
	},
	"remove": {run: memoryRemove},
}

func runMemory(args []string, env Env, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprint(stdout, memoryUsage)
		return exitOK
	}
	sub, ok := memorySubcommands[args[0]]
	if !ok {
		fmt.Fprintf(stderr, "cooktuff: memory: unknown subcommand %q\n\n%s", args[0], memoryUsage)
		return exitUsage
	}
	c := &memoryCall{name: args[0], env: env, stdout: stdout, stderr: stderr}

	kinds := map[string]flagKind{"json": flagSwitch, layerShared: flagSwitch, layerPersonal: flagSwitch}
	for name, kind := range sub.flags {
		kinds[name] = kind
	}
	var err error
	if c.flags, err = parseFlags(args[1:], kinds); err != nil {
		return c.usage("%v", err)
	}
	if c.flags.has(layerShared) && c.flags.has(layerPersonal) {
		return c.usage("--shared and --personal cannot be used together")
	}
	for _, name := range []string{layerShared, layerPersonal} {
		if c.flags.has(name) {
			c.layer = name
		}
	}
	return sub.run(c)
}

// memoryCall is one run of a memory subcommand.
type memoryCall struct {
	name   string
	flags  flagSet
	env    Env
	stdout io.Writer
	stderr io.Writer

	// layer is the layer the command line asks for, or "".
	layer string
	// preferred is the layer the configuration prefers.
	preferred string
	stores    map[string]memory.Store
	// describeProject writes the file that says which project the
	// personal folder belongs to.
	describeProject func() error
}

func (c *memoryCall) usage(format string, args ...any) int {
	fmt.Fprintf(c.stderr, "cooktuff: memory %s: %s\n", c.name, fmt.Sprintf(format, args...))
	return exitUsage
}

func (c *memoryCall) fail(format string, args ...any) int {
	fmt.Fprintf(c.stderr, "cooktuff: memory %s: %s\n", c.name, fmt.Sprintf(format, args...))
	return exitError
}

// failWith reports an error from the memory package with the exit code its
// kind calls for.
func (c *memoryCall) failWith(err error) int {
	var invalid *memory.ValidationError
	var missing *memory.NotFoundError
	switch {
	case errors.As(err, &invalid):
		return c.usage("%v", err)
	case errors.As(err, &missing) && len(missing.Closest) > 0:
		return c.fail("%v; closest: %s", err, strings.Join(missing.Closest, ", "))
	}
	return c.fail("%v", err)
}

func (c *memoryCall) printJSON(v any) int {
	encoder := json.NewEncoder(c.stdout)
	// The reader is an agent, not a browser: <, > and & stay as they are.
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(v); err != nil {
		return c.fail("write result: %v", err)
	}
	return exitOK
}

// open finds the project and its two memory folders. It reports why when it
// cannot.
func (c *memoryCall) open() bool {
	paths := config.Paths{
		Global:  config.GlobalFile(c.env.AppDir),
		Project: config.FindProject(c.env.WorkDir),
	}
	if paths.Project == "" {
		fmt.Fprintf(c.stderr, "cooktuff: memory needs a project: no .cooktuff/config.toml found in %s or its parents\n", c.env.WorkDir)
		return false
	}
	cfg, err := config.Load(paths)
	if err != nil {
		fmt.Fprintf(c.stderr, "cooktuff: %v\n", err)
		return false
	}
	c.preferred = layerPersonal
	if cfg.Memory.Location == config.MemoryRepo {
		c.preferred = layerShared
	}
	// The project config is <root>/.cooktuff/config.toml.
	configDir := filepath.Dir(paths.Project)
	root := filepath.Dir(configDir)

	run := c.env.RunProgram
	if run == nil {
		run = runProgram
	}
	// One project reached through a symlink must not get a second folder.
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	// A project that git cannot describe is told apart by its path.
	remote, prefix := "", ""
	if out, err := run("git", "-C", root, "config", "--get", "remote.origin.url"); err == nil {
		remote = strings.TrimSpace(out)
	}
	if remote != "" {
		if out, err := run("git", "-C", root, "rev-parse", "--show-prefix"); err == nil {
			prefix = strings.TrimSpace(out)
		}
	}
	personalDir := filepath.Join(c.env.AppDir, "memory", memory.ProjectKey(root, remote, prefix))

	now := c.env.Now
	if now == nil {
		now = time.Now
	}
	c.stores = map[string]memory.Store{
		layerShared:   {Dir: filepath.Join(configDir, "memory"), Now: now, Layer: layerShared},
		layerPersonal: {Dir: personalDir, Now: now, Layer: layerPersonal},
	}
	c.describeProject = func() error { return memory.WriteProjectInfo(personalDir, root, remote) }
	return true
}

func otherLayer(layer string) string {
	if layer == layerShared {
		return layerPersonal
	}
	return layerShared
}

// read returns the entries of one layer and reports its unreadable files.
func (c *memoryCall) read(layer string) ([]memory.Entry, error) {
	entries, problems, err := c.stores[layer].All()
	c.report(layer, problems)
	return entries, err
}

func (c *memoryCall) report(layer string, problems []memory.Problem) {
	for _, p := range problems {
		fmt.Fprintf(c.stderr, "cooktuff: memory: skipped %s: %v\n", filepath.Join(c.stores[layer].Dir, p.File), p.Err)
	}
}

// visible returns what list and search look at: the asked layer, or both
// with the preferred layer winning an id that both hold.
func (c *memoryCall) visible() ([]memory.Entry, error) {
	if c.layer != "" {
		return c.read(c.layer)
	}
	preferred, err := c.read(c.preferred)
	if err != nil {
		return nil, err
	}
	other, err := c.read(otherLayer(c.preferred))
	if err != nil {
		return nil, err
	}
	return memory.Merge(preferred, other), nil
}

// has reports whether a layer holds a file for the id, readable or not.
func (c *memoryCall) has(layer, id string) (bool, []string) {
	_, err := c.stores[layer].Get(id)
	var missing *memory.NotFoundError
	if errors.As(err, &missing) {
		return false, missing.Closest
	}
	return true, nil
}

// locate picks the layer an id lives in, for commands that act on one
// entry. ambiguous is the answer when both layers hold the id and the
// command line names none.
func (c *memoryCall) locate(id string, ambiguous func() (string, int)) (layer string, code int) {
	if c.layer != "" {
		return c.layer, exitOK
	}
	inPreferred, closest := c.has(c.preferred, id)
	inOther, more := c.has(otherLayer(c.preferred), id)
	switch {
	case inPreferred && inOther:
		return ambiguous()
	case inPreferred:
		return c.preferred, exitOK
	case inOther:
		return otherLayer(c.preferred), exitOK
	}
	for _, id := range more {
		if !slices.Contains(closest, id) {
			closest = append(closest, id)
		}
	}
	return "", c.failWith(&memory.NotFoundError{ID: id, Closest: closest[:min(len(closest), 3)]})
}

// needLayerFlag is the answer of update and remove to an id in both layers.
func (c *memoryCall) needLayerFlag(id string) func() (string, int) {
	return func() (string, int) {
		return "", c.fail("entry %q is in both layers; add --shared or --personal", id)
	}
}

// body returns the entry body from --body, or from stdin when nobody types
// it.
func (c *memoryCall) body() (text string, fromFlag bool, err error) {
	if c.flags.has("body") {
		return c.flags.value("body"), true, nil
	}
	if c.env.Stdin == nil || c.env.StdinIsTerminal {
		return "", false, nil
	}
	data, err := io.ReadAll(c.env.Stdin)
	if err != nil {
		return "", false, fmt.Errorf("read the body from stdin: %w", err)
	}
	return string(data), false, nil
}

func (c *memoryCall) warnLongBody(e memory.Entry) {
	if n := utf8.RuneCountInString(e.Body); n > memory.LongBodyLength {
		fmt.Fprintf(c.stderr, "cooktuff: memory: body is %d characters, over %d; consider splitting the entry\n", n, memory.LongBodyLength)
	}
}

// filter reads --type, --tag and --all.
func (c *memoryCall) filter() (memory.Filter, error) {
	f := memory.Filter{Type: c.flags.value("type"), Tag: strings.ToLower(c.flags.value("tag")), All: c.flags.has("all")}
	if c.flags.has("type") && !slices.Contains(memory.Types, f.Type) {
		return f, fmt.Errorf("unknown type %q (types: %s)", f.Type, strings.Join(memory.Types, ", "))
	}
	return f, nil
}

// memorySummary is an entry in the output of list and search.
type memorySummary struct {
	ID           string   `json:"id"`
	Layer        string   `json:"layer"`
	Type         string   `json:"type"`
	Description  string   `json:"description"`
	Updated      string   `json:"updated"`
	Tags         []string `json:"tags"`
	SupersededBy string   `json:"superseded_by"`
	Overrides    string   `json:"overrides"`
}

func summarize(e memory.Entry) memorySummary {
	return memorySummary{
		ID: e.ID, Layer: e.Layer, Type: e.Type, Description: e.Description, Updated: e.Updated,
		Tags: tagList(e.Tags), SupersededBy: e.SupersededBy, Overrides: e.Overrides,
	}
}

// tagList makes sure an entry without tags is [] in JSON, not null.
func tagList(tags []string) []string {
	if tags == nil {
		return []string{}
	}
	return tags
}

func memoryLine(e memory.Entry) string {
	line := fmt.Sprintf("%s %s %s %s", e.ID, e.Layer, e.Type, e.Description)
	if e.SupersededBy != "" {
		line += " (superseded by " + e.SupersededBy + ")"
	}
	if e.Overrides != "" {
		line += " (overrides " + e.Overrides + ")"
	}
	return line
}

func memorySave(c *memoryCall) int {
	if len(c.flags.args) > 0 {
		return c.usage("unexpected argument %q", c.flags.args[0])
	}
	for _, name := range []string{"title", "description", "type"} {
		if !c.flags.has(name) {
			return c.usage("--%s is required", name)
		}
	}
	if !c.open() {
		return exitError
	}
	body, _, err := c.body()
	if err != nil {
		return c.fail("%v", err)
	}
	layer := c.layer
	if layer == "" {
		layer = c.preferred
	}
	other := otherLayer(layer)
	in := memory.SaveInput{
		Title:       c.flags.value("title"),
		Description: c.flags.value("description"),
		Type:        c.flags.value("type"),
		Tags:        c.flags.values["tag"],
		Body:        body,
		Supersedes:  c.flags.value("supersedes"),
		Force:       c.flags.has("force"),
	}

	if in.Supersedes != "" {
		// A shared entry must not point at one teammates cannot see, and
		// a personal one cannot mark a shared entry as replaced.
		here, _ := c.has(layer, in.Supersedes)
		if there, _ := c.has(other, in.Supersedes); !here && there {
			return c.fail("entry %q is in the %s layer and the new entry goes to the %s layer; --supersedes needs both in one layer", in.Supersedes, other, layer)
		}
	}
	if in.Others, err = c.read(other); err != nil {
		return c.fail("%v", err)
	}
	id := memory.Slug(in.Title)
	if taken, _ := c.has(layer, id); !taken && !in.Force && id != "" {
		if there, _ := c.has(other, id); there {
			title := ""
			if e, err := c.stores[other].Get(id); err == nil {
				title = " (" + e.Title + ")"
			}
			return c.fail("entry %q already exists in the %s layer%s; use memory update, or re-run with --force to also save it in the %s layer", id, other, title, layer)
		}
	}

	e, problems, err := c.stores[layer].Save(in)
	c.report(layer, problems)
	var exists *memory.ExistsError
	var near *memory.NearMatchError
	switch {
	case errors.As(err, &exists):
		title := ""
		if exists.Title != "" {
			title = " (" + exists.Title + ")"
		}
		return c.fail("entry %q already exists in the %s layer%s; use memory update", exists.ID, layer, title)
	case errors.As(err, &near):
		fmt.Fprintf(c.stderr, "cooktuff: memory save: similar entries exist:\n")
		for _, match := range near.Matches {
			fmt.Fprintf(c.stderr, "  %s\n", memoryLine(match))
		}
		fmt.Fprint(c.stderr, "re-run with --force if the new entry is different, or use memory update to change one\n")
		return exitError
	case err != nil:
		return c.failWith(err)
	}
	if layer == layerPersonal {
		if err := c.describeProject(); err != nil {
			return c.fail("entry %s is saved, but: %v", e.ID, err)
		}
	}
	c.warnLongBody(e)

	if c.flags.has("json") {
		return c.printJSON(struct {
			ID         string `json:"id"`
			Layer      string `json:"layer"`
			Supersedes string `json:"supersedes"`
		}{e.ID, layer, in.Supersedes})
	}
	fmt.Fprintln(c.stdout, e.ID)
	if in.Supersedes != "" {
		fmt.Fprintf(c.stdout, "superseded %s\n", in.Supersedes)
	}
	return exitOK
}

// listed returns what list shows: the visible entries that pass filter,
// newest first, and how many more there are beyond listLimit. The
// session-start hook prints the same entries.
func (c *memoryCall) listed(filter memory.Filter) (entries []memory.Entry, omitted int, err error) {
	entries, err = c.visible()
	if err != nil {
		return nil, 0, err
	}
	entries = filter.Apply(entries)
	memory.SortNewest(entries)
	omitted = max(0, len(entries)-listLimit)
	return entries[:len(entries)-omitted], omitted, nil
}

func memoryList(c *memoryCall) int {
	if len(c.flags.args) > 0 {
		return c.usage("unexpected argument %q", c.flags.args[0])
	}
	filter, err := c.filter()
	if err != nil {
		return c.usage("%v", err)
	}
	if !c.open() {
		return exitError
	}
	entries, omitted, err := c.listed(filter)
	if err != nil {
		return c.fail("%v", err)
	}

	if c.flags.has("json") {
		out := struct {
			Entries []memorySummary `json:"entries"`
			Omitted int             `json:"omitted"`
		}{Entries: []memorySummary{}, Omitted: omitted}
		for _, e := range entries {
			out.Entries = append(out.Entries, summarize(e))
		}
		return c.printJSON(out)
	}
	if len(entries) == 0 {
		fmt.Fprintln(c.stdout, "memory: no entries")
	}
	for _, e := range entries {
		fmt.Fprintln(c.stdout, memoryLine(e))
	}
	if omitted > 0 {
		fmt.Fprintf(c.stdout, "memory: %d more entries not shown; narrow with --type, --tag, or memory search\n", omitted)
	}
	return exitOK
}

func memorySearch(c *memoryCall) int {
	if len(c.flags.args) == 0 {
		return c.usage("needs at least one word")
	}
	filter, err := c.filter()
	if err != nil {
		return c.usage("%v", err)
	}
	if !c.open() {
		return exitError
	}
	entries, err := c.visible()
	if err != nil {
		return c.fail("%v", err)
	}
	matches := memory.Search(filter.Apply(entries), c.flags.args)
	omitted := max(0, len(matches)-searchLimit)
	matches = matches[:len(matches)-omitted]

	if c.flags.has("json") {
		type result struct {
			memorySummary
			// Match is "all" when every word of the query matched.
			Match string `json:"match"`
		}
		out := struct {
			Results []result `json:"results"`
			Omitted int      `json:"omitted"`
		}{Results: []result{}, Omitted: omitted}
		for _, m := range matches {
			match := "some"
			if m.All {
				match = "all"
			}
			out.Results = append(out.Results, result{summarize(m.Entry), match})
		}
		return c.printJSON(out)
	}
	if len(matches) == 0 {
		fmt.Fprintln(c.stdout, "memory: no match")
	}
	for _, m := range matches {
		fmt.Fprintln(c.stdout, memoryLine(m.Entry))
	}
	if omitted > 0 {
		fmt.Fprintf(c.stdout, "memory: %d more matched; add words or narrow with --type or --tag\n", omitted)
	}
	return exitOK
}

func memoryShow(c *memoryCall) int {
	if len(c.flags.args) != 1 {
		return c.usage("needs one entry id")
	}
	id := c.flags.args[0]
	if !c.open() {
		return exitError
	}
	// Without a layer flag, the preferred layer wins an id that both hold.
	alsoIn := ""
	layer, code := c.locate(id, func() (string, int) {
		alsoIn = otherLayer(c.preferred)
		return c.preferred, exitOK
	})
	if code != exitOK {
		return code
	}
	e, err := c.stores[layer].Get(id)
	if err != nil {
		return c.failWith(err)
	}

	if c.flags.has("json") {
		return c.printJSON(struct {
			ID           string   `json:"id"`
			Layer        string   `json:"layer"`
			AlsoIn       string   `json:"also_in"`
			Title        string   `json:"title"`
			Description  string   `json:"description"`
			Type         string   `json:"type"`
			Created      string   `json:"created"`
			Updated      string   `json:"updated"`
			Tags         []string `json:"tags"`
			SupersededBy string   `json:"superseded_by"`
			Body         string   `json:"body"`
		}{e.ID, layer, alsoIn, e.Title, e.Description, e.Type, e.Created, e.Updated, tagList(e.Tags), e.SupersededBy, e.Body})
	}
	fmt.Fprintf(c.stdout, "id: %s\nlayer: %s\n", e.ID, layer)
	if alsoIn != "" {
		fmt.Fprintf(c.stdout, "also in: %s (another entry with this id; show it with --%s)\n", alsoIn, alsoIn)
	}
	fmt.Fprintf(c.stdout, "title: %s\ndescription: %s\ntype: %s\ncreated: %s\nupdated: %s\n", e.Title, e.Description, e.Type, e.Created, e.Updated)
	if len(e.Tags) > 0 {
		fmt.Fprintf(c.stdout, "tags: %s\n", strings.Join(e.Tags, ", "))
	}
	if e.SupersededBy != "" {
		fmt.Fprintf(c.stdout, "superseded_by: %s\n", e.SupersededBy)
	}
	if e.Body != "" {
		fmt.Fprintf(c.stdout, "\n%s\n", e.Body)
	}
	return exitOK
}

func memoryUpdate(c *memoryCall) int {
	if len(c.flags.args) != 1 {
		return c.usage("needs one entry id")
	}
	id := c.flags.args[0]
	if c.flags.has("tag") && c.flags.has("no-tags") {
		return c.usage("--tag and --no-tags cannot be used together")
	}
	var in memory.UpdateInput
	set := func(name string) *string {
		if !c.flags.has(name) {
			return nil
		}
		value := c.flags.value(name)
		return &value
	}
	in.Title, in.Description, in.Type = set("title"), set("description"), set("type")
	if c.flags.has("tag") || c.flags.has("no-tags") {
		tags := c.flags.values["tag"]
		in.Tags = &tags
	}
	if !c.open() {
		return exitError
	}
	body, fromFlag, err := c.body()
	if err != nil {
		return c.fail("%v", err)
	}
	// An agent's stdin is often an empty pipe: that is no body, not a
	// request to erase the one the entry has. --body "" erases it.
	if fromFlag || strings.TrimSpace(body) != "" {
		in.Body = &body
	}
	if in == (memory.UpdateInput{}) {
		return c.usage("nothing to change")
	}

	layer, code := c.locate(id, c.needLayerFlag(id))
	if code != exitOK {
		return code
	}
	e, err := c.stores[layer].Update(id, in)
	if err != nil {
		return c.failWith(err)
	}
	c.warnLongBody(e)

	if c.flags.has("json") {
		return c.printJSON(struct {
			ID      string `json:"id"`
			Layer   string `json:"layer"`
			Updated string `json:"updated"`
		}{e.ID, layer, e.Updated})
	}
	fmt.Fprintf(c.stdout, "updated %s\n", e.ID)
	return exitOK
}

func memoryRemove(c *memoryCall) int {
	if len(c.flags.args) != 1 {
		return c.usage("needs one entry id")
	}
	id := c.flags.args[0]
	if !c.open() {
		return exitError
	}
	layer, code := c.locate(id, c.needLayerFlag(id))
	if code != exitOK {
		return code
	}
	cleared, problems, err := c.stores[layer].Remove(id)
	c.report(layer, problems)
	if err != nil {
		return c.failWith(err)
	}

	if c.flags.has("json") {
		return c.printJSON(struct {
			ID      string   `json:"id"`
			Layer   string   `json:"layer"`
			Cleared []string `json:"cleared"`
		}{id, layer, tagList(cleared)})
	}
	fmt.Fprintf(c.stdout, "removed %s\n", id)
	if len(cleared) > 0 {
		fmt.Fprintf(c.stdout, "cleared superseded_by in %s\n", strings.Join(cleared, ", "))
	}
	return exitOK
}

type flagKind int

const (
	// flagSwitch takes no value.
	flagSwitch flagKind = iota
	// flagValue takes one value and is given once.
	flagValue
	// flagList takes one value and may be repeated.
	flagList
)

// flagSet is a parsed command line.
type flagSet struct {
	values map[string][]string
	// args holds what is not a flag, in order.
	args []string
}

func (f flagSet) has(name string) bool {
	_, ok := f.values[name]
	return ok
}

// value returns the value of a flag given once, or "".
func (f flagSet) value(name string) string {
	if len(f.values[name]) == 0 {
		return ""
	}
	return f.values[name][0]
}

// parseFlags reads `--name value` and `--name=value` flags that may come
// before, between or after the other arguments, which the flag package
// stops at. After `--` nothing is a flag.
func parseFlags(args []string, kinds map[string]flagKind) (flagSet, error) {
	set := flagSet{values: map[string][]string{}}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			set.args = append(set.args, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			set.args = append(set.args, arg)
			continue
		}
		name, value, hasValue := strings.Cut(strings.TrimPrefix(arg, "--"), "=")
		kind, known := kinds[name]
		if !known || !strings.HasPrefix(arg, "--") {
			return set, fmt.Errorf("unknown flag %q", strings.SplitN(arg, "=", 2)[0])
		}
		if kind == flagSwitch {
			if hasValue {
				return set, fmt.Errorf("flag --%s takes no value", name)
			}
			set.values[name] = []string{}
			continue
		}
		if !hasValue {
			if i++; i == len(args) {
				return set, fmt.Errorf("flag --%s needs a value", name)
			}
			value = args[i]
		}
		if kind == flagValue && set.has(name) {
			return set, fmt.Errorf("flag --%s is given twice", name)
		}
		set.values[name] = append(set.values[name], value)
	}
	return set, nil
}
