// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package erase

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/chatmod"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/gamelog"
)

// picksOf selects everything the preview lists.
func picksOf(p Preview) []Ref {
	var picks []Ref
	for _, id := range p.Identities {
		picks = append(picks, Ref{id.Kind, id.Value})
	}
	return picks
}

// A value with a capital letter outside ASCII is found whatever case it is typed in: the databases fold only ASCII in
// lower(), so the lookup compares in Go. An erasure that does not find the session must not report success.
func TestAValueWithACapitalOutsideASCIIIsFound(t *testing.T) {
	for _, kind := range []string{"hwid", "uuid"} {
		for name, start := range map[string]func(sid int64, value string) Start{
			"the history row": func(sid int64, _ string) Start { return Start{SessionID: sid} },
			"typed in lower":  func(_ int64, v string) Start { return Start{Kind: kind, Value: strings.ToLower(v)} },
			"typed as stored": func(_ int64, v string) Start { return Start{Kind: kind, Value: v} },
		} {
			t.Run(kind+" "+name, func(t *testing.T) {
				e := newEnv(t, false)
				ctx := context.Background()
				hw, uu, value := "HW-Ä1", "", "HW-Ä1"
				if kind == "uuid" {
					hw, uu, value = "", "UU-Ö1", "UU-Ö1"
				}
				sid := e.session("s1", "31", "Zed", uu, hw, "", t0, tp(t0.Add(time.Hour)))
				other := e.session("s1", "32", "Yan", "", "plain-hw", "", t0, tp(t0.Add(time.Hour)))
				ban := mustBan(e, "Zed", hw, uu, "")
				st := start(sid, value)
				p, err := e.svc.Preview(ctx, st, nil)
				if err != nil {
					t.Fatal(err)
				}
				if p.Counts.Sessions != 1 || p.Counts.Bans != 1 {
					t.Fatalf("the session or the ban is not found: %+v", p.Counts)
				}
				res, err := e.svc.Erase(ctx, st, picksOf(p), true, p.Token, nil)
				if err != nil || res.Sessions != 1 || res.Bans != 1 || e.exists("player_sessions", sid) || e.exists("bans", ban) || !e.exists("player_sessions", other) {
					t.Fatalf("%+v %v", res, err)
				}
			})
		}
	}
}

// Two people without a UUID who show the same hardware id: erasing one of them by her SteamID leaves the other's check here
// and at the service.
func TestErasingOnePersonLeavesTheOtherWhoSharesAHardwareId(t *testing.T) {
	e := newEnv(t, true)
	ctx := context.Background()
	const hw = "hw-shared"
	const sPia, sQuin = "0x0110000100000101", "0x0110000100000202"
	e.session("s1", "21", "Pia", "", hw, sPia, t0, tp(t0.Add(time.Hour)))
	qs := e.session("s1", "22", "Quin", "", hw, sQuin, t0.Add(2*time.Hour), tp(t0.Add(3*time.Hour)))
	roster := []chatmod.Player{{ID: "21", Name: "Pia", Team: "GDI", HWID: hw, SteamID: sPia}, {ID: "22", Name: "Quin", Team: "GDI", HWID: hw, SteamID: sQuin}}
	say := func(id, name, text string) string {
		c := e.chat.Observe(chatmod.Snapshot{ServerID: "s1", At: e.clock, Channel: gamelog.ChannelAll, Team: "GDI", PlayerID: id, Name: name, Text: text, Players: roster})
		e.chat.Sync()
		return c
	}
	pia := say("21", "Pia", "only pia writes here")
	e.later(time.Hour)
	quin := say("22", "Quin", "only quin writes here")
	e.later(time.Hour)
	e.pump()
	p, err := e.svc.Preview(ctx, Start{SessionID: qs}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if p.Counts.Checks != 1 {
		t.Fatalf("the preview counts %d checks, one is his", p.Counts.Checks)
	}
	if _, err := e.svc.Erase(ctx, Start{SessionID: qs}, []Ref{{"steamId", sQuin}}, false, p.Token, nil); err != nil {
		t.Fatal(err)
	}
	e.pump()
	var piaLocal, quinLocal int
	e.st.DB.QueryRow(`SELECT COUNT(*) FROM chat_checks WHERE id=?`, pia).Scan(&piaLocal)
	e.st.DB.QueryRow(`SELECT COUNT(*) FROM chat_checks WHERE id=?`, quin).Scan(&quinLocal)
	_, piaRemote := e.fake.Stored("client-a")[pia]
	_, quinRemote := e.fake.Stored("client-a")[quin]
	if piaLocal != 1 || !piaRemote {
		t.Errorf("Pia's check went: local %d, at the service %v", piaLocal, piaRemote)
	}
	if quinLocal != 0 || quinRemote {
		t.Errorf("Quin's check stayed: local %d, at the service %v", quinLocal, quinRemote)
	}
	var payloads []string
	rows, _ := e.st.DB.Query(`SELECT payload FROM chat_deletions WHERE kind='authors'`)
	for rows.Next() {
		var s string
		rows.Scan(&s)
		payloads = append(payloads, s)
	}
	rows.Close()
	if strings.Contains(strings.Join(payloads, " "), e.keyer.AuthorKey("hwid", hw)) {
		t.Error("the key of the shared hardware id was queued for deletion")
	}
}

// The events the servers reported are written first: a join that is still queued is a session the erasure must see.
func TestErasingWaitsForTheQueuedPlayerEvents(t *testing.T) {
	e := newEnv(t, false)
	ctx := context.Background()
	sid := e.session("s1", "31", "Zed", "uuid-zed", "", "", t0, tp(t0.Add(time.Hour)))
	var late int64
	waits := 0
	e.svc.o.Settle = func(context.Context) error { // the writer of the history catches up
		waits++
		if late == 0 {
			late = e.session("s2", "5", "Zed", "uuid-zed", "", "", t0.Add(2*time.Hour), tp(t0.Add(3*time.Hour)))
		}
		return nil
	}
	p, err := e.svc.Preview(ctx, Start{SessionID: sid}, nil)
	if err != nil || p.Counts.Sessions != 2 {
		t.Fatalf("the preview did not wait: %+v %v", p.Counts, err)
	}
	res, err := e.svc.Erase(ctx, Start{SessionID: sid}, picksOf(p), false, p.Token, nil)
	if err != nil || res.Sessions != 2 || e.exists("player_sessions", late) || waits != 2 {
		t.Fatalf("%+v %v, waited %d times", res, err, waits)
	}
}

// When the events cannot be written in time nothing is looked at and nothing changes.
func TestErasingChangesNothingWhenTheQueuedEventsAreNotWritten(t *testing.T) {
	e := newEnv(t, true)
	ctx := context.Background()
	sid := e.session("s1", "31", "Zed", "uuid-zed", "", "", t0, tp(t0.Add(time.Hour)))
	p, err := e.svc.Preview(ctx, Start{SessionID: sid}, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.svc.o.Settle = func(ctx context.Context) error { return context.DeadlineExceeded }
	if _, err := e.svc.Preview(ctx, Start{SessionID: sid}, nil); !errors.Is(err, ErrNotSettled) {
		t.Fatalf("%v", err)
	}
	if _, err := e.svc.Erase(ctx, Start{SessionID: sid}, picksOf(p), false, p.Token, nil); !errors.Is(err, ErrNotSettled) {
		t.Fatalf("%v", err)
	}
	if !e.exists("player_sessions", sid) {
		t.Fatal("the session went")
	}
	e.svc.o.Settle = nil
	e.svc.o.FlushLog = func(context.Context) error { return context.DeadlineExceeded }
	if _, err := e.svc.Erase(ctx, Start{SessionID: sid}, picksOf(p), false, p.Token, nil); !errors.Is(err, ErrNotSettled) {
		t.Fatalf("the log lines that are not written: %v", err)
	}
}

// A person who is on a server is not erased, though the history has no open session of him yet.
func TestAPersonOnAServerIsNotErasedWhateverTheHistoryHas(t *testing.T) {
	e := newEnv(t, true)
	ctx := context.Background()
	sid := e.session("s1", "31", "Zed", "uuid-zed", "hw-zed", "", t0, tp(t0.Add(time.Hour)))
	p, err := e.svc.Preview(ctx, Start{SessionID: sid}, nil)
	if err != nil || p.Online {
		t.Fatalf("%v %v", p.Online, err)
	}
	// somebody else with the same hardware id is on a server: not the person
	e.svc.o.Online = func(match func(hwid, uuid, steam string) bool) bool { return match("hw-zed", "uuid-other", "") }
	if res, err := e.svc.Erase(ctx, Start{SessionID: sid}, picksOf(p), false, p.Token, nil); err != nil {
		t.Fatalf("%+v %v", res, err)
	}
	sid = e.session("s1", "31", "Zed", "uuid-zed", "hw-zed", "", t0, tp(t0.Add(time.Hour)))
	p, err = e.svc.Preview(ctx, Start{SessionID: sid}, nil)
	if err != nil {
		t.Fatal(err)
	}
	// the person himself
	e.svc.o.Online = func(match func(hwid, uuid, steam string) bool) bool { return match("", "UUID-ZED ", "") }
	p, err = e.svc.Preview(ctx, Start{SessionID: sid}, nil)
	if err != nil || !p.Online || !idOf(t, p, "uuid", "uuid-zed").Online {
		t.Fatalf("%+v %v", p, err)
	}
	if _, err := e.svc.Erase(ctx, Start{SessionID: sid}, picksOf(p), false, p.Token, nil); !errors.Is(err, ErrPlayerOnline) {
		t.Fatalf("%v", err)
	}
	if !e.exists("player_sessions", sid) {
		t.Fatal("the session went")
	}
}
