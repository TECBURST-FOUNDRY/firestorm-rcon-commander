// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package chatmod

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/chatmod/chatmodtest"
)

// scene writes four messages and returns the check of the second.
func (e *env) scene(texts ...string) string {
	var target string
	for i, text := range texts {
		id := []string{"1", "2", "1", "3", "4"}[i%5]
		cid := e.say(id, text)
		if i == 1 {
			target = cid
		}
		e.at(5 * time.Second)
	}
	e.at(Gap + time.Second)
	return target
}

func TestTheRequestHoldsNoNameNoIdentifierAndNoServerName(t *testing.T) {
	e := newEnv(t)
	e.roster[0].Name = "Alpha"
	target := e.scene(
		"hi Bravo, it is alpha",
		"charlie said my ip is 203.0.113.9 and uuid uuid-alpha, mail DELTA about 0x0110000100000001",
		"play on Server-Name-Secret?",
		"@2 is a name too",
	)
	_, req := e.row(target)
	for _, secret := range []string{"Alpha", "Bravo", "Charlie", "Delta", "alpha", "203.0.113.9", "uuid-alpha", "uuid-charlie", "hwid-bravo", "0x0110000100000001", "srv1", "GDI", "Nod"} {
		if strings.Contains(strings.ToLower(req), strings.ToLower(secret)) && secret != "Server-Name-Secret" {
			// the one text of a player that holds "srv1" is not there: nothing else may
			t.Errorf("the request holds %q:\n%s", secret, req)
		}
	}
	var w wireRequest
	if err := json.Unmarshal([]byte(req), &w); err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^s-[0-9a-f]{16}$`).MatchString(w.Source) {
		t.Errorf("source %q", w.Source)
	}
	// the author numbers: the same person has the same number, in order of appearance
	var authors []string
	for _, m := range w.Messages {
		authors = append(authors, m.Author)
	}
	if got := strings.Join(authors, ","); got != "1,2,1,3,4"[:len(got)] {
		t.Errorf("authors %s", got)
	}
	// every author has one or two keys of the right form, and no key is one of the keys of the API
	for n, keys := range w.AuthorKeys {
		if len(keys) < 1 || len(keys) > 2 {
			t.Errorf("author %s has %d keys", n, len(keys))
		}
		for _, k := range keys {
			if !chatmodtest.KeyRe.MatchString(k) || len(k) != 34 {
				t.Errorf("key %q", k)
			}
			if k == e.keyer.Key("uuid", "uuid-alpha") {
				t.Errorf("the key of the API was used")
			}
		}
	}
	if keys := w.AuthorKeys["1"]; len(keys) != 2 || keys[0] != e.keyer.AuthorKey("uuid", "uuid-alpha") || keys[1] != e.keyer.AuthorKey("steamId", "0x0110000100000001") {
		t.Errorf("keys of Alpha: %v", keys)
	}
	// the message the server name appears in is the player's own text: the service sees what the player wrote
	if !strings.Contains(req, "Server-Name-Secret") {
		t.Errorf("a player's own text must stay: %s", req)
	}
}

func TestNamesBecomeTheNumbersOfTheirAuthors(t *testing.T) {
	e := newEnv(t)
	target := e.scene("hello", "Alpha, ask charlie and Delta", "ok Alpha", "back", "x")
	got := texts(e.wireOf(target))
	// Alpha wrote messages 1 and 3 and is author 1; Bravo wrote the marked one (author 2); Charlie wrote message 4 (author 3)
	if got[1] != "@1, ask @3 and @5" && got[1] != "@1, ask @3 and @4" {
		t.Fatalf("%q", got)
	}
}

func TestAnAuthorWhoAlreadyLeftIsStillReplaced(t *testing.T) {
	e := newEnv(t)
	a := e.say("3", "Charlie here")
	e.at(time.Second)
	// Charlie leaves: the next messages come from a roster without him
	e.roster = []Player{e.roster[0], e.roster[1]}
	b := e.say("1", "Charlie left, he was rude")
	e.at(time.Second)
	e.say("2", "who is charlie?")
	e.at(Gap + time.Second)
	e.s.Sync()
	for _, id := range []string{a, b} {
		for _, text := range texts(e.wireOf(id)) {
			if strings.Contains(strings.ToLower(text), "charlie") {
				t.Errorf("a name that is not on the server any more is in the request: %q", text)
			}
		}
	}
}

func TestANameWithExpressionCharactersInTheRoster(t *testing.T) {
	e := newEnv(t)
	e.roster = append(e.roster, Player{ID: "5", Name: "a.*(b", Team: "GDI", UUID: "uuid-regex"}, Player{ID: "6", Name: "[", Team: "GDI", UUID: "uuid-bracket"}, Player{ID: "7", Name: ".", Team: "GDI", UUID: "uuid-dot"})
	id := e.say("1", "a.*(b is here, aaab not, [ and . and ok.")
	e.at(Gap + time.Second)
	e.s.Sync()
	got := texts(e.wireOf(id))[0]
	if strings.Contains(got, "a.*(b") || !strings.Contains(got, "aaab") {
		t.Fatalf("%q", got)
	}
	if !strings.Contains(got, "[ and . and ok.") {
		t.Fatalf("a name that is only a sign must not eat the signs of the sentence: %q", got)
	}
}

func TestTheFakeServiceAcceptsEverythingTheServiceBuilds(t *testing.T) {
	e := newEnv(t)
	var ids []string
	for i, tx := range []string{"one", "two Alpha", "three", "four", "five", "six"} {
		ids = append(ids, e.say([]string{"1", "2", "3", "1", "2", "3"}[i], tx))
		e.at(time.Second)
	}
	e.at(Gap + time.Second)
	e.s.Sync()
	e.pump()
	for _, id := range ids {
		if e.state(id) != CheckScored {
			t.Errorf("%s is %s", id, e.state(id))
		}
	}
	if n := len(e.fake.Stored(testClient)); n != len(ids) {
		t.Fatalf("%d of %d checks stored at the service", n, len(ids))
	}
}
