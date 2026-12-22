// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package config

import (
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

// redactedMark replaces a client secret in the text of a file.
const redactedMark = "<redacted>"

// Redact returns the text of a file with every client secret replaced, keeping every line break (so the line numbers
// of the problems still match). It works on the YAML node tree, not on lines: every value under a key that decodes
// to clientSecret or to any other name with "secret" in it (but clientSecretFile), and every anchor or alias that resolves to one, is replaced, whatever form it is written in
// (plain, quoted, block, flow, over several lines). Only a value that is exactly an ${ENV_NAME} reference stays.
//
// A file that does not parse is never shown: why names the error with its line and column, and out is empty. The
// same when a secret that was found still occurs in the output (the replacement missed a form): nothing is shown.
func Redact(text string) (out string, why *Problem) {
	if len(text) > MaxSize {
		return "", &Problem{Line: 1, Column: 1, Code: "size", Message: fmt.Sprintf("the file is larger than %d KiB and is not shown", MaxSize>>10)}
	}
	var roots []*yaml.Node
	dec := yaml.NewDecoder(strings.NewReader(text))
	for {
		var n yaml.Node
		if err := dec.Decode(&n); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			p := syntaxProblem(err)
			return "", &p
		}
		roots = append(roots, &n)
	}
	r := &redactor{text: []rune(text), marked: map[*yaml.Node]bool{}, indent: map[*yaml.Node]int{}}
	r.lineStarts()
	for _, root := range roots {
		r.walk(root, -1)
	}
	for _, n := range r.all { // an alias of a secret is a secret: the anchor and every other alias of it
		if n.Kind == yaml.AliasNode && r.marked[n.Alias] {
			r.marked[n] = true
		}
	}
	type span struct{ from, to int }
	var spans []span
	for n := range r.marked {
		from := r.index(n.Line, n.Column)
		if from < 0 {
			continue
		}
		spans = append(spans, span{from, r.end(n, from)})
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i].from < spans[j].from })
	var b strings.Builder
	pos := 0
	for _, s := range spans {
		if s.from < pos { // inside the span before: its end may still reach further
			if s.to > pos {
				r.blank(&b, pos, s.to)
				pos = s.to
			}
			continue
		}
		b.WriteString(string(r.text[pos:s.from]))
		b.WriteString(redactedMark)
		r.blank(&b, s.from, s.to)
		pos = s.to
	}
	b.WriteString(string(r.text[pos:]))
	out = b.String()
	for _, v := range r.values {
		if len(v) >= 4 && strings.Contains(out, v) {
			return "", &Problem{Line: 1, Column: 1, Code: "redact", Message: "the file holds a client secret that cannot be hidden safely, so it is not shown"}
		}
	}
	return out, nil
}

type redactor struct {
	text   []rune
	starts []int // rune index of the start of every line
	marked map[*yaml.Node]bool
	all    []*yaml.Node
	// indent is the indentation of what holds a node (a block scalar's content must be indented deeper); -1: the line's own
	indent map[*yaml.Node]int
	values []string // decoded secrets found: none may survive in the output
}

func isBreak(c rune) bool { return c == '\n' || c == '\r' || c == 0x85 || c == 0x2028 || c == 0x2029 }

func (r *redactor) lineStarts() {
	r.starts = []int{0}
	for i, c := range r.text {
		if c == '\n' || (c == '\r' && (i+1 >= len(r.text) || r.text[i+1] != '\n')) || c == 0x85 || c == 0x2028 || c == 0x2029 {
			r.starts = append(r.starts, i+1)
		}
	}
}

// index is the rune index of a 1-based line and column (-1: not in the text).
func (r *redactor) index(line, col int) int {
	if line < 1 || line > len(r.starts) || col < 1 {
		return -1
	}
	i := r.starts[line-1] + col - 1
	if i > len(r.text) {
		return -1
	}
	return i
}

// lineIndent counts the spaces before the first character of the line that holds rune index i.
func (r *redactor) lineIndent(i int) int {
	l := sort.Search(len(r.starts), func(k int) bool { return r.starts[k] > i }) - 1
	n := 0
	for j := r.starts[l]; j < len(r.text) && r.text[j] == ' '; j++ {
		n++
	}
	return n
}

func (r *redactor) walk(n *yaml.Node, indent int) {
	r.all = append(r.all, n)
	r.indent[n] = indent
	switch n.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			r.walk(k, k.Column-1)
			r.walk(v, k.Column-1)
			if secretKey(keyOf(k)) {
				r.mark(v)
			}
		}
	case yaml.DocumentNode, yaml.SequenceNode:
		for _, c := range n.Content {
			r.walk(c, -1)
		}
	}
}

// secretKey says whether the value under this key is a secret: clientSecret, and any other key with "secret" in its
// name (one the engine does not read, such as client_secret, still holds somebody's secret). The
// file reference clientSecretFile names a path, not a secret.
func secretKey(name string) bool {
	l := strings.ToLower(name)
	return strings.Contains(l, "secret") && l != "clientsecretfile"
}

// keyOf is the decoded text of a mapping key (an alias key: of the node it names).
func keyOf(k *yaml.Node) string {
	if k.Kind == yaml.AliasNode && k.Alias != nil {
		k = k.Alias
	}
	if k.Kind != yaml.ScalarNode {
		return ""
	}
	return k.Value
}

// mark takes a secret value (and what an alias of it names) into the set to replace, unless it is an ${ENV} reference.
func (r *redactor) mark(v *yaml.Node) {
	target := v
	if v.Kind == yaml.AliasNode && v.Alias != nil {
		target = v.Alias
	}
	if target.Kind == yaml.ScalarNode && envRef.MatchString(target.Value) {
		return
	}
	r.marked[v] = true
	r.marked[target] = true
	r.leaves(target)
}

func (r *redactor) leaves(n *yaml.Node) {
	if n.Kind == yaml.ScalarNode {
		if n.Value != "" {
			r.values = append(r.values, n.Value)
		}
		return
	}
	for _, c := range n.Content {
		if c.Kind != yaml.AliasNode { // an alias is never followed: it cannot loop
			r.leaves(c)
		}
	}
}

// blank writes the line breaks of text[from:to] and nothing else: the secret's lines stay, empty.
func (r *redactor) blank(b *strings.Builder, from, to int) {
	for i := from; i < to && i < len(r.text); i++ {
		if isBreak(r.text[i]) {
			b.WriteRune(r.text[i])
		}
	}
}

// end finds where the node's source ends (yaml.v3 gives only where it starts), as a rune index.
func (r *redactor) end(n *yaml.Node, from int) int {
	t := r.text
	j := from
	// anchors and tags come before the value and are part of the node's start
	for j < len(t) && (t[j] == '&' || t[j] == '!') && n.Kind != yaml.AliasNode {
		for j < len(t) && t[j] != ' ' && t[j] != '\t' && !isBreak(t[j]) {
			j++
		}
		for j < len(t) && (t[j] == ' ' || t[j] == '\t' || isBreak(t[j])) {
			j++
		}
	}
	switch n.Kind {
	case yaml.AliasNode:
		j++ // the *
		for j < len(t) && t[j] != ' ' && t[j] != '\t' && !isBreak(t[j]) && !strings.ContainsRune(",]}", t[j]) {
			j++
		}
		return j
	case yaml.ScalarNode:
		switch {
		case n.Style&yaml.DoubleQuotedStyle != 0:
			for j++; j < len(t); j++ {
				if t[j] == '\\' {
					j++
				} else if t[j] == '"' {
					return j + 1
				}
			}
			return len(t)
		case n.Style&yaml.SingleQuotedStyle != 0:
			for j++; j < len(t); j++ {
				if t[j] == '\'' {
					if j+1 < len(t) && t[j+1] == '\'' {
						j++
						continue
					}
					return j + 1
				}
			}
			return len(t)
		case n.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0:
			return r.blockEnd(n, j)
		}
		return r.plainEnd(n.Value, j)
	}
	if n.Style&yaml.FlowStyle != 0 {
		return r.flowEnd(j)
	}
	last := j
	for _, c := range n.Content { // a block collection ends where its last part ends
		if from := r.index(c.Line, c.Column); from >= 0 {
			if e := r.end(c, from); e > last {
				last = e
			}
		}
	}
	return last
}

// plainEnd matches the decoded value against the source: line folding turns a break and its indentation into one
// space (or into line feeds for blank lines).
func (r *redactor) plainEnd(v string, j int) int {
	t, want := r.text, []rune(v)
	i := 0
	for i < len(want) && j < len(t) {
		switch {
		case t[j] == want[i]:
			i, j = i+1, j+1
		case (t[j] == ' ' || t[j] == '\t' || isBreak(t[j])) && (want[i] == ' ' || want[i] == '\n'):
			for j < len(t) && (t[j] == ' ' || t[j] == '\t' || isBreak(t[j])) {
				j++
			}
			for i < len(want) && (want[i] == ' ' || want[i] == '\n') {
				i++
			}
		default: // not what was expected: take the rest of the line
			for j < len(t) && !isBreak(t[j]) {
				j++
			}
			return j
		}
	}
	return j
}

// blockEnd: a | or > scalar ends with the last line that is indented deeper than its parent.
func (r *redactor) blockEnd(n *yaml.Node, j int) int {
	t := r.text
	parent := r.indent[n]
	if parent < 0 {
		parent = r.lineIndent(j)
	}
	lineEnd := func(l int) int { // index of the line's last character + 1
		e := r.starts[l]
		for e < len(t) && !isBreak(t[e]) {
			e++
		}
		return e
	}
	l := sort.Search(len(r.starts), func(k int) bool { return r.starts[k] > j }) - 1
	end := lineEnd(l) // the header line
	for l++; l < len(r.starts); l++ {
		k := r.starts[l]
		for k < len(t) && t[k] == ' ' {
			k++
		}
		if k >= len(t) || isBreak(t[k]) {
			continue // blank
		}
		if k-r.starts[l] <= parent {
			break
		}
		end = lineEnd(l)
	}
	return end
}

// flowEnd finds the end of a [..] or {..} collection that starts at j.
func (r *redactor) flowEnd(j int) int {
	t := r.text
	depth := 0
	for ; j < len(t); j++ {
		switch c := t[j]; c {
		case '[', '{':
			depth++
		case ']', '}':
			if depth--; depth <= 0 {
				return j + 1
			}
		case '"':
			for j++; j < len(t) && t[j] != '"'; j++ {
				if t[j] == '\\' {
					j++
				}
			}
		case '\'':
			for j++; j < len(t); j++ {
				if t[j] == '\'' {
					if j+1 < len(t) && t[j+1] == '\'' {
						j++
						continue
					}
					break
				}
			}
		case '#':
			if j > 0 && (t[j-1] == ' ' || t[j-1] == '\t' || isBreak(t[j-1])) {
				for j < len(t) && !isBreak(t[j]) {
					j++
				}
			}
		}
	}
	return len(t)
}
