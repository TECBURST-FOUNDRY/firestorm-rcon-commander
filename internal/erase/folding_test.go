// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package erase

import (
	"context"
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
	sid := e.session("s1", "31", "Zed", "uuid-z", "", "", t0, tp(t0.Add(time.Hour)))
	g := &graph{startSessions: []int64{sid}}
	if err := checkStartRemoved(g, nil); err == nil {
		t.Fatal("no error although the start session is not removed")
	}
	if err := checkStartRemoved(g, []int64{sid + 1, sid}); err != nil {
		t.Fatal(err)
	}
	if err := checkStartRemoved(&graph{}, nil); err != nil {
		t.Fatal(err)
	}
}
