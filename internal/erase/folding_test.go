// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package erase

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// Go folds some letters to ASCII that the databases leave alone (the dotted capital I, the Kelvin sign): the stored value
// has to be found by reading it and comparing in Go, whichever way the person is found, and nothing may report success with
// the session still there.
func TestValuesThatFoldToASCIIInGoOnlyAreFound(t *testing.T) {
	for _, kind := range []string{"hwid", "uuid"} {
		for vname, value := range map[string]string{"kelvin sign": "ID-\u212A1", "dotted capital I": "ID-\u0130STANBUL", "mixed": "u\u0130d-\u212A"} {
			for name, start := range map[string]func(sid int64, v string) Start{
				"the history row": func(sid int64, _ string) Start { return Start{SessionID: sid} },
				"typed as stored": func(_ int64, v string) Start { return Start{Kind: kind, Value: v} },
				"typed in lower":  func(_ int64, v string) Start { return Start{Kind: kind, Value: strings.ToLower(v)} },
			} {
				t.Run(kind+" "+vname+" "+name, func(t *testing.T) {
					e := newEnv(t, false)
					ctx := context.Background()
					hw, uu := value, ""
					if kind == "uuid" {
						hw, uu = "", value
					}
					sid := e.session("s1", "31", "Zed", uu, hw, "", t0, tp(t0.Add(time.Hour)))
					// a second visit of the same person, found only through the identifier
					sid2 := e.session("s1", "32", "Zed", uu, hw, "", t0.Add(2*time.Hour), tp(t0.Add(3*time.Hour)))
					other := e.session("s1", "33", "Yan", "", "plain-hw", "", t0, tp(t0.Add(time.Hour)))
					ban := mustBan(e, "Zed", hw, uu, "")
					st := start(sid, value)
					p, err := e.svc.Preview(ctx, st, nil)
					if err != nil {
						t.Fatal(err)
					}
					if p.Counts.Sessions != 2 || p.Counts.Bans != 1 {
						t.Fatalf("the sessions or the ban are not found: %+v", p.Counts)
					}
					res, err := e.svc.Erase(ctx, st, picksOf(p), true, p.Token, nil)
					if err != nil || res.Sessions != 2 || res.Bans != 1 {
						t.Fatalf("%+v %v", res, err)
					}
					if e.exists("player_sessions", sid) || e.exists("player_sessions", sid2) || e.exists("bans", ban) || !e.exists("player_sessions", other) {
						t.Fatal("the rows are not as they should be")
					}
				})
			}
		}
	}
}

// The visits of an identifier that another person also shows are counted, however the identifier folds.
func TestTheVisitsOfASharedIdentifierAreCountedWhateverItFoldsTo(t *testing.T) {
	e := newEnv(t, false)
	const hw = "HW-\u212A1"
	e.session("s1", "31", "Zed", "uuid-zed", hw, "", t0, tp(t0.Add(time.Hour)))
	e.session("s1", "32", "Yan", "uuid-yan", hw, "", t0.Add(2*time.Hour), tp(t0.Add(3*time.Hour)))
	n, err := countOf(e.st.DB, idk{"hwid", canon("hwid", hw)})
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("%d visits", n)
	}
}

// An erasure whose start session is not among the sessions it removes fails and changes nothing.
func TestAnErasureThatMissesASessionOfTheStartChangesNothing(t *testing.T) {
	e := newEnv(t, false)
	// a tab at the end: Go trims it, the TRIM of the database does not, so the search by value misses the row
	sid := e.session("s1", "31", "Zed", "", "hwid-tab-1\t", "", t0, tp(t0.Add(time.Hour)))
	line := e.modlog("s1", t0.Add(time.Minute), "chat", chatLine("GDI", "31", "Zed", "hello")...)
	start := Start{SessionID: sid}
	p, err := e.svc.Preview(context.Background(), start, nil)
	if err != nil {
		t.Fatal(err)
	}
	var picks []Ref
	for _, id := range p.Identities {
		picks = append(picks, Ref{id.Kind, id.Value})
	}
	if p, err = e.svc.Preview(context.Background(), start, picks); err != nil {
		t.Fatal(err)
	}
	if _, err = e.svc.Erase(context.Background(), start, picks, true, p.Token, nil); !errors.Is(err, ErrStartNotRemoved) {
		t.Fatalf("got %v", err)
	}
	if !e.exists("player_sessions", sid) || !e.exists("modlog", line) {
		t.Error("something was removed")
	}
}

// Two people show the same hardware id and it is typed as the start: the session of the other one is a session of the start
// too, and it stays without stopping the erasure.
func TestATypedHardwareIdThatTwoPeopleShareErasesTheSelectedOneOnly(t *testing.T) {
	start := Start{Kind: "hwid", Value: hwidA}
	t.Run("the person", func(t *testing.T) {
		e := newEnv(t, false)
		w := e.world()
		p, err := e.svc.Preview(context.Background(), start, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.Erase(context.Background(), start, []Ref{{"uuid", uuidA}, {"steamId", steamA}, {"hwid", hwidA}}, true, p.Token, nil); err != nil {
			t.Fatal(err)
		}
		if e.exists("player_sessions", w.annaS1) || e.exists("player_sessions", w.annaS2) || !e.exists("player_sessions", w.boris) {
			t.Error("the wrong sessions went")
		}
	})
	t.Run("the hardware id alone", func(t *testing.T) {
		e := newEnv(t, false)
		w := e.world()
		ban := mustBan(e, "x", hwidA, "", "")
		p, err := e.svc.Preview(context.Background(), start, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.Erase(context.Background(), start, []Ref{{"hwid", hwidA}}, true, p.Token, nil); err != nil {
			t.Fatal(err)
		}
		if e.exists("bans", ban) || !e.exists("player_sessions", w.annaS1) || !e.exists("player_sessions", w.boris) {
			t.Error("only the ban that holds nothing but the hardware id goes")
		}
	})
}
