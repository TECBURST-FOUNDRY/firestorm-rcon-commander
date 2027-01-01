// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package bans

import (
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

func newSvc(t *testing.T) (*Service, *time.Time) {
	st, err := storetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s, err := New(st)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return now }
	return s, &now
}

func TestMatchIdentifiers(t *testing.T) {
	s, _ := newSvc(t)
	if _, err := s.Create(Input{Reason: "x"}); err != ErrNoIdentifier {
		t.Fatal("empty ban accepted")
	}
	b, err := s.Create(Input{Name: "Troll", Identity: Identity{HWID: "ABC", IP: "10.0.0.1"}, Reason: "cheat"})
	if err != nil || !b.Active || b.MatchIP {
		t.Fatalf("%+v %v", b, err)
	}
	if s.Match("a", nil, Identity{HWID: "abc"}) == nil {
		t.Fatal("hwid (case-insensitive) must match")
	}
	if s.Match("a", nil, Identity{IP: "10.0.0.1"}) != nil {
		t.Fatal("ip must not match without matchIp")
	}
	if s.Match("a", nil, Identity{}) != nil {
		t.Fatal("empty identity must not match")
	}
	s.Create(Input{Identity: Identity{SteamID: "0x1"}, Reason: "s"})
	s.Create(Input{Identity: Identity{UUID: "u-1"}, Reason: "u"})
	if s.Match("a", nil, Identity{SteamID: "0x1"}) == nil || s.Match("a", nil, Identity{UUID: "U-1"}) == nil {
		t.Fatal("steam/uuid must match")
	}
}

func TestIPOnlyAndMatchIP(t *testing.T) {
	s, _ := newSvc(t)
	b, _ := s.Create(Input{Identity: Identity{IP: "1.2.3.4"}, Reason: "r"})
	if !b.MatchIP || s.Match("x", nil, Identity{IP: "1.2.3.4"}) == nil {
		t.Fatal("ip-only ban must match on ip")
	}
	b2, _ := s.Create(Input{Identity: Identity{HWID: "h", IP: "5.6.7.8"}, MatchIP: true, Reason: "r"})
	if s.Match("x", nil, Identity{IP: "5.6.7.8"}) == nil || b2.ID == 0 {
		t.Fatal("matchIp ban must match on ip")
	}
}

func TestScopeExpiryLift(t *testing.T) {
	s, now := newSvc(t)
	b, _ := s.Create(Input{Identity: Identity{HWID: "h"}, ServerID: "one", Duration: time.Hour, Reason: "r"})
	if s.Match("two", nil, Identity{HWID: "h"}) != nil {
		t.Fatal("scoped ban matched another server")
	}
	if s.Match("one", nil, Identity{HWID: "h"}) == nil {
		t.Fatal("scoped ban must match its server")
	}
	*now = now.Add(2 * time.Hour)
	if s.Match("one", nil, Identity{HWID: "h"}) != nil {
		t.Fatal("expired ban matched")
	}
	got, _ := s.Get(b.ID)
	if got.Active {
		t.Fatal("expired ban reported active")
	}
	b2, _ := s.Create(Input{Identity: Identity{HWID: "z"}, Reason: "r"})
	if err := s.Lift(b2.ID, "t"); err != nil {
		t.Fatal(err)
	}
	if s.Match("one", nil, Identity{HWID: "z"}) != nil {
		t.Fatal("lifted ban matched")
	}
	all := s.List(Filter{})
	inactive := s.List(Filter{Active: "false"})
	if len(all) != 2 || len(inactive) != 2 || inactive[0].LiftedAt == nil && inactive[1].LiftedAt == nil {
		t.Fatalf("lifted ban must stay listed: %d %d", len(all), len(inactive))
	}
	if s.Lift(999, "t") != ErrNotFound {
		t.Fatal("unknown id")
	}
}

func TestHitsAndPersistence(t *testing.T) {
	dir := t.TempDir()
	st, _ := storetest.Open(dir)
	s, _ := New(st)
	b, _ := s.Create(Input{Name: "N", Identity: Identity{HWID: "h"}, Reason: "r"})
	s.RecordHit(b.ID)
	s.RecordHit(b.ID)
	s.FlushHits()
	st.Close()
	st, _ = storetest.Open(dir)
	defer st.Close()
	s2, _ := New(st)
	got, err := s2.Get(b.ID)
	if err != nil || got.Hits != 2 || got.LastHitAt == nil || got.Name != "N" {
		t.Fatalf("%+v %v", got, err)
	}
	if l := s2.List(Filter{Q: "n", Active: "true"}); len(l) != 1 {
		t.Fatal("search")
	}
}

func TestReachServerTagsAll(t *testing.T) {
	s, _ := newSvc(t)
	id := Identity{HWID: "h"}
	s.Create(Input{Identity: id, Reach: ReachTags, Tags: []string{"eu"}, Reason: "r", CreatedBy: "mod"})
	if b := s.Match("x", []string{"eu", "pvp"}, id); b == nil || b.CreatedBy != "mod" || b.Reach != ReachTags {
		t.Fatalf("tag ban must hold on a server with the tag: %+v", b)
	}
	if s.Match("x", []string{"us"}, id) != nil || s.Match("x", nil, id) != nil {
		t.Fatal("tag ban must not hold elsewhere")
	}
	// tags are live: the same server with a new tag list
	if s.Match("x", []string{"us", "eu"}, id) == nil {
		t.Fatal("a server that gains the tag is covered at once")
	}
	if _, err := s.Create(Input{Identity: id, Reach: ReachTags, Reason: "r"}); err != ErrBadReach {
		t.Fatalf("tags reach needs tags: %v", err)
	}
	if _, err := s.Create(Input{Identity: id, Reach: ReachServer, Reason: "r"}); err != ErrBadReach {
		t.Fatalf("server reach needs a server: %v", err)
	}
	a, _ := s.Create(Input{Identity: Identity{HWID: "z"}, Reason: "r"})
	if a.Reach != ReachAll || s.Match("any", nil, Identity{HWID: "z"}) == nil {
		t.Fatal("default reach is all")
	}
	if err := s.Lift(a.ID, "boss"); err != nil {
		t.Fatal(err)
	}
	if g, _ := s.Get(a.ID); g.LiftedBy != "boss" {
		t.Fatal("lifted_by recorded")
	}
}

func TestListAllowAndNamesOnlySearch(t *testing.T) {
	s, _ := newSvc(t)
	s.Create(Input{Name: "Anna", Identity: Identity{HWID: "secret-hwid"}, ServerID: "one", Reason: "spam"})
	s.Create(Input{Name: "Bob", Identity: Identity{HWID: "other"}, Reason: "spam"})
	if n := len(s.List(Filter{Allow: func(b *Ban) bool { return b.Reach == ReachServer }})); n != 1 {
		t.Fatalf("allow: %d", n)
	}
	if n := len(s.List(Filter{Q: "secret"})); n != 1 {
		t.Fatalf("without a restriction q matches identifiers: %d", n)
	}
	if n := len(s.List(Filter{Q: "secret", Identifiers: func(*Ban) bool { return false }})); n != 0 {
		t.Fatalf("without the permission q must not match identifiers: %d", n)
	}
	if n := len(s.List(Filter{Q: "anna", Identifiers: func(*Ban) bool { return false }})); n != 1 {
		t.Fatal("names still match")
	}
}

// Review 1 of the PostgreSQL PR, B4: a database that does not answer must not stop Match (the enforcement of every
// server): neither a hit counter nor a lift of a ban holds the lock Match needs while it waits for the database.
func TestEnforcementDoesNotWaitForTheDatabase(t *testing.T) {
	st, _ := storetest.Open(t.TempDir())
	defer st.Close()
	s, _ := New(st)
	b, _ := s.Create(Input{Name: "N", Identity: Identity{HWID: "h"}, Reason: "r"})
	release := storetest.Hang(t, st, func(q string) bool { return strings.Contains(q, "UPDATE bans") })
	defer release()
	s.RecordHit(b.ID) // returns at once, the write waits in its own goroutine
	go s.Lift(b.ID+99, "x")
	done := make(chan *Ban, 1)
	go func() { done <- s.Match("any", nil, Identity{HWID: "h"}) }()
	select {
	case m := <-done:
		if m == nil {
			t.Fatal("the ban did not match")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Match waits for the database")
	}
	// lifting a ban while the database hangs does not block Match either
	lifted := make(chan struct{})
	go func() { s.Lift(b.ID, "x"); close(lifted) }()
	time.Sleep(100 * time.Millisecond)
	ok := make(chan struct{})
	go func() { s.Match("any", nil, Identity{HWID: "h"}); close(ok) }()
	select {
	case <-ok:
	case <-time.After(2 * time.Second):
		t.Fatal("Match waits for a Lift that waits for the database")
	}
	release()
	<-lifted
}

// A ban is found by what can be seen of its name and reason; what a caller may not read stays redacted.
func TestListByTheVisibleName(t *testing.T) {
	s, _ := newSvc(t)
	for _, n := range []string{"Bor\u2069\u202eabc42", "\u2069\u202e", "Kane", "👩\u200d🚀", "می\u200cخواهم"} {
		if _, err := s.Create(Input{Name: n, Identity: Identity{HWID: "h-" + n}, Reason: "spa\u200bm"}); err != nil {
			t.Fatal(err)
		}
	}
	for q, want := range map[string]int{"borabc42": 1, "Bor\u2069\u202eabc42": 1, "\u2068Kane\u2069": 1, "\u2069\u202e": 2, "👩🚀": 1, "👩\u200d🚀": 1,
		"میخواهم": 1, "می\u200cخواهم": 1, "spam": 5, "": 5, "  ": 5, "\u200e": 0, "Kane\x00": 0, "h-borabc": 1} {
		if got := s.List(Filter{Q: q}); len(got) != want {
			t.Errorf("%q finds %d, want %d", q, len(got), want)
		}
	}
	hidden := Filter{Q: "borabc42", Identifiers: func(*Ban) bool { return false }, Redact: func(x string) string { return strings.ReplaceAll(x, "Bor\u2069", "[ip]") }}
	if got := s.List(hidden); len(got) != 0 {
		t.Errorf("the search saw the name before it was redacted: %d", len(got))
	}
}

// A restart reads the bans from the database: every ban has to hold (and not hold) exactly as the one just made did.
func TestBansHoldTheSameAfterARestart(t *testing.T) {
	s, now := newSvc(t)
	s.Create(Input{Identity: Identity{IP: "1.1.1.1"}, Reason: "address only"})
	s.Create(Input{Identity: Identity{HWID: "h2", IP: "2.2.2.2"}, MatchIP: true, Reason: "address too"})
	s.Create(Input{Identity: Identity{HWID: "h3", IP: "3.3.3.3"}, Reason: "address not asked for"})
	s.Create(Input{Identity: Identity{HWID: "h4"}, Reason: "one server", ServerID: "a"})
	s.Create(Input{Identity: Identity{HWID: "h5"}, Reason: "tags", Reach: ReachTags, Tags: []string{"eu", "us"}})
	s.Create(Input{Identity: Identity{HWID: "h6"}, Reason: "an hour", Duration: time.Hour})
	lifted, _ := s.Create(Input{Identity: Identity{HWID: "h7"}, Reason: "lifted"})
	if err := s.Lift(lifted.ID, "admin"); err != nil {
		t.Fatal(err)
	}
	again, err := New(s.db)
	if err != nil {
		t.Fatal(err)
	}
	later := now.Add(2 * time.Hour)
	for _, c := range []struct {
		what   string
		server string
		tags   []string
		id     Identity
		at     time.Time
		want   bool
	}{
		{"address only", "a", nil, Identity{IP: "1.1.1.1"}, *now, true},
		{"address too", "a", nil, Identity{IP: "2.2.2.2"}, *now, true},
		{"address not asked for", "a", nil, Identity{IP: "3.3.3.3"}, *now, false},
		{"its server", "a", nil, Identity{HWID: "h4"}, *now, true},
		{"another server", "b", nil, Identity{HWID: "h4"}, *now, false},
		{"first tag", "b", []string{"eu"}, Identity{HWID: "h5"}, *now, true},
		{"second tag", "b", []string{"us"}, Identity{HWID: "h5"}, *now, true},
		{"another tag", "b", []string{"asia"}, Identity{HWID: "h5"}, *now, false},
		{"before it expires", "a", nil, Identity{HWID: "h6"}, *now, true},
		{"after it expired", "a", nil, Identity{HWID: "h6"}, later, false},
		{"lifted", "a", nil, Identity{HWID: "h7"}, *now, false},
	} {
		for name, svc := range map[string]*Service{"just made": s, "after a restart": again} {
			svc.Now = func() time.Time { return c.at }
			if got := svc.Match(c.server, c.tags, c.id) != nil; got != c.want {
				t.Errorf("%s, %s: the ban holds: %v, want %v", c.what, name, got, c.want)
			}
		}
	}
}
