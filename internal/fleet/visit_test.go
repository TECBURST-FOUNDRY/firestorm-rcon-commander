// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package fleet

import (
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/gamelog"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/history"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// A server is removed while the queue of player events is full: no poll comes that would close its sessions later, so
// the fleet tries again until the queue takes it.
func TestRemoveClosesTheSessionsAlthoughTheQueueIsFull(t *testing.T) {
	old := closeRetry
	closeRetry = 20 * time.Millisecond
	t.Cleanup(func() { closeRetry = old })
	f, st, _ := newFleet(t)
	h, err := history.New(st)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	f.deps.History = h
	sum, err := f.Add(input("One", 1))
	if err != nil {
		t.Fatal(err)
	}
	h.Track(sum.ID, gamelog.Event{Kind: gamelog.KindEnter, PlayerID: "7", Name: "Anna"}, time.Now().Add(-time.Minute))
	release := storetest.Hang(t, st, func(q string) bool { return strings.Contains(q, "INSERT INTO player_sessions") })
	h.TrackAsync("other", gamelog.Event{Kind: gamelog.KindEnter, PlayerID: "1"}, time.Now()) // hangs
	for k := 0; k < 5000; k++ {                                                              // more than the queue holds, and nothing to write for them later
		h.TrackAsync("other", gamelog.Event{Kind: gamelog.KindExit, PlayerID: "2"}, time.Now())
	}
	if err := f.Remove(sum.ID); err != nil {
		t.Fatal(err)
	}
	if s, _ := h.Latest(sum.ID, "7"); s.LeftAt != nil {
		t.Fatal("the queue was not full")
	}
	storetest.Heal(st)
	release()
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if s, _ := h.Latest(sum.ID, "7"); s.LeftAt != nil {
			return
		}
		if time.Now().After(end) {
			t.Fatal("the session of the removed server stays open")
		}
	}
}

// When a server got a tag is kept when its connection changes too, which makes a new instance.
func TestTagTimesOutliveANewConnection(t *testing.T) {
	f, _, _ := newFleet(t)
	sum, err := f.Add(input("One", 1))
	if err != nil {
		t.Fatal(err)
	}
	tags := []string{"eu"}
	if _, err := f.Update(sum.ID, Patch{Tags: &tags}); err != nil {
		t.Fatal(err)
	}
	in, _ := f.Get(sum.ID)
	at := in.Config().TagSince["eu"]
	if at.IsZero() {
		t.Fatal("no time for a new tag")
	}
	port, pw, more := 2, "pw", []string{"eu", "us"}
	if _, err := f.Update(sum.ID, Patch{RconPort: &port, Password: &pw, Tags: &more}); err != nil {
		t.Fatal(err)
	}
	in, _ = f.Get(sum.ID)
	if since := in.Config().TagSince; !since["eu"].Equal(at) || since["us"].IsZero() {
		t.Fatalf("times of the tags after a new connection: %v, eu was %v", since, at)
	}
}
