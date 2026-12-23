// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package chatmod

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/chatmod/chatmodtest"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

func key(n int) string { return fmt.Sprintf("k_%032x", n) }

func TestADeletionOfAuthorsGoesOutAndTheCountIsStored(t *testing.T) {
	e := newEnv(t)
	e.pump()
	a, b := e.ready("one"), ""
	e.pump()
	keys := e.s.keyerKeysOf(t, "uuid-alpha")
	_ = b
	if n := len(e.fake.Stored(testClient)); n != 1 {
		t.Fatalf("%d stored", n)
	}
	if err := QueueAuthorDeletion(e.st.DB, keys, e.clock.Now()); err != nil {
		t.Fatal(err)
	}
	e.pump()
	var deleted int
	var done string
	e.st.DB.QueryRow(`SELECT deleted, done_at FROM chat_deletions`).Scan(&deleted, &done)
	if deleted != 1 || done == "" {
		t.Fatalf("%d %q", deleted, done)
	}
	if len(e.fake.Stored(testClient)) != 0 {
		t.Fatal("the service still holds the check")
	}
	_ = a
	if st := e.status(); st.Pending != 0 || len(st.Refused) != 0 {
		t.Fatalf("%+v", st)
	}
}

func (s *Service) keyerKeysOf(t *testing.T, uuid string) []string {
	return s.keyer.AuthorKeys(uuid, "", "")
}

func TestMoreThan64KeysBecomeSeveralDeletions(t *testing.T) {
	e := newEnv(t)
	var keys []string
	for i := 0; i < 150; i++ {
		keys = append(keys, key(i))
	}
	if err := QueueAuthorDeletion(e.st.DB, keys, e.clock.Now()); err != nil {
		t.Fatal(err)
	}
	if n := e.count(`SELECT COUNT(*) FROM chat_deletions`); n != 3 {
		t.Fatalf("%d deletions", n)
	}
	e.pump()
	for _, c := range e.fake.CallsTo("POST", "/v1/authors/delete") {
		var b struct{ Keys []string }
		if json.Unmarshal([]byte(c.Body), &b) != nil || len(b.Keys) > 64 || len(b.Keys) == 0 {
			t.Fatalf("%d keys in one deletion", len(b.Keys))
		}
	}
	if e.count(`SELECT COUNT(*) FROM chat_deletions WHERE done_at<>''`) != 3 {
		t.Fatal("not all done")
	}
}

func TestADeletionIsRepeatedUntilItWorksAndANotFoundMeansItDidNotArrive(t *testing.T) {
	e := newEnv(t)
	e.pump()
	QueueCheckDeletion(e.st.DB, "5f0c1f0e-8a57-4a39-9a55-0f7d6b1f2c11", e.clock.Now())
	e.fake.Enqueue(chatmodtest.Reply{Status: 500}, chatmodtest.Reply{Status: 502})
	e.pump()
	if e.count(`SELECT COUNT(*) FROM chat_deletions WHERE done_at=''`) != 1 {
		t.Fatal("done after an error")
	}
	for i := 0; i < 20 && e.count(`SELECT COUNT(*) FROM chat_deletions WHERE done_at=''`) == 1; i++ {
		e.clock.Add(time.Minute)
		e.pump()
	}
	if e.count(`SELECT COUNT(*) FROM chat_deletions WHERE done_at<>''`) != 1 {
		t.Fatal("never done")
	}
	// a 404 on a deletion is the wrong address: a deletion never answers not_found
	QueueCheckDeletion(e.st.DB, "6f0c1f0e-8a57-4a39-9a55-0f7d6b1f2c11", e.clock.Now())
	e.fake.Enqueue(chatmodtest.Reply{Status: 404, Code: "not_found"})
	e.pump()
	if e.status().State != StateWrongAddress || e.count(`SELECT COUNT(*) FROM chat_deletions WHERE done_at=''`) != 1 {
		t.Fatalf("%+v", e.status())
	}
	// and a 200 that is not the answer of the service is no success either
	e2 := newEnv(t)
	e2.pump()
	QueueAuthorDeletion(e2.st.DB, []string{key(1)}, e2.clock.Now())
	e2.fake.Enqueue(chatmodtest.Reply{Status: 200, Body: "<html></html>"})
	e2.pump()
	if e2.status().State != StateWrongAddress || e2.count(`SELECT COUNT(*) FROM chat_deletions WHERE done_at<>''`) != 0 {
		t.Fatalf("%+v", e2.status())
	}
}

func TestARefusedDeletionStaysVisibleAndIsNeverDropped(t *testing.T) {
	e := newEnv(t)
	e.pump()
	QueueAuthorDeletion(e.st.DB, []string{key(1)}, e.clock.Now())
	e.fake.Enqueue(chatmodtest.Reply{Status: 422})
	e.pump()
	st := e.status()
	if st.Pending != 0 || len(st.Refused) != 1 || st.Refused[0].Status != 422 || st.Refused[0].Code != "bad_request" || st.Refused[0].At.IsZero() {
		t.Fatalf("%+v", st)
	}
	n := len(e.fake.Calls())
	e.clock.Add(24 * time.Hour)
	e.pump()
	if len(e.fake.Calls()) != n {
		t.Fatal("a refused deletion was sent again")
	}
	// the keeping job never removes it, however old
	e.clock.Add(100 * 24 * time.Hour)
	if _, err := e.s.Keep(); err != nil {
		t.Fatal(err)
	}
	if st := e.status(); len(st.Refused) != 1 {
		t.Fatalf("%+v", st)
	}
	// the address and key stay while it is there
	if err := e.s.Save(SaveInput{Enabled: false, URL: ""}); err != ErrDeletionsPending {
		t.Fatalf("%v", err)
	}
	for _, status := range []int{400, 413, 415} {
		e.fake.Enqueue(chatmodtest.Reply{Status: status})
		QueueCheckDeletion(e.st.DB, "5f0c1f0e-8a57-4a39-9a55-0f7d6b1f2c1"+fmt.Sprint(status%10), e.clock.Now())
		e.pump()
	}
	if st := e.status(); len(st.Refused) != 4 {
		t.Fatalf("%+v", st)
	}
}

func TestResendSelectsByTheTimeItWasDelivered(t *testing.T) {
	e := newEnv(t)
	e.pump()
	QueueAuthorDeletion(e.st.DB, []string{key(1)}, e.clock.Now())
	e.pump()
	e.clock.Add(10 * 24 * time.Hour)
	backup := e.clock.Now()
	e.clock.Add(time.Hour)
	QueueAuthorDeletion(e.st.DB, []string{key(2)}, e.clock.Now().Add(-48*time.Hour)) // made long ago, delivered after the backup
	e.pump()
	n, err := e.s.Resend(backup)
	if err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
	e.pump()
	calls := e.fake.CallsTo("POST", "/v1/authors/delete")
	if len(calls) != 3 || !strings.Contains(calls[2].Body, key(2)) {
		t.Fatalf("%d calls", len(calls))
	}
	// the thirty days count from the day it was delivered
	e.clock.Add(29 * 24 * time.Hour)
	e.s.Keep()
	if e.count(`SELECT COUNT(*) FROM chat_deletions`) != 1 { // the first one is 39 days old, the one that was sent again 29
		t.Fatalf("%d", e.count(`SELECT COUNT(*) FROM chat_deletions`))
	}
	e.clock.Add(2 * 24 * time.Hour)
	e.s.Keep()
	if e.count(`SELECT COUNT(*) FROM chat_deletions`) != 0 {
		t.Fatalf("%d", e.count(`SELECT COUNT(*) FROM chat_deletions`))
	}
}

func TestSwitchingOffDropsUnsentChecksAndQueuedOnesStillGoOut(t *testing.T) {
	e := newEnv(t)
	e.pump()
	waiting := e.say("1", "still waiting")
	fresh := e.rawRow("", "srv1", CheckReady, nil)
	tried := e.rawRow("", "srv1", CheckReady, map[string]string{"first_try_at": store.Time(e.clock.Now())})
	scored := e.rawRow("", "srv1", CheckScored, map[string]string{"review": "borderline"})
	if err := e.s.Save(SaveInput{Enabled: false, URL: e.fake.URL}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{waiting, fresh, tried} {
		if e.state(id) != "" {
			t.Errorf("%s is %s", id, e.state(id))
		}
	}
	if e.state(scored) != CheckScored {
		t.Errorf("a scored check was removed by switching off")
	}
	if e.count(`SELECT COUNT(*) FROM chat_checks WHERE state IN ('waiting','ready')`) != 0 {
		t.Fatal("unsent checks stay")
	}
	// the one that may have arrived is deleted at the service, and that goes out although it is off
	e.pump()
	if len(e.fake.CallsTo("DELETE", "/v1/checks/"+tried)) != 1 || len(e.fake.CallsTo("DELETE", "/v1/checks/"+fresh)) != 0 {
		t.Fatalf("deletions: %v", e.fake.CallsTo("DELETE", "/v1/checks/"))
	}
	// nothing is taken in, and nothing new is sent
	if id := e.sayOn("srv1", "all", "1", "off now"); id != "" {
		t.Fatalf("%s", id)
	}
	n := len(e.fake.CallsTo("POST", "/v1/checks"))
	e.clock.Add(time.Hour)
	e.pump()
	if len(e.fake.CallsTo("POST", "/v1/checks")) != n {
		t.Fatal("a check was sent while off")
	}
	// a verdict that is queued still goes out while off, as long as address and key are there
	e.rawRow("5f0c1f0e-8a57-4a39-9a55-0f7d6b1f2c99", "srv1", CheckScored, map[string]string{"verdict": "abuse", "verdict_by": "m", "verdict_at": store.Time(e.clock.Now()), "verdict_state": "queued", "review": "flagged"})
	e.pump()
	if len(e.fake.CallsTo("PUT", "/v1/checks/5f0c1f0e")) != 1 {
		t.Fatal("the verdict did not go out while off")
	}
	if e.status().State != StateOff {
		t.Fatalf("%+v", e.status())
	}
	// switching off with an address and no key is fine; the queued messages in memory are gone too
	if len(e.s.convs) != 0 {
		t.Fatalf("%d conversations in memory", len(e.s.convs))
	}
}

func TestDiscardRemovesEveryUndecidedCheckAndDeletesThemAtTheService(t *testing.T) {
	e := newEnv(t)
	e.pump()
	sent := store.Time(e.clock.Now())
	flagged := e.rawRow("", "srv1", CheckScored, map[string]string{"review": "flagged", "first_try_at": sent})
	other := e.rawRow("", "srv1", CheckScored, map[string]string{"review": "sample", "first_try_at": sent})
	decided := e.rawRow("", "srv1", CheckScored, map[string]string{"review": "flagged", "verdict": "neither", "verdict_state": "sent", "verdict_at": sent, "first_try_at": sent})
	never := e.rawRow("", "srv1", CheckReady, nil)
	n, err := e.s.Discard()
	if err != nil || n != 3 {
		t.Fatalf("%d %v", n, err)
	}
	if e.state(flagged) != "" || e.state(other) != "" || e.state(never) != "" || e.state(decided) != CheckScored {
		t.Fatalf("%s %s %s %s", e.state(flagged), e.state(other), e.state(never), e.state(decided))
	}
	e.pump()
	for id, want := range map[string]int{flagged: 1, other: 1, never: 0, decided: 0} {
		if got := len(e.fake.CallsTo("DELETE", "/v1/checks/"+id)); got != want {
			t.Errorf("%d deletions of a check, want %d", got, want)
		}
	}
}

func TestARemovedServerTakesItsRowsAndUndecidedOnesAreDeletedAtTheService(t *testing.T) {
	e := newEnv(t)
	e.pump()
	mine := e.ready("on the server")
	e.pump()
	other := e.sayOn("srv2", "all", "1", "other")
	e.at(Gap + time.Second)
	e.s.ServerRemoved("srv1")
	if e.state(mine) != "" || e.state(other) == "" {
		t.Fatalf("%s %s", e.state(mine), e.state(other))
	}
	if e.count(`SELECT COUNT(*) FROM chat_sources WHERE server_id='srv1'`) != 0 || e.count(`SELECT COUNT(*) FROM chat_sources WHERE server_id='srv2'`) != 1 {
		t.Fatal("source names")
	}
	e.pump()
	if len(e.fake.CallsTo("DELETE", "/v1/checks/"+mine)) != 1 {
		t.Fatal("not deleted at the service")
	}
	// the message that was still in the queue when the server went is not written afterwards
	e.s.Observe(e.snapshot("srv3", "all", "1", "queued"))
	e.s.ServerRemoved("srv3")
	if e.count(`SELECT COUNT(*) FROM chat_checks WHERE server_id='srv3'`) != 0 {
		t.Fatal("a queued message came back")
	}
	// a removal the hook missed is done by the hourly job
	id := e.sayOn("srv4", "all", "1", "orphan")
	e.st.DB.Exec(`INSERT INTO retired_servers(id,retired_at) VALUES('srv4','2026-12-01T00:00:00Z')`)
	if _, err := e.s.Keep(); err != nil || e.state(id) != "" {
		t.Fatalf("%v %s", err, e.state(id))
	}
}

func TestCloseWritesWhatIsQueued(t *testing.T) {
	e := newEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.s.Start(ctx)
	var ids []string
	for i := 0; i < 20; i++ {
		ids = append(ids, e.s.Observe(e.snapshot("srv1", "all", "1", fmt.Sprint("message ", i))))
	}
	e.s.Close()
	for _, id := range ids {
		if e.state(id) == "" {
			t.Fatalf("%s was lost", id)
		}
	}
	e.s.Close() // twice is fine
}

func TestHoldStopsTheSenderAndTheIntakeAndDropsAPersonFromMemory(t *testing.T) {
	e := newEnv(t)
	e.pump()
	id := e.say("1", "alpha writes")
	e.at(time.Second)
	e.say("2", "bravo writes")
	release := e.s.Hold()
	// while held the intake and the sender cannot enter
	done := make(chan struct{})
	go func() { e.s.Sync(); e.s.Step(context.Background()); close(done) }()
	select {
	case <-done:
		t.Fatal("the intake or the sender ran while held")
	case <-time.After(50 * time.Millisecond):
	}
	e.s.DropFromMemory(e.keyer.AuthorKeys("uuid-alpha", "", ""))
	if len(e.s.convs[convKey{server: "srv1", channel: "all"}].msgs) != 1 {
		t.Fatalf("%d messages remain", len(e.s.convs[convKey{server: "srv1", channel: "all"}].msgs))
	}
	release()
	<-done
	e.at(time.Second)
	e.say("2", "bravo again")
	e.at(Gap + time.Second)
	e.s.Sync()
	// whoever is still waiting is not given Alpha's message as context any more
	_ = id
	for _, c := range e.s.convs {
		for _, m := range c.msgs {
			if m.name == "Alpha" {
				t.Fatal("Alpha is still in memory")
			}
		}
	}
}
