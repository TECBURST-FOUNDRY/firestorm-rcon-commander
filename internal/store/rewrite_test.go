// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package store

import "testing"

func TestRewritePlaceholders(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{`SELECT 1`, `SELECT 1`},
		{`SELECT a FROM t WHERE x=? AND y=?`, `SELECT a FROM t WHERE x=$1 AND y=$2`},
		{`WHERE a=?1 OR b=?1 OR c=?2`, `WHERE a=$1 OR b=$1 OR c=$2`},
		{`WHERE a=? OR b=?1`, `WHERE a=$1 OR b=$1`},
		{`WHERE a=?2 AND b=?`, `WHERE a=$2 AND b=$3`},
		{`WHERE a='what?' AND b=?`, `WHERE a='what?' AND b=$1`},
		{`WHERE a='it''s ?' AND b=?`, `WHERE a='it''s ?' AND b=$1`},
		{`WHERE "weird?col"=?`, `WHERE "weird?col"=$1`},
		{`WHERE "a""?b"=?`, `WHERE "a""?b"=$1`},
		{"WHERE a=? -- really?\n AND b=?", "WHERE a=$1 -- really?\n AND b=$2"},
		{`WHERE a=? /* why? /* nested? */ still? */ AND b=?`, `WHERE a=$1 /* why? /* nested? */ still? */ AND b=$2`},
		{`SELECT $$what?$$, ?`, `SELECT $$what?$$, $1`},
		{`SELECT $tag$what? $$ ?$tag$, ?`, `SELECT $tag$what? $$ ?$tag$, $1`},
		{`WHERE a=$1 AND b=?`, `WHERE a=$1 AND b=$2`},
		{`SELECT E'a\'?', ?`, `SELECT E'a\'?', $1`},
		{`SELECT 'a\', ?`, `SELECT 'a\', $1`}, // a backslash is nothing special in a plain string
		{`WHERE x IN (?,?,?)`, `WHERE x IN ($1,$2,$3)`},
		{`WHERE a='unterminated ?`, `WHERE a='unterminated ?`},
		{`SELECT price$ FROM t WHERE a=?`, `SELECT price$ FROM t WHERE a=$1`},
	} {
		if got := rewritePlaceholders(c.in); got != c.want {
			t.Errorf("rewritePlaceholders(%q)\n got  %q\n want %q", c.in, got, c.want)
		}
	}
}
