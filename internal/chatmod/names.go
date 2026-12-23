// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package chatmod

import (
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// shortName is the length (in characters) below which a name is replaced only where it is written exactly like the
// player's: a name of one or two characters ("Al", "x") would otherwise turn up inside every other sentence.
const shortName = 3

// maxText is the longest text of a message the service takes, in characters (after the names were replaced, which can
// make a text longer).
const maxText = 4000

// fold maps a character to the same value for every spelling of it that differs in case only.
func fold(r rune) rune {
	m := r
	for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
		if f < m {
			m = f
		}
	}
	return m
}

// foldText is what two spellings of a text are compared by: case folded, the German sharp s as "ss" and the Turkish
// dotted and dotless i as an i. It says for every rune of the result where in the text it came from (the sharp s gives two).
// Accents are not removed: a letter with its accent written as one character and the same letter written as a plain
// letter and a combining mark are two different spellings here (the Unicode normalisation tables are not part of the
// standard library, and a dependency for them is not worth it).
func foldText(rs []rune) (out []rune, from []int) {
	out, from = make([]rune, 0, len(rs)), make([]int, 0, len(rs))
	for i, c := range rs {
		switch c {
		case 'ß', 'ẞ':
			s := fold('s')
			out, from = append(out, s, s), append(from, i, i)
		case 'İ', 'ı':
			out, from = append(out, fold('i')), append(from, i)
		default:
			out, from = append(out, fold(c)), append(from, i)
		}
	}
	return out, from
}

func hasLetterOrDigit(rs []rune) bool {
	for _, r := range rs {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

func isWord(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) }

// stripTag returns a name without the tag in brackets it starts with ("[ABC]Bob", "{X}Kevin", "(Y)Zoe"), when at least
// shortName characters are left: people call each other by the name without the clan tag.
func stripTag(name string) (string, bool) {
	rs := []rune(strings.TrimSpace(name))
	if len(rs) == 0 {
		return "", false
	}
	closer := map[rune]rune{'[': ']', '{': '}', '(': ')'}[rs[0]]
	if closer == 0 {
		return "", false
	}
	for i := 1; i < len(rs); i++ {
		if rs[i] == closer {
			rest := []rune(strings.TrimSpace(string(rs[i+1:])))
			if len(rest) >= shortName && hasLetterOrDigit(rest) {
				return string(rest), true
			}
			return "", false
		}
	}
	return "", false
}

// numCell is the number of one person: every name the person has (the name now, the ones before it, the one without a tag,
// the one of the player list) shares it, so a person is one number in a request whatever the text calls them.
type numCell struct{ n int }

type nameKey struct {
	runes []rune // folded, except for a short name
	exact bool
	first bool // the name starts with a word character: it must not stand inside a longer word
	last  bool
	cell  *numCell
}

// replacer swaps the names of players in the texts of one request for @n. The number is the number of the author
// when the person wrote one of the messages, else the next free one; it stays the same through all messages of the
// request. Names are data: no regular expression is ever made of one.
type replacer struct {
	names []nameKey
	next  int
}

// newReplacer builds the replacer. authors maps the name of every person in the request to the number of the author (the
// first name wins when two authors share one); others are the names of the other people on the server.
func newReplacer(authors []nameNumber, others []string) *replacer {
	groups := make([]nameGroup, len(others))
	for i, o := range others {
		groups[i] = nameGroup{o}
	}
	as := make([]authorNames, len(authors))
	for i, a := range authors {
		as[i] = authorNames{a.number, nameGroup{a.name}}
	}
	return newReplacerGroups(as, groups)
}

// nameGroup is the names of one person: the current one first, then the earlier ones of the visit.
type nameGroup []string

// newReplacerGroups is newReplacer for others who may have more than one name.
func newReplacerGroups(authors []authorNames, others []nameGroup) *replacer {
	r := &replacer{}
	maxAuthor := 0
	for _, a := range authors {
		r.addGroup(a.names, a.number)
		if a.number > maxAuthor {
			maxAuthor = a.number
		}
	}
	for _, g := range others {
		r.addGroup(g, 0)
	}
	r.next = maxAuthor + 1
	// the longest name first, so "Bo Peep" wins against "Bo"; the order of the rest is fixed for the same input
	sort.SliceStable(r.names, func(i, j int) bool { return len(r.names[i].runes) > len(r.names[j].runes) })
	return r
}

func idOfKey(k *nameKey) string {
	if k.exact {
		return "=" + string(k.runes)
	}
	return string(k.runes)
}

// keyOfName makes the key of a name, ok false for one that is not worth replacing.
func keyOfName(name string) (nameKey, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nameKey{}, false
	}
	rs := []rune(name)
	if !hasLetterOrDigit(rs) { // "." or "[": a name that says nothing, and would eat every dot of the text
		return nameKey{}, false
	}
	k := nameKey{exact: len(rs) < shortName}
	if k.exact {
		k.runes = rs
	} else {
		k.runes, _ = foldText(rs)
	}
	k.first, k.last = isWord(rs[0]), isWord(rs[len(rs)-1])
	return k, true
}

// addGroup adds the names of one person, and each of them without its tag. A name that is known already keeps its number,
// and the rest of the group gets it too.
func (r *replacer) addGroup(names nameGroup, number int) {
	var keys []nameKey
	for _, n := range names {
		if k, ok := keyOfName(n); ok {
			keys = append(keys, k)
		}
		if t, ok := stripTag(n); ok {
			if k, ok := keyOfName(t); ok {
				keys = append(keys, k)
			}
		}
	}
	var cell *numCell
	for i := range keys {
		for j := range r.names {
			if idOfKey(&r.names[j]) == idOfKey(&keys[i]) {
				cell = r.names[j].cell
				break
			}
		}
		if cell != nil {
			break
		}
	}
	if cell == nil {
		cell = &numCell{n: number}
	}
	for _, k := range keys {
		dup := false
		for j := range r.names {
			if idOfKey(&r.names[j]) == idOfKey(&k) {
				dup = true
				break
			}
		}
		if !dup {
			k.cell = cell
			r.names = append(r.names, k)
		}
	}
}

type nameNumber struct {
	name   string
	number int
}

// authorNames are the names of one author of a request: the one now, then the ones before a change of name.
type authorNames struct {
	number int
	names  nameGroup
}

type span struct{ from, to, ni int }

// replace returns text with every name replaced. Whole words only: a name that is part of a longer word stays.
func (r *replacer) replace(text string) string {
	rs := []rune(text)
	folded, from := foldText(rs)
	taken := make([]bool, len(rs))
	var spans []span
	for ni := range r.names {
		n := &r.names[ni]
		src, origin := folded, from
		if n.exact {
			src, origin = rs, nil
		}
		at := func(i int) int { // the rune of the text the i-th rune of src comes from
			if origin == nil {
				return i
			}
			return origin[i]
		}
		for i := 0; i+len(n.runes) <= len(src); i++ {
			if src[i] != n.runes[0] {
				continue
			}
			j := i + len(n.runes)
			if !equalRunes(src[i:j], n.runes) {
				continue
			}
			// a match never starts or ends inside a letter that was folded into two (the sharp s)
			if origin != nil && (i > 0 && origin[i] == origin[i-1] || j < len(src) && origin[j] == origin[j-1]) {
				continue
			}
			lo, hi := at(i), at(j-1)+1
			if n.first && lo > 0 && isWord(rs[lo-1]) || n.last && hi < len(rs) && isWord(rs[hi]) {
				continue
			}
			free := true
			for k := lo; k < hi; k++ {
				if taken[k] {
					free = false
					break
				}
			}
			if !free {
				continue
			}
			for k := lo; k < hi; k++ {
				taken[k] = true
			}
			spans = append(spans, span{lo, hi, ni})
			i = j - 1
		}
	}
	if len(spans) == 0 {
		return text
	}
	sort.Slice(spans, func(a, b int) bool { return spans[a].from < spans[b].from })
	var b strings.Builder
	last := 0
	for _, s := range spans {
		b.WriteString(string(rs[last:s.from]))
		b.WriteString("@" + strconv.Itoa(r.numberOf(r.names[s.ni].cell)))
		last = s.to
	}
	b.WriteString(string(rs[last:]))
	return b.String()
}

// numberOf is the number of a person: the author's, else the next free one, kept for the rest of the request. It is
// handed out in the order the names are found in the texts.
func (r *replacer) numberOf(c *numCell) int {
	if c.n == 0 {
		c.n = r.next
		r.next++
	}
	return c.n
}

func equalRunes(a, b []rune) bool {
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// cutRunes shortens a text to at most n characters.
func cutRunes(s string, n int) string {
	if len(s) <= n { // fewer bytes than characters allowed: nothing to cut
		return s
	}
	rs := []rune(s)
	if len(rs) <= n {
		return s
	}
	return string(rs[:n])
}
