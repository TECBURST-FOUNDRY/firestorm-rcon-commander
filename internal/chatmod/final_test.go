// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package chatmod

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/chatmod/chatmodtest"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/secretbox"
)

// The program cancels its context first, and the instances may still hand messages over before they are stopped:
// Close writes what is in the queue even then.
func TestCloseAfterTheContextWasCancelledStillWritesTheQueue(t *testing.T) {
	e := newEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	e.s.Start(ctx)
	cancel()
	var ids []string
	for i := 0; i < 10; i++ {
		ids = append(ids, e.s.Observe(e.snapshot("srv1", "all", "1", fmt.Sprint("late message ", i))))
	}
	e.s.Close()
	for _, id := range ids {
		if e.state(id) == "" {
			t.Fatalf("%s was lost", id)
		}
	}
}

// A request cut off by the end of the program may have arrived: the time of the first try stays.
func TestAnInterruptedRequestKeepsTheTimeOfTheFirstTry(t *testing.T) {
	e := newEnv(t)
	e.pump() // learns the name of the client
	id := e.ready("interrupted")
	hold := make(chan struct{})
	e.fake.Enqueue(chatmodtest.Reply{Block: hold})
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for len(e.fake.CallsTo("POST", "/v1/checks")) == 0 {
			time.Sleep(time.Millisecond)
		}
		cancel() // the program ends while the request is on its way
	}()
	e.s.Step(ctx)
	close(hold)
	if e.state(id) != CheckReady {
		t.Fatalf("state %q", e.state(id))
	}
	var tried string
	e.st.DB.QueryRow(`SELECT first_try_at FROM chat_checks WHERE id=?`, id).Scan(&tried)
	if tried == "" {
		t.Fatal("the first try was forgotten although the request may have arrived")
	}
	// the check is still sent afterwards
	e.clock.Add(time.Minute)
	e.pump()
	if e.state(id) != CheckScored {
		t.Fatalf("state %q", e.state(id))
	}
}

// A key file that was replaced makes the sealed key unreadable: that is reported until a new key is typed in.
func TestAKeyThatDoesNotOpenStaysLostUntilANewOneIsGiven(t *testing.T) {
	e := newEnv(t)
	other, err := secretbox.NewFromKey(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	s2, err := New(Options{DB: e.st, Box: other, Keyer: e.keyer, Clock: e.clock.Now})
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := s2.Status(); st.State != StateKeyUnreadable || !st.KeySet {
		t.Fatalf("%+v", st)
	}
	// saving something else does not make it readable
	if err := s2.Save(SaveInput{Enabled: true, URL: e.fake.URL}); err != nil {
		t.Fatal(err)
	}
	if st, _ := s2.Status(); st.State != StateKeyUnreadable {
		t.Fatalf("%+v", st)
	}
	if _, _, err := s2.Probe("", ""); err == nil {
		t.Fatal("probe with a lost key")
	}
	if err := s2.Save(SaveInput{Enabled: true, URL: e.fake.URL, Key: ptr(testKey)}); err != nil {
		t.Fatal(err)
	}
	if st, _ := s2.Status(); st.State == StateKeyUnreadable {
		t.Fatalf("%+v", st)
	}
}

// Whatever redaction and the replacement of names make of a text, the request never carries more than 4000 characters.
func TestARequestNeverCarriesMoreThan4000Characters(t *testing.T) {
	e := newEnv(t)
	long := strings.Repeat("Alpha says ", 2000)
	id := e.say("2", long)
	e.at(Gap + time.Second)
	e.s.Sync()
	w := e.wireOf(id)
	for _, m := range w.Messages {
		if n := len([]rune(m.Text)); n > maxText {
			t.Fatalf("%d characters", n)
		}
	}
	e.pump()
	if len(e.fake.Stored(testClient)) != 1 {
		t.Fatal("the service did not take it")
	}
}

func TestGetListAndTheStatusCounts(t *testing.T) {
	e := newEnv(t)
	e.pump()
	now := nowText(e)
	flagged1 := e.rawRow("", "srv1", CheckScored, map[string]string{"review": "flagged", "scored_at": now})
	flagged2 := e.rawRow("", "srv2", CheckScored, map[string]string{"review": "flagged", "scored_at": now})
	sample := e.rawRow("", "srv1", CheckScored, map[string]string{"review": "sample", "scored_at": now})
	decided := e.rawRow("", "srv1", CheckScored, map[string]string{"review": "flagged", "scored_at": now, "verdict": "spam", "verdict_at": now, "verdict_state": "sent"})
	e.rawRow("", "srv1", CheckReady, nil)
	e.rawRow("", "srv1", CheckWaiting, nil)

	items, total, open, err := e.s.List(Filter{View: "open", Limit: 10})
	if err != nil || total != 2 || open != 2 || len(items) != 2 {
		t.Fatalf("%d %d %d %v", len(items), total, open, err)
	}
	items, total, open, _ = e.s.List(Filter{View: "open", Servers: []string{"srv1"}, Limit: 10})
	if total != 1 || open != 1 || len(items) != 1 || items[0].ID != flagged1 {
		t.Fatalf("%d %d %d", len(items), total, open)
	}
	items, total, _, _ = e.s.List(Filter{View: "open", Servers: []string{}, Limit: 10})
	if total != 0 || len(items) != 0 {
		t.Fatalf("a person who sees no server sees %d", total)
	}
	if _, total, _, _ = e.s.List(Filter{View: "other", Limit: 10}); total != 1 {
		t.Fatalf("other: %d", total)
	}
	if items, total, _, _ = e.s.List(Filter{View: "done", Limit: 10}); total != 1 || items[0].ID != decided {
		t.Fatalf("done: %d", total)
	}
	if items, total, _, _ = e.s.List(Filter{View: "open", Limit: 1, Offset: 1}); total != 2 || len(items) != 1 {
		t.Fatalf("paging: %d %d", total, len(items))
	}
	// Get belongs to a server: another server's id is no check
	if c, err := e.s.Get("srv1", flagged1); err != nil || c.ID != flagged1 || c.Review != "flagged" {
		t.Fatalf("%+v %v", c, err)
	}
	if _, err := e.s.Get("srv1", flagged2); !errors.Is(err, ErrNoCheck) {
		t.Fatalf("%v", err)
	}
	if _, err := e.s.SetVerdict("srv1", flagged2, "spam", "m"); !errors.Is(err, ErrNoCheck) {
		t.Fatalf("%v", err)
	}
	if _, err := e.s.SetVerdict("srv1", sample, "great", "m"); !errors.Is(err, ErrBadVerdict) {
		t.Fatalf("%v", err)
	}
	st, err := e.s.Status()
	if err != nil || st.Waiting != 2 || st.Open != 2 {
		t.Fatalf("%+v %v", st, err)
	}
	// the page is visible while on, and when off only while flagged checks wait for a person
	if ok, _ := e.s.PageVisible(); !ok {
		t.Fatal("hidden while on")
	}
	if err := e.s.Save(SaveInput{Enabled: false, URL: e.fake.URL}); err != nil {
		t.Fatal(err)
	}
	if ok, _ := e.s.PageVisible(); !ok {
		t.Fatal("hidden although flagged checks wait")
	}
	e.st.DB.Exec(`UPDATE chat_checks SET verdict='abuse', verdict_state='queued' WHERE review='flagged' AND verdict=''`)
	if ok, _ := e.s.PageVisible(); ok {
		t.Fatal("visible although nothing is open")
	}
}

func nowText(e *env) string { return e.clock.Now().UTC().Format(time.RFC3339) }
