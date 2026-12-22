// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package store

import (
	"strconv"
	"strings"
)

// rewritePlaceholders turns the SQLite parameter markers "?" and "?N" into PostgreSQL's "$n". The numbering is
// SQLite's: a bare "?" is one more than the largest number used so far, "?N" is N, and the same N twice is the same
// argument. A marker inside a string literal, a quoted identifier, a comment or a dollar-quoted body is text, not a
// parameter, and stays as it is. The queries of this program never use PostgreSQL's own "?" operators (jsonb), so
// every other "?" is a marker.
func rewritePlaceholders(q string) string {
	if !strings.Contains(q, "?") {
		return q
	}
	var b strings.Builder
	b.Grow(len(q) + 8)
	biggest := 0
	n := len(q)
	for i := 0; i < n; {
		c := q[i]
		switch {
		case c == '\'':
			// E'...' honours backslash escapes; every other string only doubles the quote
			esc := i > 0 && (q[i-1] == 'E' || q[i-1] == 'e') && (i < 2 || !isIdentByte(q[i-2]))
			j := skipQuoted(q, i, '\'', esc)
			b.WriteString(q[i:j])
			i = j
		case c == '"':
			j := skipQuoted(q, i, '"', false)
			b.WriteString(q[i:j])
			i = j
		case c == '-' && i+1 < n && q[i+1] == '-':
			j := strings.IndexByte(q[i:], '\n')
			if j < 0 {
				j = n
			} else {
				j += i
			}
			b.WriteString(q[i:j])
			i = j
		case c == '/' && i+1 < n && q[i+1] == '*':
			j := skipBlockComment(q, i)
			b.WriteString(q[i:j])
			i = j
		case c == '$':
			j := skipDollar(q, i)
			if k, err := strconv.Atoi(q[i+1 : j]); err == nil && j > i+1 && k > biggest { // an existing $n counts as used
				biggest = k
			}
			b.WriteString(q[i:j])
			i = j
		case c == '?':
			j := i + 1
			for j < n && q[j] >= '0' && q[j] <= '9' {
				j++
			}
			num := biggest + 1
			if j > i+1 {
				num, _ = strconv.Atoi(q[i+1 : j])
			}
			if num > biggest {
				biggest = num
			}
			b.WriteByte('$')
			b.WriteString(strconv.Itoa(num))
			i = j
		default:
			b.WriteByte(c)
			i++
		}
	}
	return b.String()
}

func isIdentByte(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

// skipQuoted returns the index after the quoted text that starts at q[i] (the opening quote); an unterminated text
// runs to the end. A doubled quote is a quote inside the text.
func skipQuoted(q string, i int, quote byte, backslash bool) int {
	for j := i + 1; j < len(q); j++ {
		switch {
		case backslash && q[j] == '\\':
			j++
		case q[j] == quote:
			if j+1 < len(q) && q[j+1] == quote {
				j++
				continue
			}
			return j + 1
		}
	}
	return len(q)
}

// skipBlockComment: PostgreSQL's block comments nest.
func skipBlockComment(q string, i int) int {
	depth := 0
	for j := i; j+1 < len(q); {
		switch {
		case q[j] == '/' && q[j+1] == '*':
			depth++
			j += 2
		case q[j] == '*' && q[j+1] == '/':
			depth--
			j += 2
			if depth == 0 {
				return j
			}
		default:
			j++
		}
	}
	return len(q)
}

// skipDollar returns the index after what starts at q[i]=='$': a numbered parameter ($1), a dollar-quoted body
// ($tag$ ... $tag$) or a lone dollar sign.
func skipDollar(q string, i int) int {
	j := i + 1
	if j < len(q) && q[j] >= '0' && q[j] <= '9' {
		for j < len(q) && q[j] >= '0' && q[j] <= '9' {
			j++
		}
		return j
	}
	for j < len(q) && (q[j] == '_' || q[j] >= 'a' && q[j] <= 'z' || q[j] >= 'A' && q[j] <= 'Z' || q[j] >= 0x80 || j > i+1 && q[j] >= '0' && q[j] <= '9') {
		j++
	}
	if j >= len(q) || q[j] != '$' {
		return i + 1
	}
	tag := q[i : j+1]
	if k := strings.Index(q[j+1:], tag); k >= 0 {
		return j + 1 + k + len(tag)
	}
	return len(q)
}
