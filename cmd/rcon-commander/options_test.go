// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// docs/options.md is the list people read; an option or variable added to the program belongs there too, and one that is
// gone must not stay in it.
func TestOptionsPageListsEveryOption(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var src []byte
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		src = append(src, b...)
	}
	page, err := os.ReadFile("../../docs/options.md")
	if err != nil {
		t.Fatal(err)
	}
	defined := map[string]bool{}
	for _, m := range regexp.MustCompile(`flag\.(?:String|Bool)\("([a-z-]+)", (?:env\("(PANEL_[A-Z_]+)")?`).FindAllStringSubmatch(string(src), -1) {
		defined[m[1]] = true
		row := regexp.MustCompile("(?m)^\\| `-" + m[1] + "[` ].*$").FindString(string(page))
		if row == "" {
			t.Errorf("docs/options.md has no row for -%s", m[1])
		} else if m[2] != "" && !strings.Contains(row, "`"+m[2]+"`") {
			t.Errorf("docs/options.md: the row of -%s does not name %s", m[1], m[2])
		}
	}
	if len(defined) < 20 {
		t.Fatalf("found only %d options in the program: the pattern of this test is out of date", len(defined))
	}
	for _, m := range regexp.MustCompile("(?m)^\\| `-([a-z-]+)").FindAllStringSubmatch(string(page), -1) {
		if !defined[m[1]] {
			t.Errorf("docs/options.md names -%s, which does not exist", m[1])
		}
	}
}
