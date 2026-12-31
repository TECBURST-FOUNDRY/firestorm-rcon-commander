// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package history

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/gamelog"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/privacy"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

func ev(line string) gamelog.Event { return gamelog.Parse(strings.Split(line, " | ")) }

func TestSessionLifecycle(t *testing.T) {
	dir := t.TempDir()
	st, _ := storetest.Open(dir)
	r, err := New(st)
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 12, 19, 7, 41, 44, 0, time.UTC)
	r.Track("s1", ev("PLAYER | Enter; | GDI,256,TECBURST | from | 192.168.1.1 | hwid |  | nosteam | UUID | "), t0)
	r.Track("s1", ev("PLAYER | HWID; | player | GDI,256,TECBURST | hwid | mEFD82363000001A4 | UUID | a076c4156-3071"), t0)
	r.Track("s1", ev("PLAYER | ChangeName; | GDI,256,TECBURST | to: | Boss"), t0)
	r.Track("s2", ev("PLAYER | Enter; | Nod,256,Other | from | 1.1.1.1 | hwid |  | nosteam | UUID | "), t0)
	got := pg(r.Search("s1", "", 0, 0))
	if len(got) != 1 || got[0].HWID != "mEFD82363000001A4" || got[0].Name != "Boss" || got[0].LeftAt != nil || got[0].IP != "192.168.1.1" {
		t.Fatalf("%+v", got)
	}
	r.Track("s1", ev("PLAYER | Exit; | GDI,256,Boss"), t0.Add(time.Minute))
	got = pg(r.Search("s1", "mefd8", 10, 0))
	if len(got) != 1 || got[0].LeftAt == nil {
		t.Fatalf("exit/search: %+v", got)
	}
	if len(pg(r.Search("s1", "nomatch", 10, 0))) != 0 || len(pg(r.Search("s2", "", 10, 0))) != 1 {
		t.Fatal("filter/scope")
	}
	// ID reuse without Exit closes the old session
	r.Track("s1", ev("PLAYER | Enter; | GDI,300,A | from | 2.2.2.2 | hwid | steamid 0x01 | UUID | "), t0)
	r.Track("s1", ev("PLAYER | Enter; | GDI,300,B | from | 3.3.3.3 | hwid |  | nosteam | UUID | "), t0.Add(time.Hour))
	l, ok := r.Latest("s1", "300")
	if !ok || l.Name != "B" {
		t.Fatal("latest")
	}
	if all := pg(r.Search("s1", "0x01", 10, 0)); len(all) != 1 || all[0].LeftAt == nil || all[0].SteamID != "0x01" {
		t.Fatalf("%+v", all)
	}
	r.Close()
	st.Close()
	// open sessions survive a restart
	st, _ = storetest.Open(dir)
	defer st.Close()
	r2, _ := New(st)
	defer r2.Close()
	r2.Track("s2", ev("PLAYER | Exit; | Nod,256,Other"), t0.Add(time.Hour))
	if s := pg(r2.Search("s2", "", 10, 0)); s[0].LeftAt == nil {
		t.Fatal("open session lost on restart")
	}
}

func TestModLog(t *testing.T) {
	st, _ := storetest.Open(t.TempDir())
	defer st.Close()
	r, _ := New(st)
	ts := time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC)
	r.Log("s1", ts, "chat", "CHAT | hi", "")
	r.Log("s1", ts, "rcon", "RCON | noise", "")
	r.Log("s1", ts, "panel", "> Kick pid1", "")
	r.Close()
	l, _ := r.DayLog("s1", ts)
	if len(l) != 2 || l[0].Kind != "chat" {
		t.Fatalf("%+v", l)
	}
}

func TestSearchAll(t *testing.T) {
	st, _ := storetest.Open(t.TempDir())
	defer st.Close()
	r, _ := New(st)
	defer r.Close()
	t0 := time.Date(2026, 12, 19, 7, 0, 0, 0, time.UTC)
	r.Track("s1", ev("PLAYER | Enter; | GDI,1,Cheat_er | from | 1.1.1.1 | hwid |  | nosteam | UUID | "), t0)
	r.Track("s2", ev("PLAYER | Enter; | Nod,2,cheat_er2 | from | 2.2.2.2 | hwid |  | nosteam | UUID | "), t0.Add(time.Hour))
	r.Track("s2", ev("PLAYER | Enter; | Nod,3,Cheat%er | from | 3.3.3.3 | hwid |  | nosteam | UUID | "), t0.Add(2*time.Hour))
	got := pg(r.SearchAll("cheat", 0, 0))
	if len(got) != 3 || got[0].PlayerID != "3" || got[2].ServerID != "s1" {
		t.Fatalf("across servers, newest first: %+v", got)
	}
	// LIKE wildcards are literal
	if got := pg(r.SearchAll("h_a", 0, 0)); len(got) != 0 {
		t.Fatalf("underscore must not be a wildcard: %+v", got)
	}
	if got := pg(r.SearchAll("t%e", 0, 0)); len(got) != 1 || got[0].Name != "Cheat%er" {
		t.Fatalf("percent: %+v", got)
	}
	if got := pg(r.SearchAll("", 2, 0)); len(got) != 2 {
		t.Fatalf("limit: %+v", got)
	}
	if got := pg(r.SearchAll("1.1.1.1", 0, 0)); len(got) != 1 {
		t.Fatalf("ip: %+v", got)
	}
}

// pg drops the total, for tests that only look at the rows.
func pg(s []Session, _ int, _ error) []Session { return s }

func TestSearchPaging(t *testing.T) {
	st, _ := storetest.Open(t.TempDir())
	defer st.Close()
	r, _ := New(st)
	defer r.Close()
	t0 := time.Date(2026, 12, 19, 7, 0, 0, 0, time.UTC)
	for i := 1; i <= 5; i++ { // same joined_at for all: the id breaks the tie
		r.Track("s1", ev("PLAYER | Enter; | GDI,"+string(rune('0'+i))+",P_"+string(rune('0'+i))+" | from | 1.1.1.1 | hwid |  | nosteam | UUID | "), t0)
	}
	r.Track("s2", ev("PLAYER | Enter; | GDI,9,Other | from | 1.1.1.1 | hwid |  | nosteam | UUID | "), t0)
	page, total, _ := r.Search("s1", "", 2, 0)
	if total != 5 || len(page) != 2 || page[0].PlayerID != "5" || page[1].PlayerID != "4" {
		t.Fatalf("page 1: total %d %+v", total, page)
	}
	page, total, _ = r.Search("s1", "", 2, 2)
	if total != 5 || len(page) != 2 || page[0].PlayerID != "3" || page[1].PlayerID != "2" {
		t.Fatalf("page 2: total %d %+v", total, page)
	}
	if page, total, _ = r.Search("s1", "", 2, 4); total != 5 || len(page) != 1 || page[0].PlayerID != "1" {
		t.Fatalf("last page: total %d %+v", total, page)
	}
	if page, total, _ = r.Search("s1", "", 2, 50); total != 5 || len(page) != 0 {
		t.Fatalf("offset beyond the end keeps the total: total %d %+v", total, page)
	}
	if page, total, _ = r.SearchAll("p_", 50, 0); total != 5 || len(page) != 5 {
		t.Fatalf("filtered total: %d %+v", total, page)
	}
	if page, total, _ = r.SearchAll("p_", 50, -3); total != 5 || len(page) != 5 {
		t.Fatalf("negative offset is 0: %d", total)
	}
	if _, total, _ = r.SearchAll("", 1000, 0); total != 6 {
		t.Fatalf("total ignores the limit: %d", total)
	}
	if page, _, _ = r.SearchAll("", 1000, 0); len(page) != 6 {
		t.Fatalf("limit is capped at %d, 6 rows fit: %d", MaxLimit, len(page))
	}
}

func TestFindRestrictionsAndNamesOnlyQuery(t *testing.T) {
	st, _ := storetest.Open(t.TempDir())
	t.Cleanup(func() { st.Close() })
	r, _ := New(st)
	t.Cleanup(r.Close)
	now := time.Now()
	r.Track("a", gamelog.Event{Kind: gamelog.KindEnter, PlayerID: "1", Name: "Anna", IP: "203.0.113.24", HWID: "hw-secret"}, now)
	r.Track("b", gamelog.Event{Kind: gamelog.KindEnter, PlayerID: "2", Name: "Bob", IP: "203.0.113.25", HWID: "hw-other"}, now)
	all, total, _ := r.Find(context.Background(), Query{Allowed: []string{"a", "b"}, Identifiers: []string{"a", "b"}, Q: "hw-"})
	if total != 2 || len(all) != 2 {
		t.Fatalf("identifier match: %d", total)
	}
	_, total, _ = r.Find(context.Background(), Query{Allowed: []string{"a", "b"}, Identifiers: nil, Q: "hw-"})
	if total != 0 {
		t.Fatalf("without identifiers the value must not match: %d", total)
	}
	_, total, _ = r.Find(context.Background(), Query{Allowed: []string{"a", "b"}, Identifiers: []string{"b"}, Q: "hw-secret"})
	if total != 0 {
		t.Fatal("identifiers only on the allowed subset")
	}
	rows, total, _ := r.Find(context.Background(), Query{Allowed: []string{"a"}, Identifiers: []string{"a"}, Q: "bob"})
	if total != 0 || len(rows) != 0 {
		t.Fatal("servers outside Allowed are invisible")
	}
	rows, total, _ = r.Find(context.Background(), Query{Allowed: []string{"a", "b"}, Q: "anna"})
	if total != 1 || rows[0].ID == 0 {
		t.Fatalf("names match without identifiers, rows carry an id: %+v", rows)
	}
	if _, total, _ = r.Find(context.Background(), Query{Allowed: nil, Q: ""}); total != 0 {
		t.Fatal("no allowed servers, no rows")
	}
	if s, ok, _ := r.ByID(rows[0].ID); !ok || s.Name != "Anna" {
		t.Fatal("ByID")
	}
	k := privacy.NewKeyerFromSecret("x")
	key := k.Key(privacy.KindHWID, "hw-secret")
	if hit, ok := vk(r.ValuesOfKeys(k, privacy.KindHWID, []string{key, "k_nothing"}, []string{"a", "b"}))[key]; !ok || hit.Value != "hw-secret" || len(hit.Servers) == 0 {
		t.Fatal("alias key resolves to the value and its servers")
	}
	if _, ok := vk(r.ValuesOfKeys(k, privacy.KindHWID, []string{key}, []string{"b"}))[key]; ok {
		t.Fatal("alias keys resolve only inside visible servers")
	}
	red := rows[0].Redacted(k)
	if red.IP != "" || red.HWID != "" || red.Keys == nil || red.Keys.HWID != k.Key(privacy.KindHWID, "hw-secret") {
		t.Fatalf("redacted: %+v", red)
	}
}

// m5: a kind without a key to resolve is not scanned (the scan HMACs every distinct value of the kind).
func TestValuesOfKeysSkipsTheScanWithoutKeys(t *testing.T) {
	st, _ := storetest.Open(t.TempDir())
	r, err := New(st)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	tx, _ := st.DB.Begin()
	for i := 0; i < 30000; i++ {
		tx.Exec(`INSERT INTO player_sessions(server_id,player_id,name,ip,hwid,uuid,joined_at) VALUES('a',?,?,?,?,?,?)`,
			i, "n", "", "hw-"+strings.Repeat("x", 20)+time.Duration(i).String(), "", "2026-12-19T10:00:00Z")
	}
	tx.Commit()
	k := privacy.NewKeyerFromSecret("x")
	start := time.Now()
	_, _ = r.ValuesOfKeys(k, privacy.KindHWID, []string{"k_none"}, []string{"a"})
	scan := time.Since(start)
	start = time.Now()
	if got := vk(r.ValuesOfKeys(k, privacy.KindHWID, []string{"", ""}, []string{"a"})); len(got) != 0 {
		t.Fatalf("%v", got)
	}
	if empty := time.Since(start); empty*20 > scan {
		t.Fatalf("empty keys took %v, a real scan %v: the scan must be skipped", empty, scan)
	}
}

func vk(m map[string]KeyHit, _ error) map[string]KeyHit { return m }
