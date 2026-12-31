package generate

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

const (
	// maxSharedSize bounds a shared file, so a hostile one cannot exhaust
	// memory. Harness settings files are a few kilobytes.
	maxSharedSize = 4 << 20
	// maxSharedDepth bounds nesting, the root object included, so the
	// recursive functions below cannot exhaust the stack.
	maxSharedDepth = 64
)

var (
	errNotJSON   = errors.New("is not valid JSON")
	errNotObject = errors.New("is not a JSON object")
	errDuplicate = errors.New("has a member name twice")
	errTooDeep   = errors.New("is nested deeper than " + strconv.Itoa(maxSharedDepth) + " levels")
)

type nodeKind byte

const (
	// kindScalar is a number, true, false, or null.
	kindScalar nodeKind = iota
	kindString
	kindObject
	kindArray
)

// node is one JSON value. It keeps the text of every string, number, and
// member name as it was read, so writing a document back changes nothing but
// whitespace, and it keeps the members of an object in their order.
type node struct {
	kind nodeKind
	// raw is the text of a scalar or of a string with its quotes.
	raw []byte
	// text is the decoded content of a string.
	text     string
	members  []member
	elements []*node
}

type member struct {
	// raw is the name as written, with its quotes; name is it decoded.
	raw   []byte
	name  string
	value *node
}

// get returns the value of the member called name, nil when there is none.
func (n *node) get(name string) *node {
	for _, m := range n.members {
		if m.name == name {
			return m.value
		}
	}
	return nil
}

// set replaces the value of the member called name, or adds the member at the
// end.
func (n *node) set(name string, value *node) {
	for i, m := range n.members {
		if m.name == name {
			n.members[i].value = value
			return
		}
	}
	n.members = append(n.members, member{raw: quote(name), name: name, value: value})
}

func (n *node) remove(name string) {
	n.members = slices.DeleteFunc(n.members, func(m member) bool { return m.name == name })
}

// depth returns how many objects and arrays n nests, itself included: none
// for a string or a scalar, one for an empty object. It counts as tooDeep
// does.
func (n *node) depth() int {
	if n.kind != kindObject && n.kind != kindArray {
		return 0
	}
	deepest := 0
	for _, m := range n.members {
		deepest = max(deepest, m.value.depth())
	}
	for _, e := range n.elements {
		deepest = max(deepest, e.depth())
	}
	return deepest + 1
}

// compact returns n as JSON text without whitespace.
func (n *node) compact() []byte {
	var buf bytes.Buffer
	n.write(&buf)
	return buf.Bytes()
}

// quote returns name as a JSON string. Only the characters JSON requires are
// escaped.
func quote(name string) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	// A string always encodes.
	_ = enc.Encode(name)
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
}

// parseJSON reads one JSON value of at most maxDepth levels. It accepts strict
// JSON only (RFC 8259: no comments, no trailing commas) and, beyond that,
// refuses what makes a document ambiguous: text that is not UTF-8, a string
// with half a surrogate pair, and an object with two members of one name.
func parseJSON(data []byte, maxDepth int) (*node, error) {
	if tooDeep(data, maxDepth) {
		return nil, errTooDeep
	}
	if !utf8.Valid(data) || !json.Valid(data) {
		return nil, errNotJSON
	}
	p := parser{data: data}
	return p.value()
}

// tooDeep reports whether data opens more than limit nested objects and
// arrays. It runs before any parser, on text that may not be JSON at all.
func tooDeep(data []byte, limit int) bool {
	depth, inString := 0, false
	for i := 0; i < len(data); i++ {
		c := data[i]
		switch {
		case inString && c == '\\':
			i++
		case inString:
			inString = c != '"'
		case c == '"':
			inString = true
		case c == '{' || c == '[':
			if depth++; depth > limit {
				return true
			}
		case c == '}' || c == ']':
			depth--
		}
	}
	return false
}

// parser splits text that json.Valid has accepted into nodes. It relies on
// that check and does not repeat it.
type parser struct {
	data []byte
	pos  int
}

func (p *parser) space() {
	for p.pos < len(p.data) && strings.IndexByte(" \t\r\n", p.data[p.pos]) >= 0 {
		p.pos++
	}
}

func (p *parser) value() (*node, error) {
	p.space()
	switch p.data[p.pos] {
	case '{':
		return p.object()
	case '[':
		return p.array()
	case '"':
		raw := p.str()
		text, err := unquote(raw)
		if err != nil {
			return nil, err
		}
		return &node{kind: kindString, raw: raw, text: text}, nil
	}
	start := p.pos
	for p.pos < len(p.data) && strings.IndexByte(" \t\r\n,]}", p.data[p.pos]) < 0 {
		p.pos++
	}
	return &node{kind: kindScalar, raw: p.data[start:p.pos]}, nil
}

func (p *parser) object() (*node, error) {
	n := &node{kind: kindObject}
	seen := map[string]bool{}
	for p.pos++; ; {
		p.space()
		switch p.data[p.pos] {
		case '}':
			p.pos++
			return n, nil
		case ',':
			p.pos++
			continue
		}
		raw := p.str()
		name, err := unquote(raw)
		if err != nil {
			return nil, err
		}
		if seen[name] {
			return nil, errDuplicate
		}
		seen[name] = true
		p.space()
		p.pos++ // the colon
		value, err := p.value()
		if err != nil {
			return nil, err
		}
		n.members = append(n.members, member{raw: raw, name: name, value: value})
	}
}

func (p *parser) array() (*node, error) {
	n := &node{kind: kindArray}
	for p.pos++; ; {
		p.space()
		switch p.data[p.pos] {
		case ']':
			p.pos++
			return n, nil
		case ',':
			p.pos++
			continue
		}
		value, err := p.value()
		if err != nil {
			return nil, err
		}
		n.elements = append(n.elements, value)
	}
}

// str returns the string that starts at the current position, quotes
// included, and moves past it.
func (p *parser) str() []byte {
	start := p.pos
	for p.pos++; p.data[p.pos] != '"'; p.pos++ {
		if p.data[p.pos] == '\\' {
			p.pos++
		}
	}
	p.pos++
	return p.data[start:p.pos]
}

// unquote decodes a valid JSON string. Half a surrogate pair is an error:
// decoders replace it, which would make two different strings equal.
func unquote(raw []byte) (string, error) {
	s := raw[1 : len(raw)-1]
	if bytes.IndexByte(s, '\\') < 0 {
		return string(s), nil
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' {
			b.WriteByte(s[i])
			continue
		}
		i++
		switch s[i] {
		case 'b':
			b.WriteByte('\b')
		case 'f':
			b.WriteByte('\f')
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case 't':
			b.WriteByte('\t')
		case 'u':
			r := hex4(s[i+1:])
			i += 4
			if utf16.IsSurrogate(r) {
				if i+6 >= len(s) || s[i+1] != '\\' || s[i+2] != 'u' {
					return "", errNotJSON
				}
				r = utf16.DecodeRune(r, hex4(s[i+3:]))
				if r == utf8.RuneError {
					return "", errNotJSON
				}
				i += 6
			}
			b.WriteRune(r)
		default: // a quote, a backslash, or a slash
			b.WriteByte(s[i])
		}
	}
	return b.String(), nil
}

// hex4 reads the four hex digits of a \u escape.
func hex4(s []byte) rune {
	v, _ := strconv.ParseUint(string(s[:4]), 16, 16)
	return rune(v)
}

// encode returns the document that holds root: two spaces per level and a
// final newline. Every name, string, and number is written as it was read.
func encode(root *node) []byte {
	var compact, out bytes.Buffer
	root.write(&compact)
	// Indent only adds whitespace. The text comes from valid JSON, so it
	// cannot fail.
	_ = json.Indent(&out, compact.Bytes(), "", "  ")
	out.WriteByte('\n')
	return out.Bytes()
}

func (n *node) write(buf *bytes.Buffer) {
	switch n.kind {
	case kindObject:
		buf.WriteByte('{')
		for i, m := range n.members {
			if i > 0 {
				buf.WriteByte(',')
			}
			buf.Write(m.raw)
			buf.WriteByte(':')
			m.value.write(buf)
		}
		buf.WriteByte('}')
	case kindArray:
		buf.WriteByte('[')
		for i, e := range n.elements {
			if i > 0 {
				buf.WriteByte(',')
			}
			e.write(buf)
		}
		buf.WriteByte(']')
	default:
		buf.Write(n.raw)
	}
}

// hashNode returns the hash of the canonical form of n. Two values have the
// same hash when they differ only by whitespace, by the order of the members
// of an object, or by how a string spells its characters. Numbers are
// compared as written, so 1 and 1.0 are different values.
func hashNode(n *node) string {
	var buf bytes.Buffer
	n.canonical(&buf)
	return hash(buf.Bytes())
}

func (n *node) canonical(buf *bytes.Buffer) {
	// A string is written with its length, so no content can imitate the
	// structure around it.
	str := func(s string) {
		buf.WriteByte('"')
		buf.WriteString(strconv.Itoa(len(s)))
		buf.WriteByte(':')
		buf.WriteString(s)
	}
	switch n.kind {
	case kindObject:
		sorted := slices.Clone(n.members)
		slices.SortFunc(sorted, func(a, b member) int { return strings.Compare(a.name, b.name) })
		buf.WriteByte('{')
		for _, m := range sorted {
			str(m.name)
			m.value.canonical(buf)
			buf.WriteByte(',')
		}
		buf.WriteByte('}')
	case kindArray:
		buf.WriteByte('[')
		for _, e := range n.elements {
			e.canonical(buf)
			buf.WriteByte(',')
		}
		buf.WriteByte(']')
	case kindString:
		str(n.text)
	default:
		buf.Write(n.raw)
	}
}
