// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package fleet

import (
	"slices"
	"testing"
)

// Tags that cannot be read do not take the tags of the running server away: bans and permissions follow them.
func TestBrokenTagsKeepTheLastKnown(t *testing.T) {
	f, st, _ := newFleet(t)
	in := input("EU One", 1)
	in.Tags = []string{"eu"}
	sum, err := f.Add(in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`UPDATE servers SET tags='["us"' WHERE id=?`, sum.ID); err != nil {
		t.Fatal(err)
	}
	f.ReloadTags([]string{sum.ID})
	i, _ := f.Get(sum.ID)
	if got := i.Config().Tags; !slices.Equal(got, []string{"eu"}) {
		t.Fatalf("tags %v", got)
	}
}
