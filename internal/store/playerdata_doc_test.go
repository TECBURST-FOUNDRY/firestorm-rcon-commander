// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package store

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// The statements people are told to run on their database must fit its tables.
func TestDocumentedPlayerRemovalRuns(t *testing.T) {
	doc, err := os.ReadFile("../../docs/player-data.md")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile("(?s)```sql\n(.*?)```").FindSubmatch(doc)
	if m == nil {
		t.Fatal("docs/player-data.md has no SQL block")
	}
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	n := 0
	for _, l := range strings.Split(string(m[1]), "\n") {
		if l == "" || strings.HasPrefix(l, "--") {
			continue
		}
		if _, err := st.DB.Exec(l); err != nil {
			t.Errorf("%s: %v", l, err)
		}
		n++
	}
	if n != 4 {
		t.Errorf("%d statements, want 4", n)
	}
}
