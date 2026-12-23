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

func hasLetterOrDigit(rs []rune) bool {
	for _, r := range rs {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

func isWord(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) }

type nameKey struct {
	runes  []rune // folded, except for a short name
	exact  bool
	first  bool // the name starts with a word character: it must not stand inside a longer word
	last   bool
	number int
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
	r := &replacer{}
	maxAuthor := 0
	seen := map[string]bool{}
	add := func(name string, number int) {
		name = strings.TrimSpace(name)
		if name == "" {
			return
		}
		rs := []rune(name)
		if !hasLetterOrDigit(rs) { // "." or "[": a name that says nothing, and would eat every dot of the text
			return
		}
		k := nameKey{exact: len(rs) < shortName, number: number}
		if k.exact {
			k.runes = rs
		} else {
			k.runes = make([]rune, len(rs))
			for i, c := range rs {
				k.runes[i] = fold(c)
			}
		}
		k.first, k.last = isWord(rs[0]), isWord(rs[len(rs)-1])
		id := string(k.runes)
		if k.exact {
			id = "=" + id
		}
		if seen[id] {
			return
		}
		seen[id] = true
		r.names = append(r.names, k)
	}
	for _, a := range authors {
		add(a.name, a.number)
		if a.number > maxAuthor {
			maxAuthor = a.number
		}
	}
	for _, n := range others {
		add(n, 0)
	}
	r.next = maxAuthor + 1
	// the longest name first, so "Bo Peep" wins against "Bo"; the order of the rest is fixed for the same input
	sort.SliceStable(r.names, func(i, j int) bool { return len(r.names[i].runes) > len(r.names[j].runes) })
	return r
}

type nameNumber struct {
	name   string
	number int
}

type span struct{ from, to, number int }

// replace returns text with every name replaced. Whole words only: a name that is part of a longer word stays.
func (r *replacer) replace(text string) string {
	rs := []rune(text)
	folded := make([]rune, len(rs))
	for i, c := range rs {
		folded[i] = fold(c)
	}
	taken := make([]bool, len(rs))
	var spans []span
	for ni := range r.names {
		n := &r.names[ni]
		src := folded
		if n.exact {
			src = rs
		}
		for i := 0; i+len(n.runes) <= len(rs); i++ {
			if src[i] != n.runes[0] {
				continue
			}
			j := i + len(n.runes)
			if !equalRunes(src[i:j], n.runes) {
				continue
			}
			if n.first && i > 0 && isWord(rs[i-1]) || n.last && j < len(rs) && isWord(rs[j]) {
				continue
			}
			free := true
			for k := i; k < j; k++ {
				if taken[k] {
					free = false
					break
				}
			}
			if !free {
				continue
			}
			for k := i; k < j; k++ {
				taken[k] = true
			}
			spans = append(spans, span{i, j, ni})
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
		b.WriteString("@" + strconv.Itoa(r.numberOf(&r.names[s.number])))
		last = s.to
	}
	b.WriteString(string(rs[last:]))
	return b.String()
}

// numberOf is the number of a name: its author's, else the next free one, kept for the rest of the request. It is
// handed out in the order the names are found in the texts.
func (r *replacer) numberOf(n *nameKey) int {
	if n.number == 0 {
		n.number = r.next
		r.next++
	}
	return n.number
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
