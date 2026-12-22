// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package audit

import (
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

func seed(t *testing.T) *Log {
	st, err := storetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	l := New(st)
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	add := func(i int, actor, server, action string) {
		l.Add(Entry{TS: base.Add(time.Duration(i) * time.Hour), Actor: actor, ServerID: server, Action: action, Target: "t"})
	}
	add(0, "alice", "eu1", BanCreate)
	add(1, "bob", "eu1", PlayerAction)
	add(2, "alice", "us1", PlayerAction)
	add(3, "alice", "", RBACChange)
	add(4, "Bob", "gone", Console)
	return l
}

func TestSearchFilters(t *testing.T) {
	l := seed(t)
	rows, total, _ := l.Search(Query{})
	if total != 5 || len(rows) != 5 || rows[0].Action != Console {
		t.Fatalf("all: %d %d", total, len(rows))
	}
	if _, n, _ := l.Search(Query{Actor: "BOB"}); n != 2 {
		t.Fatalf("actor (case-insensitive): %d", n)
	}
	if _, n, _ := l.Search(Query{ServerID: "eu1"}); n != 2 {
		t.Fatalf("server: %d", n)
	}
	if _, n, _ := l.Search(Query{Action: PlayerAction}); n != 2 {
		t.Fatalf("action: %d", n)
	}
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	if rows, n, _ := l.Search(Query{From: base.Add(time.Hour), To: base.Add(3 * time.Hour)}); n != 3 || rows[2].Actor != "bob" {
		t.Fatalf("range inclusive: %d", n)
	}
}

func TestSearchPagination(t *testing.T) {
	l := seed(t)
	rows, total, _ := l.Search(Query{Limit: 2, Offset: 1})
	if total != 5 || len(rows) != 2 || rows[0].Actor != "alice" || rows[0].Action != RBACChange {
		t.Fatalf("page: total %d rows %+v", total, rows)
	}
	if rows, _, _ := l.Search(Query{Limit: 2, Offset: 99}); len(rows) != 0 {
		t.Fatal("past the end")
	}
	if rows, _, _ := l.Search(Query{Limit: 100000}); len(rows) != 5 {
		t.Fatal("cap")
	}
}

func TestSearchRestrictedToServers(t *testing.T) {
	l := seed(t)
	rows, total, _ := l.Search(Query{Restrict: true, Servers: []string{"eu1"}})
	if total != 2 {
		t.Fatalf("restricted to eu1: %d", total)
	}
	for _, r := range rows {
		if r.ServerID != "eu1" {
			t.Fatalf("leak %+v", r)
		}
	}
	if _, n, _ := l.Search(Query{Restrict: true}); n != 0 {
		t.Fatalf("restricted to nothing sees %d (global and deleted-server rows included?)", n)
	}
	if _, n, _ := l.Search(Query{Restrict: true, Servers: []string{"eu1", "us1"}, ServerID: "us1"}); n != 1 {
		t.Fatalf("filter inside the restriction: %d", n)
	}
	if _, n, _ := l.Search(Query{Restrict: true, Servers: []string{"eu1"}, ServerID: "us1"}); n != 0 {
		t.Fatalf("a server filter must not widen the restriction: %d", n)
	}
}
