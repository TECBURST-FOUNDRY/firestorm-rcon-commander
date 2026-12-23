// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package erase

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/chatmod"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/chatmod/chatmodtest"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/gamelog"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/privacy"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/secretbox"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

func TestMain(m *testing.M) { os.Exit(storetest.Run(m)) }

var t0 = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

const (
	uuidA  = "uuid-a1"
	steamA = "0x0110000100000010" // account 16
	hwidA  = "hwid-a1"
)

type env struct {
	t     *testing.T
	st    *store.Store
	keyer *privacy.Keyer
	svc   *Service
	chat  *chatmod.Service
	fake  *chatmodtest.Server
	clock time.Time
	// lines the rings were told to forget
	mu     sync.Mutex
	forgot []string
	ring   []ringLine
}

type ringLine struct {
	server string
	ts     time.Time
	kind   string
	text   string
}

func newEnv(t *testing.T, withChat bool) *env {
	t.Helper()
	st, err := storetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	e := &env{t: t, st: st, keyer: privacy.NewKeyerFromSecret("erase test"), clock: t0}
	o := Options{DB: st, Keyer: e.keyer, Now: func() time.Time { return e.clock.Add(24 * time.Hour) }}
	if withChat {
		box, err := secretbox.NewFromKey(bytes.Repeat([]byte{9}, 32))
		if err != nil {
			t.Fatal(err)
		}
		e.fake = chatmodtest.New(map[string]string{"test-key": "client-a"})
		t.Cleanup(e.fake.Close)
		e.chat, err = chatmod.New(chatmod.Options{DB: st, Box: box, Keyer: e.keyer, Clock: func() time.Time { return e.clock }})
		if err != nil {
			t.Fatal(err)
		}
		k := "test-key"
		if err := e.chat.Save(chatmod.SaveInput{Enabled: true, URL: e.fake.URL, Key: &k}); err != nil {
			t.Fatal(err)
		}
		for e.chat.Step(context.Background()) {
		}
		o.Chat = e.chat
	}
	o.ForgetLines = func(match func(string, time.Time, string, string) bool) int {
		n := 0
		e.mu.Lock()
		defer e.mu.Unlock()
		kept := e.ring[:0]
		for _, l := range e.ring {
			if match(l.server, l.ts, l.kind, l.text) {
				n++
				e.forgot = append(e.forgot, l.text)
			} else {
				kept = append(kept, l)
			}
		}
		e.ring = kept
		return n
	}
	e.svc = New(o)
	return e
}

func (e *env) session(server, player, name, uuid, hwid, steam string, joined time.Time, left *time.Time) int64 {
	e.t.Helper()
	var l any
	if left != nil {
		l = store.Time(*left)
	}
	id, err := store.InsertID(e.st.DB, `INSERT INTO player_sessions(server_id,player_id,name,team,ip,hwid,uuid,steam_id,joined_at,left_at) VALUES(?,?,?,?,?,?,?,?,?,?)`,
		server, player, name, "GDI", "203.0.113.5", hwid, uuid, steam, store.Time(joined), l)
	if err != nil {
		e.t.Fatal(err)
	}
	return id
}

func tp(t time.Time) *time.Time { return &t }

func (e *env) modlog(server string, ts time.Time, kind string, fields ...string) int64 {
	e.t.Helper()
	text := strings.Join(fields, " | ")
	id, err := store.InsertID(e.st.DB, `INSERT INTO modlog(server_id,day,ts,kind,text,actor) VALUES(?,?,?,?,?,?)`, server, ts.UTC().Format("2006-01-02"), store.Time(ts), kind, text, "")
	if err != nil {
		e.t.Fatal(err)
	}
	e.mu.Lock()
	e.ring = append(e.ring, ringLine{server, ts, kind, text})
	e.mu.Unlock()
	return id
}

func (e *env) auditRow(server string, ts time.Time, action, target, detail string) int64 {
	e.t.Helper()
	id, err := store.InsertID(e.st.DB, `INSERT INTO audit(ts,actor_id,actor,server_id,action,target,detail) VALUES(?,?,?,?,?,?,?)`, store.Time(ts), "u1", "boss", server, action, target, detail)
	if err != nil {
		e.t.Fatal(err)
	}
	return id
}

func (e *env) count(q string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.st.DB.QueryRow(q, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *env) exists(table string, id int64) bool {
	return e.count(`SELECT COUNT(*) FROM `+table+` WHERE id=?`, id) == 1
}

func chatLine(team, id, name, text string) []string {
	return []string{"CHAT", "Say;", team + "," + id + "," + name, "said:", text}
}

// world makes the people of the tests. Anna (uuid, steam, hardware id) played on s1 as number 12 and on s2 as number 5.
type world struct {
	annaS1, annaS2, laterAnna, annabelle, boris, namesake, other int64
	// lines
	del, stay map[string]int64
}

func (e *env) world() world {
	w := world{del: map[string]int64{}, stay: map[string]int64{}}
	h := time.Hour
	w.annaS1 = e.session("s1", "12", "Anna", uuidA, hwidA, steamA, t0, tp(t0.Add(h)))
	w.annaS2 = e.session("s2", "5", "Anna", uuidA, "hwid-a2", steamA, t0.Add(5*h), tp(t0.Add(6*h)))
	// another person, same number and same name on the same server, later
	w.laterAnna = e.session("s1", "12", "Anna", "uuid-x9", "hwid-x9", "", t0.Add(3*h), tp(t0.Add(4*h)))
	// the name contains the name
	w.annabelle = e.session("s1", "7", "Annabelle", "uuid-b8", "hwid-b8", "", t0, tp(t0.Add(h)))
	// shares the hardware id of Anna: a link through a hardware id
	w.boris = e.session("s1", "9", "Boris", "uuid-b5", hwidA, "", t0, tp(t0.Add(h)))
	// the same name, the same server, the same time, another number and another person
	w.namesake = e.session("s1", "13", "Anna", "uuid-n7", "hwid-n7", "", t0, tp(t0.Add(h)))
	// has no identifier any more, nothing to link
	w.other = e.session("s1", "20", "Anna", "", "", "", t0, tp(t0.Add(h)))

	in := t0.Add(10 * time.Minute)
	w.del["chat"] = e.modlog("s1", in, "chat", chatLine("GDI", "12", "Anna", "hello there")...)
	w.del["chat2"] = e.modlog("s1", in.Add(time.Minute), "chat", "CHAT", "TeamSay;", "GDI,12,Anna", "said:", "a | PLAYER | Exit; | GDI,13,Anna")
	w.del["enter"] = e.modlog("s1", t0, "player", "PLAYER", "Enter;", "GDI,12,Anna", "from", "[ip]", "hwid", "", "nosteam", "UUID", "")
	w.del["hwid"] = e.modlog("s1", t0.Add(time.Second), "player", "PLAYER", "HWID;", "player", "GDI,12,Anna", "hwid", "x", "UUID", "y")
	w.del["exit"] = e.modlog("s1", t0.Add(h), "player", "PLAYER", "Exit;", "GDI,12,Anna")
	w.del["s2"] = e.modlog("s2", t0.Add(5*h+time.Minute), "chat", chatLine("Nod", "5", "Anna", "bye")...)
	w.del["vote"] = e.modlog("s1", in, "vote", "VOTE", "Started;", "GDI,12,Anna", "kick", "GDI,9,Boris")
	// an earlier name of the session
	w.del["change"] = e.modlog("s1", in, "player", "PLAYER", "ChangeName;", "GDI,12,Annie", "to:", "Anna")
	w.del["old"] = e.modlog("s1", in.Add(-time.Minute), "chat", chatLine("GDI", "12", "Annie", "from before the change")...)

	w.stay["numberLater"] = e.modlog("s1", t0.Add(3*h+time.Minute), "chat", chatLine("GDI", "12", "Anna", "somebody else")...)
	w.stay["namesake"] = e.modlog("s1", in, "chat", chatLine("GDI", "13", "Anna", "same name")...)
	w.stay["contains"] = e.modlog("s1", in, "chat", chatLine("GDI", "7", "Annabelle", "longer name")...)
	w.stay["mentions"] = e.modlog("s1", in, "chat", chatLine("GDI", "9", "Boris", "Anna is great")...)
	w.stay["panel"] = e.modlog("s1", in, "panel", "> kick 12")
	w.stay["otherServer"] = e.modlog("s3", in, "chat", chatLine("GDI", "12", "Anna", "elsewhere")...)
	w.stay["s2other"] = e.modlog("s2", t0.Add(in.Sub(t0)), "chat", chatLine("Nod", "5", "Anna", "at another time on s2")...)
	w.stay["boris"] = e.modlog("s1", in, "chat", chatLine("GDI", "9", "Boris", "mine")...)
	w.stay["nameInText"] = e.modlog("s1", in, "chat", chatLine("GDI", "13", "Anna", "GDI,12,Anna")...)
	w.stay["adminOfOther"] = e.modlog("s1", in, "admin", "ADMIN", "Kick;", "GDI,13,Anna")
	return w
}

func idOf(t *testing.T, p Preview, kind, value string) Identity {
	t.Helper()
	for _, i := range p.Identities {
		if i.Kind == kind && strings.EqualFold(i.Value, value) {
			return i
		}
	}
	t.Fatalf("no %s %s in %+v", kind, value, p.Identities)
	return Identity{}
}

func TestPreviewListsLinkedIdentitiesAndPreselectsUUIDAndSteamID(t *testing.T) {
	e := newEnv(t, false)
	w := e.world()
	p, err := e.svc.Preview(context.Background(), Start{SessionID: w.annaS1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	u := idOf(t, p, "uuid", uuidA)
	s := idOf(t, p, "steamId", steamA)
	h := idOf(t, p, "hwid", hwidA)
	h2 := idOf(t, p, "hwid", "hwid-a2")
	if !u.Selected || !s.Selected {
		t.Fatalf("uuid and steam id are preselected: %+v %+v", u, s)
	}
	if h.Selected || h2.Selected {
		t.Fatal("a hardware id is never preselected when the row has a uuid")
	}
	if u.Visits != 2 || len(u.Servers) != 2 || u.FirstSeen == nil || !u.FirstSeen.Equal(t0) || len(u.Names) != 1 || u.Names[0] != "Anna" {
		t.Fatalf("%+v", u)
	}
	if len(u.Links) == 0 || u.Links[0].Via != "start" {
		t.Fatalf("the start is named: %+v", u.Links)
	}
	// the person who shares the hardware id is listed, linked through it, and not selected
	b := idOf(t, p, "uuid", "uuid-b5")
	if b.Selected || len(b.Links) != 1 || b.Links[0].Via != "hwid" || b.Links[0].Value != hwidA {
		t.Fatalf("%+v", b)
	}
	// the same name and the same address never link anybody
	for _, i := range p.Identities {
		if i.Value == "uuid-x9" || i.Value == "uuid-n7" || i.Value == "uuid-b8" {
			t.Fatalf("linked by a name or an address: %+v", i)
		}
	}
	if p.Counts.Sessions != 2 || p.Online || p.Token == "" {
		t.Fatalf("%+v", p)
	}
	if p.Counts.LogLines != 9 {
		t.Fatalf("%d log lines", p.Counts.LogLines)
	}
}

func TestEveryWayToTypeASteamIDGivesTheSamePreview(t *testing.T) {
	e := newEnv(t, false)
	e.world()
	var token string
	for _, v := range []string{"0x0110000100000010", "0x0110000100000010 ", "76561197960265744", "[U:1:16]", "STEAM_0:0:8"} {
		p, err := e.svc.Preview(context.Background(), Start{Kind: "steamId", Value: v}, nil)
		if err != nil {
			t.Fatalf("%s: %v", v, err)
		}
		if p.Counts.Sessions != 2 {
			t.Fatalf("%s: %+v", v, p.Counts)
		}
		if token == "" {
			token = p.Token
		} else if p.Token != token {
			t.Fatalf("%s: another token", v)
		}
	}
	if _, err := e.svc.Preview(context.Background(), Start{Kind: "steamId", Value: "Anna"}, nil); !errors.Is(err, ErrBadStart) {
		t.Fatalf("a name is no SteamID: %v", err)
	}
	for _, s := range []Start{{}, {Kind: "name", Value: "Anna"}, {SessionID: 1, Kind: "uuid", Value: "x"}, {Kind: "uuid"}} {
		if _, err := e.svc.Preview(context.Background(), s, nil); !errors.Is(err, ErrBadStart) {
			t.Fatalf("%+v: %v", s, err)
		}
	}
	if _, err := e.svc.Preview(context.Background(), Start{SessionID: 9999}, nil); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

func TestATypedHardwareIdStartsFromThatValueOnly(t *testing.T) {
	e := newEnv(t, false)
	w := e.world()
	p, err := e.svc.Preview(context.Background(), Start{Kind: "hwid", Value: hwidA}, nil)
	if err != nil {
		t.Fatal(err)
	}
	// the hardware id is the start and selected; both people who hold it are shown, and the uuid and steam id of Anna are
	// linked through the hardware id, so not selected
	if !idOf(t, p, "hwid", hwidA).Selected || idOf(t, p, "uuid", uuidA).Selected || idOf(t, p, "uuid", "uuid-b5").Selected {
		t.Fatalf("%+v", p.Identities)
	}
	if p.Counts.Sessions != 0 { // both rows that hold it also hold a uuid that is not picked
		t.Fatalf("%+v", p.Counts)
	}
	_ = w
}

func TestEraseRemovesExactlyThePersonsRowsAndLines(t *testing.T) {
	e := newEnv(t, false)
	w := e.world()
	pa := e.auditRow("s1", t0.Add(20*time.Minute), "player.action", "makeadmin", "12 Anna; ok")
	pb := e.auditRow("s1", t0.Add(20*time.Minute), "player.action", "kick", "12; ok")
	pc := e.auditRow("s1", t0.Add(3*time.Hour+time.Minute), "player.action", "makeadmin", "12 Anna; ok") // somebody else, later
	pd := e.auditRow("s1", t0.Add(20*time.Minute), "player.action", "makeadmin", "13 Anna; ok")          // the namesake
	pe := e.auditRow("s1", t0.Add(20*time.Minute), "player.action", "makeadmin", "12 Annabelle; ok")
	pf := e.auditRow("s2", t0.Add(20*time.Minute), "player.action", "makeadmin", "12 Anna; ok") // another server
	pg := e.auditRow("s2", t0.Add(5*time.Hour+time.Minute), "player.action", "makeadmin", "5 Anna")
	bannedByHW := mustBan(e, "Boris", hwidA, "", "")
	bannedByUUID := mustBan(e, "x", "", uuidA, "")
	bannedBySteam := mustBan(e, "y", "", "", strings.ToUpper(steamA[:2])+steamA[2:])
	byIPAndName := mustBan(e, "Anna", "", "", "")
	auditBefore := e.count(`SELECT COUNT(*) FROM audit`)

	p, err := e.svc.Preview(context.Background(), Start{SessionID: w.annaS1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if p.Counts.Bans != 2 || p.Counts.Audit != 2 {
		t.Fatalf("%+v", p.Counts)
	}
	res, err := e.svc.Erase(context.Background(), Start{SessionID: w.annaS1}, []Ref{{"uuid", uuidA}, {"steamId", steamA}}, true, p.Token, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Sessions != 2 || res.LogLines != 9 || res.Bans != 2 || res.Audit != 2 {
		t.Fatalf("%+v", res)
	}
	for _, id := range []int64{w.annaS1, w.annaS2} {
		if e.exists("player_sessions", id) {
			t.Fatalf("session %d stays", id)
		}
	}
	for _, id := range []int64{w.laterAnna, w.annabelle, w.boris, w.namesake, w.other} {
		if !e.exists("player_sessions", id) {
			t.Fatalf("session %d of somebody else went", id)
		}
	}
	for n, id := range w.del {
		if e.exists("modlog", id) {
			t.Errorf("line %s stays", n)
		}
	}
	for n, id := range w.stay {
		if !e.exists("modlog", id) {
			t.Errorf("line %s of somebody else went", n)
		}
	}
	// the audit rows stay; only the name goes
	if e.count(`SELECT COUNT(*) FROM audit`) != auditBefore {
		t.Fatal("an audit row went")
	}
	detail := func(id int64) string {
		var d string
		e.st.DB.QueryRow(`SELECT detail FROM audit WHERE id=?`, id).Scan(&d)
		return d
	}
	for id, want := range map[int64]string{pa: "12 [removed]; ok", pb: "12; ok", pc: "12 Anna; ok", pd: "13 Anna; ok", pe: "12 Annabelle; ok", pf: "12 Anna; ok", pg: "5 [removed]"} {
		if got := detail(id); got != want {
			t.Errorf("audit %d: %q, want %q", id, got, want)
		}
	}
	// the bans: by hardware id and by uuid went, the one by steam id with the same value in capitals too: three
	// ids, but the preview and the answer count what is selected (uuid and steam id)
	for id, gone := range map[int64]bool{bannedByHW: false, bannedByUUID: true, bannedBySteam: true, byIPAndName: false} {
		if e.exists("bans", id) == gone {
			t.Errorf("ban %d: gone=%v", id, !e.exists("bans", id))
		}
	}
	// the rings lose the same lines
	if len(e.forgot) != res.RingLines || res.RingLines != 9 {
		t.Fatalf("%d lines forgotten: %v", res.RingLines, e.forgot)
	}
	for _, l := range e.ring {
		if strings.Contains(l.text, "from before the change") || strings.Contains(l.text, "hello there") {
			t.Fatal("a line stays in the ring")
		}
	}
}

func mustBan(e *env, name, hwid, uuid, steam string) int64 {
	e.t.Helper()
	id, err := store.InsertID(e.st.DB, `INSERT INTO bans(name,hwid,steam_id,uuid,ip,match_ip,reason,created_at,reach,tags,created_by,sources) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		name, hwid, steam, uuid, "203.0.113.5", 1, "test", store.Time(t0), "all", "[]", "boss", "[]")
	if err != nil {
		e.t.Fatal(err)
	}
	return id
}

func TestBansStayUnlessAskedAndOnlyTheOnesOfTheSelection(t *testing.T) {
	e := newEnv(t, false)
	w := e.world()
	b := mustBan(e, "Anna", "", uuidA, "")
	p, _ := e.svc.Preview(context.Background(), Start{SessionID: w.annaS1}, nil)
	res, err := e.svc.Erase(context.Background(), Start{SessionID: w.annaS1}, []Ref{{"uuid", uuidA}, {"steamId", steamA}}, false, p.Token, nil)
	if err != nil || res.Bans != 0 || !e.exists("bans", b) {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestAPickedHardwareIdNeverTakesSomebodyWhoseUUIDIsNotPicked(t *testing.T) {
	e := newEnv(t, false)
	w := e.world()
	ctx := context.Background()
	banBoris := mustBan(e, "Boris", hwidA, uuidB5, "") // holds the hardware id and the uuid of somebody else
	banHW := mustBan(e, "x", hwidA, "", "")            // holds nothing but the hardware id
	p, _ := e.svc.Preview(ctx, Start{SessionID: w.annaS1}, []Ref{{"uuid", uuidA}, {"hwid", hwidA}})
	if p.Counts.Sessions != 2 || p.Counts.Bans != 1 {
		t.Fatalf("the preview counts Boris: %+v", p.Counts)
	}
	res, err := e.svc.Erase(ctx, Start{SessionID: w.annaS1}, []Ref{{"uuid", uuidA}, {"hwid", hwidA}}, true, p.Token, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Sessions != 2 || res.Bans != 1 || !e.exists("player_sessions", w.boris) || !e.exists("bans", banBoris) || e.exists("bans", banHW) {
		t.Fatalf("%+v", res)
	}
	// Boris goes when his uuid is picked as well
	p, _ = e.svc.Preview(ctx, Start{Kind: "hwid", Value: hwidA}, nil)
	res, err = e.svc.Erase(ctx, Start{Kind: "hwid", Value: hwidA}, []Ref{{"uuid", uuidB5}, {"hwid", hwidA}}, true, p.Token, nil)
	if err != nil || res.Sessions != 1 || e.exists("player_sessions", w.boris) || e.exists("bans", banBoris) {
		t.Fatalf("%+v %v", res, err)
	}
}

const uuidB5 = "uuid-b5"

func TestARowWithOnlyAHardwareIdTakesOnlyRowsWithoutUUIDOrSteamID(t *testing.T) {
	e := newEnv(t, false)
	ctx := context.Background()
	a := e.session("s1", "30", "Solo", "", "hwid-solo", "", t0, tp(t0.Add(time.Hour)))
	b := e.session("s1", "31", "Solo2", "", "hwid-solo", "", t0.Add(2*time.Hour), tp(t0.Add(3*time.Hour)))
	c := e.session("s1", "32", "Other", "uuid-o", "hwid-solo", "", t0.Add(4*time.Hour), tp(t0.Add(5*time.Hour)))
	p, err := e.svc.Preview(ctx, Start{SessionID: a}, nil)
	if err != nil || p.Counts.Sessions != 2 || !idOf(t, p, "hwid", "hwid-solo").Selected || idOf(t, p, "uuid", "uuid-o").Selected {
		t.Fatalf("%+v %v", p, err)
	}
	if _, err := e.svc.Erase(ctx, Start{SessionID: a}, []Ref{{"hwid", "hwid-solo"}}, false, p.Token, nil); err != nil {
		t.Fatal(err)
	}
	if e.exists("player_sessions", a) || e.exists("player_sessions", b) || !e.exists("player_sessions", c) {
		t.Fatal("the wrong rows went")
	}
}

// A hardware id that very many sessions hold is listed with its count, never followed, and takes nobody with a UUID.
func TestASharedHardwareIdIsShownAndNotFollowed(t *testing.T) {
	e := newEnv(t, false)
	ctx := context.Background()
	first := e.session("s1", "1", "P0", "uuid-p0", "hwid-common", "", t0, tp(t0.Add(time.Minute)))
	for i := 1; i <= maxShared+1; i++ {
		e.session("s1", "1", fmt.Sprint("P", i), fmt.Sprint("uuid-p", i), "hwid-common", "", t0.Add(time.Duration(i)*time.Hour), tp(t0.Add(time.Duration(i)*time.Hour+time.Minute)))
	}
	p, err := e.svc.Preview(ctx, Start{SessionID: first}, nil)
	if err != nil {
		t.Fatal(err)
	}
	h := idOf(t, p, "hwid", "hwid-common")
	if !h.Shared || h.Visits != maxShared+2 || h.Selected || len(p.Identities) != 2 || p.Counts.Sessions != 1 {
		t.Fatalf("%+v", p)
	}
}

// A number that goes to somebody else the moment the person leaves: nothing that the next session could claim is touched.
func TestANumberThatIsReusedAtOnceKeepsTheNextPersonsLines(t *testing.T) {
	e := newEnv(t, false)
	ctx := context.Background()
	j := t0.Add(time.Hour)
	mine := e.session("s1", "12", "Anna", uuidA, "", "", t0, tp(j))
	next := e.session("s1", "12", "Anna", "uuid-next", "", "", j, tp(j.Add(time.Hour)))
	before := e.modlog("s1", j.Add(-time.Minute), "chat", chatLine("GDI", "12", "Anna", "mine")...)
	atBoundary := e.modlog("s1", j, "chat", chatLine("GDI", "12", "Anna", "who knows")...)
	after := e.modlog("s1", j.Add(10*time.Second), "chat", chatLine("GDI", "12", "Anna", "the next one")...)
	a1 := e.auditRow("s1", j.Add(-time.Minute), "player.action", "makeadmin", "12 Anna; ok")
	a2 := e.auditRow("s1", j.Add(10*time.Second), "player.action", "makeadmin", "12 Anna; ok")
	p, _ := e.svc.Preview(ctx, Start{SessionID: mine}, nil)
	if p.Counts.LogLines != 1 || p.Counts.Audit != 1 {
		t.Fatalf("%+v", p.Counts)
	}
	res, err := e.svc.Erase(ctx, Start{SessionID: mine}, []Ref{{"uuid", uuidA}}, false, p.Token, nil)
	if err != nil || res.LogLines != 1 || res.RingLines != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	if e.exists("modlog", before) || !e.exists("modlog", atBoundary) || !e.exists("modlog", after) || !e.exists("player_sessions", next) {
		t.Fatal("the wrong lines went")
	}
	var d1, d2 string
	e.st.DB.QueryRow(`SELECT detail FROM audit WHERE id=?`, a1).Scan(&d1)
	e.st.DB.QueryRow(`SELECT detail FROM audit WHERE id=?`, a2).Scan(&d2)
	if d1 != "12 [removed]; ok" || d2 != "12 Anna; ok" {
		t.Fatalf("%q %q", d1, d2)
	}
}

func TestABanCreatedAfterThePreviewChangesTheToken(t *testing.T) {
	e := newEnv(t, false)
	w := e.world()
	ctx := context.Background()
	p, _ := e.svc.Preview(ctx, Start{SessionID: w.annaS1}, nil)
	mustBan(e, "late", "", uuidA, "")
	if _, err := e.svc.Erase(ctx, Start{SessionID: w.annaS1}, []Ref{{"uuid", uuidA}}, true, p.Token, nil); !errors.Is(err, ErrChanged) {
		t.Fatalf("a ban nobody saw was deleted: %v", err)
	}
}

func TestTheOnlineFlagCountsARowWithoutIdentifiers(t *testing.T) {
	e := newEnv(t, false)
	id := e.session("s1", "50", "Nobody", "", "", "", t0, nil)
	p, err := e.svc.Preview(context.Background(), Start{SessionID: id}, nil)
	if err != nil || !p.Online {
		t.Fatalf("%+v %v", p, err)
	}
	if _, err := e.svc.Erase(context.Background(), Start{SessionID: id}, nil, false, p.Token, nil); !errors.Is(err, ErrPlayerOnline) {
		t.Fatal(err)
	}
}

// The answer of the commit is lost (the rows are gone), or the commit fails: what the caller learns and what is left.
func TestALostCommitAnswerIsRecognisedByTheRows(t *testing.T) {
	e := newEnv(t, false)
	w := e.world()
	ctx := context.Background()
	p, _ := e.svc.Preview(ctx, Start{SessionID: w.annaS1}, nil)
	storetest.FailCommit(t, e.st)
	var recorded Result
	res, err := e.svc.Erase(ctx, Start{SessionID: w.annaS1}, []Ref{{"uuid", uuidA}}, false, p.Token, func(tx *sql.Tx, r Result) error { recorded = r; return nil })
	if err != nil {
		t.Fatalf("the rows show that it went through: %v", err)
	}
	if res.Sessions != 2 || recorded.Sessions != 2 || e.exists("player_sessions", w.annaS1) || len(e.forgot) != res.RingLines || res.RingLines == 0 {
		t.Fatalf("%+v %v", res, e.forgot)
	}
}

func TestALostCommitAnswerWithoutSessionsIsReportedAsUnknown(t *testing.T) {
	e := newEnv(t, false)
	ctx := context.Background()
	p, _ := e.svc.Preview(ctx, Start{Kind: "uuid", Value: "nobody-here"}, nil)
	storetest.FailCommit(t, e.st)
	if _, err := e.svc.Erase(ctx, Start{Kind: "uuid", Value: "nobody-here"}, []Ref{{"uuid", "nobody-here"}}, false, p.Token, nil); !errors.Is(err, ErrOutcomeUnknown) {
		t.Fatal(err)
	}
}

// A refused or failed erasure puts the chat memory back: the waiting checks of the person are still in the database and must
// still become ready.
func TestAnErasureThatDoesNotHappenLeavesTheChatMemoryAsItWas(t *testing.T) {
	e := newEnv(t, true)
	w := e.world()
	ctx := context.Background()
	e.say("12", "first by anna")
	e.later(time.Second)
	waiting := e.say("12", "second by anna")
	if e.count(`SELECT COUNT(*) FROM chat_checks WHERE state='waiting'`) < 1 {
		t.Fatal("nothing waits")
	}
	p, _ := e.svc.Preview(ctx, Start{SessionID: w.annaS1}, nil)
	// a stale token is refused before anything is touched; a failure inside the transaction is the case that needs the undo
	storetest.Fail(t, e.st, func(q string) bool { return strings.Contains(q, "DELETE FROM player_sessions") })
	if _, err := e.svc.Erase(ctx, Start{SessionID: w.annaS1}, []Ref{{"uuid", uuidA}}, false, p.Token, nil); err == nil {
		t.Fatal("no error")
	}
	storetest.Heal(e.st)
	// Cleo answers twice: the checks of Anna become ready, which they could not if the memory had forgotten them
	e.later(time.Second)
	e.say("14", "answer one")
	e.later(time.Second)
	e.say("14", "answer two")
	e.later(time.Second)
	if st := e.checkState(waiting); st != chatmod.CheckReady {
		t.Fatalf("the check of the person is %q", st)
	}
}

// What the erasure took from the database but not from a waiting check of somebody else: nothing is left behind.
func TestWaitingChecksOfOthersLeaveNoOrphanRows(t *testing.T) {
	e := newEnv(t, true)
	w := e.world()
	ctx := context.Background()
	e.say("12", "by anna")
	e.later(time.Second)
	cleo := e.say("14", "by cleo, anna is in the context so far")
	p, _ := e.svc.Preview(ctx, Start{SessionID: w.annaS1}, nil)
	if _, err := e.svc.Erase(ctx, Start{SessionID: w.annaS1}, []Ref{{"uuid", uuidA}}, false, p.Token, nil); err != nil {
		t.Fatal(err)
	}
	e.later(time.Second)
	e.say("14", "x")
	e.later(time.Second)
	e.say("14", "y")
	e.later(time.Hour)
	e.pump()
	if e.checkState(cleo) != "" {
		t.Fatal("the check came back")
	}
	if n := e.count(`SELECT COUNT(*) FROM chat_check_authors WHERE check_id NOT IN (SELECT id FROM chat_checks)`); n != 0 {
		t.Fatalf("%d orphan author rows", n)
	}
	for _, k := range e.keyer.AuthorKeys(uuidA, "", steamA) {
		if e.count(`SELECT COUNT(*) FROM chat_check_authors WHERE author_key=?`, k) != 0 {
			t.Fatal("a key of the person came back")
		}
	}
}

func (e *env) checkState(id string) string {
	var s string
	e.st.DB.QueryRow(`SELECT state FROM chat_checks WHERE id=?`, id).Scan(&s)
	return s
}

func TestErasingNeedsAFreshTokenAndListedPicks(t *testing.T) {
	e := newEnv(t, false)
	w := e.world()
	ctx := context.Background()
	p, _ := e.svc.Preview(ctx, Start{SessionID: w.annaS1}, nil)
	if _, err := e.svc.Erase(ctx, Start{SessionID: w.annaS1}, []Ref{{"uuid", uuidA}}, false, "00", nil); !errors.Is(err, ErrChanged) {
		t.Fatalf("a wrong token: %v", err)
	}
	if _, err := e.svc.Erase(ctx, Start{SessionID: w.annaS1}, []Ref{{"uuid", "uuid-b8"}}, false, p.Token, nil); !errors.Is(err, ErrBadPick) {
		t.Fatalf("an identity the preview does not list: %v", err)
	}
	if _, err := e.svc.Erase(ctx, Start{SessionID: w.annaS1}, []Ref{{"name", "Anna"}}, false, p.Token, nil); !errors.Is(err, ErrBadPick) {
		t.Fatalf("a name: %v", err)
	}
	if _, err := e.svc.Erase(ctx, Start{SessionID: w.annaS1}, nil, false, p.Token, nil); !errors.Is(err, ErrNothingPicked) {
		t.Fatalf("nothing: %v", err)
	}
	// the data changes after the preview: a new visit of the same uuid
	e.session("s1", "30", "Anna", uuidA, "hwid-a3", steamA, t0.Add(8*time.Hour), tp(t0.Add(9*time.Hour)))
	if _, err := e.svc.Erase(ctx, Start{SessionID: w.annaS1}, []Ref{{"uuid", uuidA}}, false, p.Token, nil); !errors.Is(err, ErrChanged) {
		t.Fatalf("stale: %v", err)
	}
	if e.count(`SELECT COUNT(*) FROM player_sessions`) != 8 {
		t.Fatal("something went")
	}
}

func TestAnOpenSessionRefusesTheErasure(t *testing.T) {
	e := newEnv(t, false)
	w := e.world()
	ctx := context.Background()
	e.session("s1", "40", "Anna", uuidA, "hwid-a4", steamA, t0.Add(10*time.Hour), nil)
	p, err := e.svc.Preview(ctx, Start{SessionID: w.annaS1}, nil)
	if err != nil || !p.Online || !idOf(t, p, "uuid", uuidA).Online {
		t.Fatalf("%+v %v", p, err)
	}
	before := e.count(`SELECT COUNT(*) FROM player_sessions`)
	if _, err := e.svc.Erase(ctx, Start{SessionID: w.annaS1}, []Ref{{"uuid", uuidA}}, false, p.Token, nil); !errors.Is(err, ErrPlayerOnline) {
		t.Fatal(err)
	}
	if e.count(`SELECT COUNT(*) FROM player_sessions`) != before {
		t.Fatal("rows went")
	}
}

func TestARowWithoutIdentifiersIsErasedAlone(t *testing.T) {
	e := newEnv(t, false)
	w := e.world()
	ctx := context.Background()
	p, err := e.svc.Preview(ctx, Start{SessionID: w.other}, nil)
	if err != nil || len(p.Identities) != 0 || p.Counts.Sessions != 1 {
		t.Fatalf("%+v %v", p, err)
	}
	line := e.modlog("s1", t0.Add(time.Minute), "chat", chatLine("GDI", "20", "Anna", "hi")...)
	res, err := e.svc.Erase(ctx, Start{SessionID: w.other}, nil, false, p.Token, nil)
	if err != nil || res.Sessions != 1 || res.LogLines != 1 || e.exists("modlog", line) {
		t.Fatalf("%+v %v", res, err)
	}
	// and nobody else went, though the name is the same
	if !e.exists("player_sessions", w.annaS1) || !e.exists("player_sessions", w.namesake) {
		t.Fatal("somebody else went")
	}
}

func TestAFailedCommitLeavesEveryRow(t *testing.T) {
	e := newEnv(t, false)
	w := e.world()
	ctx := context.Background()
	p, _ := e.svc.Preview(ctx, Start{SessionID: w.annaS1}, nil)
	storetest.Fail(t, e.st, func(q string) bool { return strings.Contains(q, "DELETE FROM player_sessions") })
	before := [3]int{e.count(`SELECT COUNT(*) FROM player_sessions`), e.count(`SELECT COUNT(*) FROM modlog`), e.count(`SELECT COUNT(*) FROM audit`)}
	if _, err := e.svc.Erase(ctx, Start{SessionID: w.annaS1}, []Ref{{"uuid", uuidA}, {"steamId", steamA}}, true, p.Token, nil); err == nil {
		t.Fatal("no error")
	}
	storetest.Heal(e.st)
	after := [3]int{e.count(`SELECT COUNT(*) FROM player_sessions`), e.count(`SELECT COUNT(*) FROM modlog`), e.count(`SELECT COUNT(*) FROM audit`)}
	if before != after || len(e.forgot) != 0 {
		t.Fatalf("%v -> %v, rings %v", before, after, e.forgot)
	}
}

// ---- the chat moderation side ----

type chatWorld struct {
	annaKeys []string
	checks   map[string]string // name -> check id
}

func (e *env) roster() []chatmod.Player {
	return []chatmod.Player{
		{ID: "12", Name: "Anna", Team: "GDI", UUID: uuidA, SteamID: steamA, HWID: hwidA},
		{ID: "14", Name: "Cleo", Team: "GDI", UUID: "uuid-cleo"},
	}
}

func (e *env) say(id, text string) string {
	e.t.Helper()
	var p chatmod.Player
	for _, q := range e.roster() {
		if q.ID == id {
			p = q
		}
	}
	cid := e.chat.Observe(chatmod.Snapshot{ServerID: "s1", At: e.clock, Channel: gamelog.ChannelAll, Team: p.Team, PlayerID: id, Name: p.Name, Text: text, Players: e.roster()})
	e.chat.Sync()
	return cid
}

func (e *env) later(d time.Duration) { e.clock = e.clock.Add(d); e.chat.Sync() }

func (e *env) pump() {
	for i := 0; e.chat.Step(context.Background()); i++ {
		if i > 200 {
			e.t.Fatal("the sender does not stop")
		}
	}
}

func TestErasingTheChatOfAPersonHereAndAtTheService(t *testing.T) {
	e := newEnv(t, true)
	w := e.world()
	ctx := context.Background()
	// Anna writes, Cleo answers twice (so Anna's message is the context of Cleo's checks), then silence, then Cleo alone
	a := e.say("12", "first by anna")
	e.later(time.Second)
	c1 := e.say("14", "answer one")
	e.later(time.Second)
	c2 := e.say("14", "answer two")
	e.later(time.Second)
	e.pump() // a is sent: the service holds it
	e.later(time.Hour)
	c3 := e.say("14", "much later, without anna")
	e.later(time.Second)
	e.say("14", "more")
	e.later(time.Second)
	e.say("14", "and more")
	e.later(time.Second)
	// a message of Anna that is still waiting for its context
	wait := e.say("12", "waiting by anna")
	if e.count(`SELECT COUNT(*) FROM chat_checks`) < 6 {
		t.Fatalf("%d checks", e.count(`SELECT COUNT(*) FROM chat_checks`))
	}
	if n := len(e.fake.Stored("client-a")); n < 1 {
		t.Fatalf("the service holds %d", n)
	}
	annaKeys := e.keyer.AuthorKeys(uuidA, "", steamA)

	p, err := e.svc.Preview(ctx, Start{SessionID: w.annaS1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if p.Counts.Checks < 4 { // a, c1, c2 and wait at least
		t.Fatalf("%+v", p.Counts)
	}
	res, err := e.svc.Erase(ctx, Start{SessionID: w.annaS1}, []Ref{{"uuid", uuidA}, {"steamId", steamA}}, false, p.Token, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Deletions < 2 {
		t.Fatalf("%+v", res)
	}
	// no check with her key is left, whatever its state, and the later one without her stays
	for _, k := range annaKeys {
		if e.count(`SELECT COUNT(*) FROM chat_check_authors WHERE author_key=?`, k) != 0 {
			t.Fatal("an author row of hers stays")
		}
	}
	for _, id := range []string{a, c1, c2, wait} {
		if e.count(`SELECT COUNT(*) FROM chat_checks WHERE id=?`, id) != 0 {
			t.Fatalf("check %s stays", id)
		}
	}
	if e.count(`SELECT COUNT(*) FROM chat_checks WHERE id=?`, c3) != 1 {
		t.Fatal("a check without her went")
	}
	// the deletions are queued, in the same transaction as the rows, and reach the service
	if e.count(`SELECT COUNT(*) FROM chat_deletions WHERE kind='authors' AND done_at=''`) < 1 {
		t.Fatal("no author deletion queued")
	}
	e.pump()
	if e.count(`SELECT COUNT(*) FROM chat_deletions WHERE done_at=''`) != 0 {
		t.Fatal("deletions wait")
	}
	if len(e.fake.CallsTo("POST", "/v1/authors/delete")) == 0 {
		t.Fatal("the service was not told")
	}
	for _, k := range annaKeys {
		found := false
		for _, c := range e.fake.CallsTo("POST", "/v1/authors/delete") {
			found = found || strings.Contains(c.Body, k)
		}
		if !found {
			t.Fatalf("key %s was not deleted at the service", k)
		}
	}
	// and the memory: a later message of Cleo must not carry Anna's last message as context
	e.later(time.Second)
	c4 := e.say("14", "after the erasure")
	e.later(time.Second)
	e.say("14", "x")
	e.say("14", "y")
	e.later(time.Minute)
	var req, state string
	e.st.DB.QueryRow(`SELECT request, state FROM chat_checks WHERE id=?`, c4).Scan(&req, &state)
	if state != chatmod.CheckReady || !strings.Contains(req, "after the erasure") {
		t.Fatalf("the later check is %s: %q", state, req)
	}
	for _, k := range annaKeys {
		if strings.Contains(req, k) {
			t.Fatal("a message of the erased person is sent as context of somebody else's")
		}
	}
	if strings.Contains(req, "by @") {
		t.Fatalf("her message is in the context: %s", req)
	}
}

func TestNoDeletionIsQueuedWhenNoServiceWasEverSetUp(t *testing.T) {
	e := newEnv(t, true)
	// the same service, but never configured
	box, _ := secretbox.NewFromKey(bytes.Repeat([]byte{9}, 32))
	st, _ := storetest.Open(t.TempDir())
	t.Cleanup(func() { st.Close() })
	chat, err := chatmod.New(chatmod.Options{DB: st, Box: box, Keyer: e.keyer})
	if err != nil {
		t.Fatal(err)
	}
	e2 := &env{t: t, st: st, keyer: e.keyer, clock: t0, chat: chat}
	e2.svc = New(Options{DB: st, Keyer: e.keyer, Chat: chat, Now: func() time.Time { return t0.Add(24 * time.Hour) }})
	w := e2.world()
	// a check row of hers, as left by an earlier configuration
	k := e.keyer.AuthorKey("uuid", uuidA)
	if _, err := st.DB.Exec(`INSERT INTO chat_checks(id,server_id,ts,channel,state) VALUES('c1','s1',?, 'all','scored')`, store.Time(t0)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`INSERT INTO chat_check_authors(check_id,author,author_key) VALUES('c1',1,?)`, k); err != nil {
		t.Fatal(err)
	}
	p, _ := e2.svc.Preview(context.Background(), Start{SessionID: w.annaS1}, nil)
	res, err := e2.svc.Erase(context.Background(), Start{SessionID: w.annaS1}, []Ref{{"uuid", uuidA}}, false, p.Token, nil)
	if err != nil || res.Checks != 1 || res.Deletions != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	if e2.count(`SELECT COUNT(*) FROM chat_deletions`) != 0 {
		t.Fatal("a deletion was queued without a service")
	}
}

func TestKeysBesideAreDeletedToo(t *testing.T) {
	e := newEnv(t, true)
	w := e.world()
	// a check in which her uuid key and a steam id key of the same author stand: the steam id was not picked, but it is the
	// same author in that check
	ku := e.keyer.AuthorKey("uuid", uuidA)
	other := e.keyer.AuthorKey("steamId", "0x0110000100000077")
	if _, err := e.st.DB.Exec(`INSERT INTO chat_checks(id,server_id,ts,channel,state) VALUES('cb','s1',?, 'all','scored')`, store.Time(t0)); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{ku, other} {
		if _, err := e.st.DB.Exec(`INSERT INTO chat_check_authors(check_id,author,author_key) VALUES('cb',1,?)`, k); err != nil {
			t.Fatal(err)
		}
	}
	p, _ := e.svc.Preview(context.Background(), Start{SessionID: w.annaS1}, []Ref{{"uuid", uuidA}})
	if _, err := e.svc.Erase(context.Background(), Start{SessionID: w.annaS1}, []Ref{{"uuid", uuidA}}, false, p.Token, nil); err != nil {
		t.Fatal(err)
	}
	var payloads []string
	rows, _ := e.st.DB.Query(`SELECT payload FROM chat_deletions WHERE kind='authors'`)
	for rows.Next() {
		var s string
		rows.Scan(&s)
		payloads = append(payloads, s)
	}
	rows.Close()
	all := strings.Join(payloads, " ")
	if !strings.Contains(all, ku) || !strings.Contains(all, other) {
		t.Fatalf("%s", all)
	}
}

func TestATypedValueWithoutLocalRowsStillReachesTheService(t *testing.T) {
	e := newEnv(t, true)
	ctx := context.Background()
	p, err := e.svc.Preview(ctx, Start{Kind: "uuid", Value: "uuid-unknown-here"}, nil)
	if err != nil || p.Counts.Sessions != 0 || len(p.Identities) != 1 || !p.Identities[0].Selected {
		t.Fatalf("%+v %v", p, err)
	}
	res, err := e.svc.Erase(ctx, Start{Kind: "uuid", Value: "uuid-unknown-here"}, []Ref{{"uuid", "UUID-unknown-here "}}, false, p.Token, nil)
	if err != nil || res.Deletions != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	e.pump()
	calls := e.fake.CallsTo("POST", "/v1/authors/delete")
	k := e.keyer.AuthorKey("uuid", "uuid-unknown-here")
	if len(calls) != 1 || !strings.Contains(calls[0].Body, k) {
		t.Fatalf("%v", calls)
	}
}

func TestAMatchNeverReadsAPartOfAName(t *testing.T) {
	p := span{server: "s1", player: "12", names: map[string]bool{"Anna": true}, from: t0, to: t0.Add(time.Hour + slack)}
	at := t0.Add(time.Minute)
	yes := []struct{ kind, text string }{
		{"chat", "CHAT | Say; | GDI,12,Anna | said: | hello"},
		{"chat", "CHAT | TeamSay; | Nod,12,Anna | said: | "},
		{"player", "PLAYER | Exit; | GDI,12,Anna"},
		{"player", "PLAYER | Exit; | GDI,12,Anna | from | [ip]"},
		{"player", "PLAYER | HWID; | player | GDI,12,Anna | hwid | x"},
		{"vote", "VOTE | Started; | GDI,12,Anna | kick | GDI,9,Boris"},
		{"admin", "ADMIN | Kick; | GDI,3,Mod | player | GDI,12,Anna"},
	}
	no := []struct{ kind, text string }{
		{"chat", "CHAT | Say; | GDI,12,Annabelle | said: | hello"},
		{"chat", "CHAT | Say; | GDI,12,Ann | said: | hello"},
		{"chat", "CHAT | Say; | GDI,13,Anna | said: | hello"},
		{"chat", "CHAT | Say; | GDI,112,Anna | said: | hello"},
		{"chat", "CHAT | Say; | GDI,12,Anna2 | said: | hello"},
		{"chat", "CHAT | Say; | GDI,9,Boris | said: | GDI,12,Anna"},
		{"chat", "CHAT | HostSay; | GDI,12,Anna | said: | x"},
		{"chat", "CHAT | HostSay; | GDI,12,Anna"},
		{"player", "PLAYER | Exit; | GDI,12,Annabelle"},
		{"player", "PLAYER | Exit; | GDI,12,Anna Bell"},
		{"player", "PLAYER | TeamJoin; | GDI,12,Anna2 | joined | GDI"},
		{"panel", "> kick 12 Anna"},
		{"panel", "GDI,12,Anna"},
		{"vote", "VOTE | Started; | GDI,12,Annabelle | kick | GDI,9,Boris"},
		{"map", "MAP | Start; | GDI,12,Anna2"},
	}
	for _, c := range yes {
		if !p.matches("s1", at, c.kind, c.text) {
			t.Errorf("should match: %s", c.text)
		}
	}
	for _, c := range no {
		if p.matches("s1", at, c.kind, c.text) {
			t.Errorf("must not match: %s", c.text)
		}
	}
	if p.matches("s2", at, "chat", yes[0].text) || p.matches("s1", t0.Add(-time.Second), "chat", yes[0].text) || p.matches("s1", t0.Add(time.Hour+3*time.Second), "chat", yes[0].text) {
		t.Fatal("the server and the time bound a match")
	}
	if !p.matches("s1", t0, "chat", yes[0].text) || !p.matches("s1", t0.Add(time.Hour+time.Second), "chat", yes[0].text) {
		t.Fatal("the ends are inside")
	}
	if d, ok := p.scrub("12 Anna; ok"); !ok || d != "12 [removed]; ok" {
		t.Fatal(d)
	}
	for _, d := range []string{"12; ok", "12 Annabelle; ok", "120 Anna", "1 12 Anna", "", "12 Anna2"} {
		if _, ok := p.scrub(d); ok {
			t.Errorf("%q is scrubbed", d)
		}
	}
	_ = fmt.Sprint
}

func TestADeletionThatCannotBeQueuedLeavesTheCheckRowsAndTheSessions(t *testing.T) {
	e := newEnv(t, true)
	w := e.world()
	ctx := context.Background()
	e.say("12", "first by anna")
	e.later(time.Second)
	e.say("14", "answer one")
	e.later(time.Second)
	e.say("14", "answer two")
	e.later(time.Second)
	e.pump()
	checks := e.count(`SELECT COUNT(*) FROM chat_checks`)
	authors := e.count(`SELECT COUNT(*) FROM chat_check_authors`)
	p, _ := e.svc.Preview(ctx, Start{SessionID: w.annaS1}, nil)
	storetest.Fail(t, e.st, func(q string) bool { return strings.Contains(q, "INSERT INTO chat_deletions") })
	if _, err := e.svc.Erase(ctx, Start{SessionID: w.annaS1}, []Ref{{"uuid", uuidA}, {"steamId", steamA}}, true, p.Token, nil); err == nil {
		t.Fatal("no error")
	}
	storetest.Heal(e.st)
	if e.count(`SELECT COUNT(*) FROM chat_checks`) != checks || e.count(`SELECT COUNT(*) FROM chat_check_authors`) != authors ||
		e.count(`SELECT COUNT(*) FROM chat_deletions`) != 0 || !e.exists("player_sessions", w.annaS1) || len(e.forgot) != 0 {
		t.Fatal("the failed erasure changed something")
	}
	// the sender was released: it still works, and a second try goes through
	e.pump()
	p, _ = e.svc.Preview(ctx, Start{SessionID: w.annaS1}, nil)
	if _, err := e.svc.Erase(ctx, Start{SessionID: w.annaS1}, []Ref{{"uuid", uuidA}, {"steamId", steamA}}, false, p.Token, nil); err != nil {
		t.Fatal(err)
	}
	// the check that was sent (under way or answered) is deleted at the service by its id too
	if e.count(`SELECT COUNT(*) FROM chat_deletions WHERE kind='check'`) < 1 {
		t.Fatal("no check deletion queued for a check the service may hold")
	}
}
