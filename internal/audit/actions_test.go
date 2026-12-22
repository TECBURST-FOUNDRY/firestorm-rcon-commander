// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package audit

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"testing"
)

// The UI shows every action under a plain name (web/src/locales, audit.act_*). The list of codes lives in
// testdata/actions.json: this test keeps it equal to the constants of audit.go, and the web tests keep the
// locale keys and web/src/lib/rbacUi.ts AUDIT_ACTIONS equal to the same file.
func TestActionsFixture(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "actions.json"))
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	f, err := parser.ParseFile(token.NewFileSet(), "audit.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range f.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok || g.Tok != token.CONST {
			continue
		}
		for _, sp := range g.Specs {
			v := sp.(*ast.ValueSpec)
			for i, name := range v.Names {
				lit, ok := v.Values[i].(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING || name.Name == "ConfigActor" { // ConfigActor is a name, not an action
					continue
				}
				s, _ := strconv.Unquote(lit.Value)
				got = append(got, s)
			}
		}
	}
	sort.Strings(got)
	sorted := append([]string(nil), want...)
	sort.Strings(sorted)
	if !equal(got, sorted) {
		t.Fatalf("testdata/actions.json and the action constants of audit.go differ:\n json  %v\n const %v", sorted, got)
	}
	if !equal(want, sorted) {
		t.Errorf("testdata/actions.json is not sorted")
	}
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
