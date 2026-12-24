// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package chatmod

import (
	"testing"
	"time"
)

func (e *env) authorKeysOf(id string) map[string][]string {
	e.t.Helper()
	return e.wireOf(id).AuthorKeys
}

// Two people who show the same hardware id are two authors, and each keeps the keys of his own identifiers.
func TestTwoPeopleWithTheSameHardwareIdStayTwoAuthorsWithTheirOwnKeys(t *testing.T) {
	e := newEnv(t)
	e.pump()
	e.roster = []Player{
		{ID: "21", Name: "Pia", Team: "GDI", HWID: "hw-shared", SteamID: "0x0110000100000101"},
		{ID: "22", Name: "Quin", Team: "GDI", HWID: "hw-shared", SteamID: "0x0110000100000202"},
	}
	e.say("21", "hi from pia")
	e.clock.Add(time.Second)
	q := e.say("22", "hi from quin")
	e.clock.Add(10 * time.Minute)
	e.s.Sync()
	w := e.wireOf(q)
	if len(w.AuthorKeys) != 2 || w.Messages[0].Author == w.Messages[1].Author {
		t.Fatalf("one author for two people: %v", w.AuthorKeys)
	}
	kq := e.keyer.AuthorKey("steamId", "0x0110000100000202")
	if e.count(`SELECT COUNT(*) FROM chat_check_authors WHERE check_id=? AND author_key=?`, q, kq) != 1 {
		t.Fatal("the SteamID key of the second person is not stored for his check")
	}
	// the key of the hardware id is made for nobody who has a SteamID
	if e.count(`SELECT COUNT(*) FROM chat_check_authors WHERE author_key=?`, e.keyer.AuthorKey("hwid", "hw-shared")) != 0 {
		t.Fatal("a hardware id key stands beside a SteamID key")
	}
}

// People with nothing but a hardware id are told apart by it: the same one is the same author.
func TestPeopleWithNothingButAHardwareIdAreTheSameAuthorWhenItIsTheSame(t *testing.T) {
	e := newEnv(t)
	e.pump()
	e.roster = []Player{
		{ID: "31", Name: "Rue", Team: "GDI", HWID: "hw-one"},
		{ID: "32", Name: "Sam", Team: "GDI", HWID: "hw-two"},
	}
	e.say("31", "first")
	e.clock.Add(time.Second)
	e.say("32", "second")
	e.clock.Add(time.Second)
	id := e.say("31", "third")
	e.clock.Add(10 * time.Minute)
	e.s.Sync()
	w := e.wireOf(id)
	if len(w.AuthorKeys) != 2 || w.Messages[0].Author != w.Messages[2].Author {
		t.Fatalf("%v %v", w.AuthorKeys, w.Messages)
	}
	if keys := w.AuthorKeys[w.Messages[0].Author]; len(keys) != 1 || keys[0] != e.keyer.AuthorKey("hwid", "hw-one") {
		t.Fatalf("%v", keys)
	}
}

// A UUID that is learned later in the same visit does not make one person two authors where the panel can know it.
func TestAUUIDLearnedLaterInTheSameVisitIsStillOneAuthor(t *testing.T) {
	e := newEnv(t)
	e.pump()
	joined := e.clock.Now().Add(-time.Hour)
	steam := "0x0110000100000101"
	t.Run("steam first", func(t *testing.T) {
		e.roster = []Player{{ID: "21", Name: "Pia", Team: "GDI", SteamID: steam, Joined: joined}}
		e.say("21", "first, before the uuid came")
		e.clock.Add(time.Second)
		e.roster = []Player{{ID: "21", Name: "Pia", Team: "GDI", SteamID: steam, UUID: "uuid-pia", Joined: joined}}
		id := e.say("21", "second, with the uuid")
		e.clock.Add(10 * time.Minute)
		e.s.Sync()
		w := e.wireOf(id)
		if len(w.AuthorKeys) != 1 || w.Messages[0].Author != w.Messages[1].Author {
			t.Fatalf("two authors: %v", w.AuthorKeys)
		}
		if keys := w.AuthorKeys["1"]; len(keys) != 2 {
			t.Fatalf("%v", keys)
		}
	})
	t.Run("hardware id first", func(t *testing.T) {
		e.roster = []Player{{ID: "23", Name: "Tess", Team: "GDI", HWID: "hw-tess", Joined: joined}}
		e.say("23", "first, with nothing but a hardware id")
		e.clock.Add(time.Second)
		e.roster = []Player{{ID: "23", Name: "Tess", Team: "GDI", HWID: "hw-tess", UUID: "uuid-tess", SteamID: "0x0110000100000303", Joined: joined}}
		id := e.say("23", "second, with the strong ones")
		e.clock.Add(10 * time.Minute)
		e.s.Sync()
		w := e.wireOf(id)
		if len(w.AuthorKeys) != 1 || w.Messages[0].Author != w.Messages[1].Author {
			t.Fatalf("two authors: %v", w.AuthorKeys)
		}
		// the key of the hardware id never stands beside the others
		keys := w.AuthorKeys["1"]
		if len(keys) != 2 || keys[0] != e.keyer.AuthorKey("uuid", "uuid-tess") || keys[1] != e.keyer.AuthorKey("steamId", "0x0110000100000303") {
			t.Fatalf("%v", keys)
		}
	})
}

// Another UUID under the same number and name is another person, and an author never has more than two keys.
func TestAnotherUUIDUnderTheSameNumberAndNameIsAnotherAuthor(t *testing.T) {
	e := newEnv(t)
	e.pump()
	e.roster = []Player{{ID: "41", Name: "Uma", Team: "GDI", UUID: "uuid-one"}}
	e.say("41", "first")
	e.clock.Add(time.Second)
	e.roster = []Player{{ID: "41", Name: "Uma", Team: "GDI", UUID: "uuid-two"}}
	id := e.say("41", "second")
	e.clock.Add(10 * time.Minute)
	e.s.Sync()
	w := e.wireOf(id)
	if len(w.AuthorKeys) != 2 {
		t.Fatalf("%v", w.AuthorKeys)
	}
	for n, keys := range w.AuthorKeys {
		if len(keys) > 2 {
			t.Errorf("author %s has %d keys", n, len(keys))
		}
	}
}

// Until the panel has read the list of the players once, the names are not known and no message is taken in.
func TestAMessageIsNotTakenInBeforeTheNamesOfThePlayersAreKnown(t *testing.T) {
	e := newEnv(t)
	sn := e.snapshot("srv1", "all", "1", "hello")
	sn.NamesUnknown = true
	if id := e.s.Observe(sn); id != "" {
		t.Fatalf("taken: %s", id)
	}
	if e.s.Skipped() != 1 {
		t.Fatalf("skipped %d", e.s.Skipped())
	}
	if st, _ := e.s.Status(); st.Skipped != 1 {
		t.Fatalf("status skipped %d", st.Skipped)
	}
	sn.NamesUnknown = false
	if id := e.s.Observe(sn); id == "" {
		t.Fatal("not taken")
	}
}

// The names of what a player had before in this visit, and the tagless names, are replaced in the request of a message
// of somebody else.
func TestEarlierAndTaglessNamesOfPlayersAreReplacedInTheRequest(t *testing.T) {
	e := newEnv(t)
	e.pump()
	e.roster = []Player{
		{ID: "1", Name: "Alpha", Team: "GDI", UUID: "uuid-alpha"},
		{ID: "5", Name: "[CLAN]Echo", Team: "GDI", UUID: "uuid-echo", Earlier: []string{"Foxtrot"}},
	}
	id := e.say("1", "echo and foxtrot and clan echo are the same")
	e.clock.Add(10 * time.Minute)
	e.s.Sync()
	got := texts(e.wireOf(id))
	if got[0] != "@2 and @2 and clan @2 are the same" {
		t.Fatalf("%q", got)
	}
}
