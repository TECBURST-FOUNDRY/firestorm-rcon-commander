// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package chatmod

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/gamelog"
)

func (e *env) at(d time.Duration) { e.clock.Add(d); e.s.Sync() }

func TestContextIsAtMostThreeBeforeAndTwoAfter(t *testing.T) {
	e := newEnv(t)
	var ids []string
	for i := 1; i <= 8; i++ {
		ids = append(ids, e.say("1", fmt.Sprintf("line %d", i)))
		e.at(10 * time.Second)
	}
	w := e.wireOf(ids[4]) // line 5: lines 2 3 4 | 5 | 6 7
	if got := strings.Join(texts(w), ","); got != "line 2,line 3,line 4,line 5,line 6,line 7" {
		t.Fatalf("%s", got)
	}
	if e.state(ids[4]) != CheckReady {
		t.Fatalf("state %s", e.state(ids[4]))
	}
	for i, m := range w.Messages {
		if m.Target != (i == 3) {
			t.Fatalf("the marked message: %+v", w.Messages)
		}
	}
	// the distance in seconds: negative before, 0 for the marked one, positive after
	var secs []int
	for _, m := range w.Messages {
		secs = append(secs, m.Seconds)
	}
	if fmt.Sprint(secs) != "[-30 -20 -10 0 10 20]" {
		t.Fatalf("%v", secs)
	}
}

func TestContextEndsAtAPauseOfFiveMinutes(t *testing.T) {
	e := newEnv(t)
	e.say("1", "old one")
	e.at(Gap + time.Second) // a pause that is too long: an old message never explains a new one
	e.say("2", "before")
	e.at(Gap) // exactly the gap still belongs
	target := e.say("1", "marked")
	e.at(time.Minute)
	e.say("2", "after")
	e.at(Gap + time.Second)
	e.say("1", "much later") // another conversation
	e.at(time.Minute)
	e.say("1", "even later")
	w := e.wireOf(target)
	if got := strings.Join(texts(w), ","); got != "before,marked,after" {
		t.Fatalf("%s", got)
	}
}

func TestContextOfAllAndTeamChatsAreSeparate(t *testing.T) {
	e := newEnv(t)
	all1 := e.sayOn("srv1", gamelog.ChannelAll, "1", "all a")
	e.at(time.Second)
	gdi1 := e.sayOn("srv1", gamelog.ChannelTeam, "1", "gdi team a")
	e.at(time.Second)
	nod := e.sayOn("srv1", gamelog.ChannelTeam, "3", "nod team")
	e.at(time.Second)
	gdi2 := e.sayOn("srv1", gamelog.ChannelTeam, "2", "gdi team b")
	e.at(time.Second)
	other := e.sayOn("srv2", gamelog.ChannelAll, "1", "other server")
	e.at(time.Second)
	e.sayOn("srv1", gamelog.ChannelAll, "2", "all b")
	e.at(time.Second)
	e.sayOn("srv1", gamelog.ChannelTeam, "1", "gdi team c")
	e.at(time.Second)
	e.sayOn("srv1", gamelog.ChannelAll, "1", "all c")
	e.at(time.Second)
	e.sayOn("srv1", gamelog.ChannelTeam, "3", "nod team 2")
	e.at(time.Second)
	e.sayOn("srv1", gamelog.ChannelTeam, "2", "gdi team d")
	if st, _ := e.row(other); st != CheckWaiting {
		t.Errorf("the message of another server became ready: %s", st)
	}
	e.at(Gap + time.Second) // the Nod team was silent: its conversation is over
	check := func(id, want string) {
		t.Helper()
		if got := strings.Join(texts(e.wireOf(id)), ","); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
		if st, _ := e.row(id); st != CheckReady {
			t.Errorf("state %s", st)
		}
	}
	check(all1, "all a,all b,all c")
	check(gdi1, "gdi team a,gdi team b,gdi team c")
	check(gdi2, "gdi team a,gdi team b,gdi team c,gdi team d")
	check(nod, "nod team,nod team 2")
	if got := e.wireOf(other); len(got.Messages) != 1 {
		t.Errorf("the message of another server has context of this one: %v", texts(got))
	}
	var ch string
	e.st.DB.QueryRow(`SELECT channel FROM chat_checks WHERE id=?`, nod).Scan(&ch)
	if ch != "team" || e.wireOf(nod).Channel != "team" {
		t.Errorf("channel %q", ch)
	}
}

func TestReadyAfterTwoLaterMessagesOrFiveMinutesOfSilence(t *testing.T) {
	e := newEnv(t)
	a := e.say("1", "first")
	if st, _ := e.row(a); st != CheckWaiting {
		t.Fatalf("state %s", st)
	}
	e.at(time.Second)
	e.say("2", "second")
	if st, _ := e.row(a); st != CheckWaiting {
		t.Fatalf("ready after one later message: %s", st)
	}
	e.at(time.Second)
	e.say("1", "third")
	if st, _ := e.row(a); st != CheckReady {
		t.Fatalf("not ready after two later messages: %s", st)
	}
	// silence: the newest message of the conversation is five minutes old
	b := e.say("3", "alone")
	e.at(Gap - time.Second)
	if st, _ := e.row(b); st != CheckWaiting {
		t.Fatalf("ready too early: %s", st)
	}
	e.at(time.Second)
	if st, _ := e.row(b); st != CheckReady {
		t.Fatalf("not ready after five minutes of silence: %s", st)
	}
	// a waiting check that gets one later message: the five minutes count from the newest one
	c := e.say("4", "one more")
	e.at(4 * time.Minute)
	e.say("3", "reply")
	e.at(4 * time.Minute)
	if st, _ := e.row(c); st != CheckWaiting {
		t.Fatalf("the silence was counted from the old message: %s", st)
	}
	e.at(time.Minute + time.Second)
	if st, _ := e.row(c); st != CheckReady {
		t.Fatalf("%s", st)
	}
	if got := strings.Join(texts(e.wireOf(c)), ","); got != "second,third,alone,one more,reply" {
		t.Fatalf("%s", got)
	}
}

func TestAWaitingRowIsWrittenAtOnceAndFrozenWhenReady(t *testing.T) {
	e := newEnv(t)
	id := e.say("1", "marked")
	st, req := e.row(id)
	if st != CheckWaiting || !strings.Contains(req, "marked") {
		t.Fatalf("%s %q", st, req)
	}
	if n := e.count(`SELECT COUNT(*) FROM chat_check_authors WHERE check_id=?`, id); n != 2 { // uuid and steam id of Alpha
		t.Fatalf("%d author keys", n)
	}
	e.at(time.Second)
	e.say("2", "x")
	e.at(time.Second)
	e.say("2", "y")
	_, frozen := e.row(id)
	if !strings.Contains(frozen, "x") || frozen == req {
		t.Fatalf("not updated: %q", frozen)
	}
	// later messages change nothing in a ready check
	e.at(time.Second)
	e.say("1", "z")
	if _, again := e.row(id); again != frozen {
		t.Fatalf("a ready request changed:\n%s\n%s", frozen, again)
	}
	// the display copy has the real names and the text with identifiers removed, never the request's @n
	var shown string
	e.st.DB.QueryRow(`SELECT messages FROM chat_checks WHERE id=?`, id).Scan(&shown)
	var ms []Message
	if err := json.Unmarshal([]byte(shown), &ms); err != nil || len(ms) != 3 || ms[0].Name != "Alpha" || !ms[0].Target || ms[1].Name != "Bravo" {
		t.Fatalf("%v %s", err, shown)
	}
}

func TestAfterARestartWaitingChecksAreSentWithWhatTheyHave(t *testing.T) {
	e := newEnv(t)
	id := e.say("1", "only message")
	if e.state(id) != CheckWaiting {
		t.Fatal("not waiting")
	}
	// the program stops and starts: a new service on the same database
	s2, err := New(Options{DB: e.st, Box: e.s.box, Keyer: e.keyer, Clock: e.clock.Now})
	if err != nil {
		t.Fatal(err)
	}
	s2.restart()
	if e.state(id) != CheckReady {
		t.Fatalf("state %s", e.state(id))
	}
	e.s = s2
	e.pump()
	if e.state(id) != CheckScored {
		t.Fatalf("state %s", e.state(id))
	}
	if got := e.fake.Stored(testClient); len(got) != 1 {
		t.Fatalf("%d checks at the service", len(got))
	}
}

func TestAtMostTwoThousandUnsentRows(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < MaxUnsent; i++ {
		if _, err := e.st.DB.Exec(`INSERT INTO chat_checks(id,server_id,ts,channel,state) VALUES(?,?,?,?,?)`, fmt.Sprintf("old-%d", i), "srv9", "2026-12-01T00:00:00Z", "all", CheckReady); err != nil {
			t.Fatal(err)
		}
	}
	if id := e.say("1", "one too many"); id == "" {
		t.Fatal("the first message after the limit is taken in by Observe (the intake finds out)")
	}
	if n := e.count(`SELECT COUNT(*) FROM chat_checks WHERE server_id='srv1'`); n != 0 {
		t.Fatalf("a row was written beyond the limit: %d", n)
	}
	if e.s.Dropped() != 1 {
		t.Fatalf("dropped %d", e.s.Dropped())
	}
	// now Observe knows and says so at once
	if id := e.s.Observe(e.snapshot("srv1", gamelog.ChannelAll, "1", "again")); id != "" {
		t.Fatalf("taken: %s", id)
	}
	if e.s.Dropped() != 2 {
		t.Fatalf("dropped %d", e.s.Dropped())
	}
}
