// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package fleet

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/instance"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// S5: the database is written first. When that fails the server is still managed (and its bans still enforced), and
// the retry removes it.
func TestRemoveKeepsTheServerWhenTheDatabaseFails(t *testing.T) {
	f, st, _ := newFleet(t)
	s, err := f.Add(input("eu1", 1))
	if err != nil {
		t.Fatal(err)
	}
	storetest.FailNth(t, st, 1, func(q string) bool { return q == "BEGIN" })
	if err := f.Remove(s.ID); err == nil {
		t.Fatal("removed although the database failed")
	}
	if _, ok := f.Get(s.ID); !ok {
		t.Fatal("the server was dropped from memory although its row is still there")
	}
	if err := f.Remove(s.ID); err != nil {
		t.Fatalf("the retry: %v", err)
	}
	if _, ok := f.Get(s.ID); ok {
		t.Fatal("still managed after the retry")
	}
}

// S13: a connection lost in the middle of reading the server list must not start the commander with some servers.
func TestLoadRefusesAServerListThatBrokeInTheMiddle(t *testing.T) {
	f, st, dir := newFleet(t)
	for _, n := range []string{"a", "b", "c"} {
		if _, err := f.Add(input(n, 1)); err != nil {
			t.Fatal(err)
		}
	}
	g := New(st, testBox(t, dir), instance.Deps{NoJitter: true, PlayerEvery: time.Hour, GameEvery: time.Hour, InfoEvery: time.Hour, ServiceEvery: time.Hour})
	ctx, cancel := context.WithCancel(context.Background())
	defer func() { cancel(); g.Shutdown() }()
	storetest.FailRows(t, st, 1, func(q string) bool { return strings.Contains(q, "FROM servers") })
	if err := g.Load(ctx); err == nil {
		t.Fatalf("started with %d of 3 servers", g.Count())
	}
	if g.Count() != 0 {
		t.Fatalf("%d instances were started from a broken list", g.Count())
	}
}
