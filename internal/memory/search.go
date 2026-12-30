package memory

import (
	"cmp"
	"slices"
	"strings"
	"unicode"
)

// folds maps accented Latin letters to ASCII, so "café" and "cafe" make the
// same id and find each other in a search.
var folds = map[rune]string{
	'à': "a", 'á': "a", 'â': "a", 'ã': "a", 'ä': "a", 'å': "a", 'æ': "ae",
	'ç': "c", 'è': "e", 'é': "e", 'ê': "e", 'ë': "e",
	'ì': "i", 'í': "i", 'î': "i", 'ï': "i", 'ñ': "n",
	'ò': "o", 'ó': "o", 'ô': "o", 'õ': "o", 'ö': "o", 'ø': "o", 'œ': "oe",
	'ù': "u", 'ú': "u", 'û': "u", 'ü': "u", 'ý': "y", 'ÿ': "y", 'ß': "ss",
}

// fold lower-cases s and removes accents.
func fold(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch ascii, ok := folds[r]; {
		case ok:
			b.WriteString(ascii)
		case unicode.Is(unicode.Mn, r):
			// A combining accent: the letter before it stays.
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// words splits s into folded runs of letters and digits.
func words(s string) []string {
	return strings.FieldsFunc(fold(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}

// Filter selects entries.
type Filter struct {
	// Type keeps entries of this type. Empty keeps every type.
	Type string
	// Tag keeps entries with this tag. Empty keeps all.
	Tag string
	// All also keeps superseded entries.
	All bool
}

// Apply returns the entries the filter keeps, in a new slice.
func (f Filter) Apply(entries []Entry) []Entry {
	kept := []Entry{}
	for _, e := range entries {
		if (f.All || e.SupersededBy == "") &&
			(f.Type == "" || e.Type == f.Type) &&
			(f.Tag == "" || slices.Contains(e.Tags, f.Tag)) {
			kept = append(kept, e)
		}
	}
	return kept
}

// Merge joins the entries of two layers. Where both hold an id, the
// preferred layer's entry is kept and says which layer it overrides; the
// other one is left out.
func Merge(preferred, other []Entry) []Entry {
	merged := make([]Entry, len(preferred), len(preferred)+len(other))
	index := map[string]int{}
	for i, e := range preferred {
		merged[i] = e
		index[e.ID] = i
	}
	for _, e := range other {
		if i, ok := index[e.ID]; ok {
			merged[i].Overrides = e.Layer
			continue
		}
		merged = append(merged, e)
	}
	return merged
}

func newestFirst(a, b Entry) int {
	return cmp.Or(cmp.Compare(b.Updated, a.Updated), cmp.Compare(a.ID, b.ID))
}

// SortNewest orders entries by updated date, newest first, then by id.
func SortNewest(entries []Entry) {
	slices.SortFunc(entries, newestFirst)
}

// Match is one search result.
type Match struct {
	Entry Entry
	// All is true when the entry matches every word of the query.
	All bool
}

// Search returns the entries that match at least one word of the query,
// best first. A query word matches a word of the entry that it equals or
// starts. Entries matching every query word come first. Inside each group,
// more query words found in the title win, then more found in the
// description or tags, then more found in the body; then the newest entry,
// then the id.
func Search(entries []Entry, query []string) []Match {
	var wanted []string
	for _, w := range words(strings.Join(query, " ")) {
		if !slices.Contains(wanted, w) {
			wanted = append(wanted, w)
		}
	}

	type ranked struct {
		Match
		title, middle, body int
	}
	var found []ranked
	for _, e := range entries {
		r := ranked{Match: Match{Entry: e}}
		title := words(e.Title)
		middle := words(e.Description + " " + strings.Join(e.Tags, " "))
		body := words(e.Body)
		for _, w := range wanted {
			switch {
			case anyStartsWith(title, w):
				r.title++
			case anyStartsWith(middle, w):
				r.middle++
			case anyStartsWith(body, w):
				r.body++
			}
		}
		matched := r.title + r.middle + r.body
		if matched == 0 {
			continue
		}
		r.All = matched == len(wanted)
		found = append(found, r)
	}

	slices.SortFunc(found, func(a, b ranked) int {
		group := 0
		if a.All != b.All {
			group = 1
			if a.All {
				group = -1
			}
		}
		return cmp.Or(
			group,
			cmp.Compare(b.title, a.title),
			cmp.Compare(b.middle, a.middle),
			cmp.Compare(b.body, a.body),
			newestFirst(a.Entry, b.Entry),
		)
	})
	matches := make([]Match, len(found))
	for i, r := range found {
		matches[i] = r.Match
	}
	return matches
}

func anyStartsWith(list []string, prefix string) bool {
	return slices.ContainsFunc(list, func(w string) bool { return strings.HasPrefix(w, prefix) })
}

// stopWords are too common to say that two titles are about the same thing.
var stopWords = map[string]bool{
	"a": true, "an": true, "the": true, "of": true, "to": true, "in": true, "on": true,
	"for": true, "and": true, "or": true, "is": true, "are": true, "be": true, "with": true,
}

func titleWords(title string) map[string]bool {
	set := map[string]bool{}
	for _, w := range words(title) {
		if !stopWords[w] {
			set[w] = true
		}
	}
	return set
}

// nearMatches returns the live entries that look like a new entry with this
// title and description: the same title or description once case, accents
// and punctuation are dropped, or titles that share more than half of the
// words of the longer one. skip names an entry to leave out.
func nearMatches(entries []Entry, title, description, skip string) []Entry {
	sameText := func(a, b string) bool {
		return strings.Join(words(a), " ") == strings.Join(words(b), " ")
	}
	mine := titleWords(title)

	var near []Entry
	for _, e := range entries {
		if e.SupersededBy != "" || e.ID == skip {
			continue
		}
		theirs := titleWords(e.Title)
		shared := 0
		for w := range mine {
			if theirs[w] {
				shared++
			}
		}
		if sameText(e.Title, title) || sameText(e.Description, description) || shared*2 > max(len(mine), len(theirs)) {
			near = append(near, e)
		}
	}
	return near
}

// closest returns up to three ids that resemble id: those that contain it or
// are contained in it, then those a few edits away.
func closest(ids []string, id string) []string {
	if id == "" {
		return nil
	}
	limit := max(2, len(id)/3)
	distance := map[string]int{}
	var near []string
	for _, other := range ids {
		d := editDistance(id, other)
		if strings.Contains(other, id) || strings.Contains(id, other) {
			d = 0
		}
		if d <= limit {
			distance[other] = d
			near = append(near, other)
		}
	}
	slices.SortFunc(near, func(a, b string) int {
		return cmp.Or(cmp.Compare(distance[a], distance[b]), cmp.Compare(a, b))
	})
	return near[:min(len(near), 3)]
}

// editDistance is the Levenshtein distance between two ASCII strings.
func editDistance(a, b string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := 1; i <= len(a); i++ {
		diagonal := row[0]
		row[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			diagonal, row[j] = row[j], min(row[j]+1, row[j-1]+1, diagonal+cost)
		}
	}
	return row[len(b)]
}
