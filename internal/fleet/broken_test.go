// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package fleet

import (
	"context"
	"slices"
	"testing"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/instance"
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

// After a start there is no last known list: the server has the tags that can be read, and saving it writes them anew.
func TestPartlyBrokenTagsAfterAStart(t *testing.T) {
	f, st, dir := newFleet(t)
	in := input("EU One", 1)
	in.Tags = []string{"eu", "us"}
	sum, err := f.Add(in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`UPDATE servers SET tags='["eu", 7]'`); err != nil {
		t.Fatal(err)
	}
	g := New(st, testBox(t, dir), instance.Deps{NoJitter: true})
	ctx, cancel := context.WithCancel(context.Background())
	defer func() { cancel(); g.Shutdown() }()
	if err := g.Load(ctx); err != nil {
		t.Fatal(err)
	}
	i, _ := g.Get(sum.ID)
	tags := i.Config().Tags
	if !slices.Equal(tags, []string{"eu"}) {
		t.Fatalf("tags %q", tags)
	}
	if _, err := g.Update(sum.ID, Patch{Tags: &tags}); err != nil {
		t.Fatal(err)
	}
	var raw string
	if err := st.DB.QueryRow(`SELECT tags FROM servers`).Scan(&raw); err != nil || raw != `["eu"]` {
		t.Errorf("stored: %s %v", raw, err)
	}
}
