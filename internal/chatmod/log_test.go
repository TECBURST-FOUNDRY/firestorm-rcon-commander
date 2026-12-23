// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package chatmod

import (
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/chatmod/chatmodtest"
)

// No message text, key or author key reaches a log line, whatever goes wrong on the way.
func TestNothingSecretIsLogged(t *testing.T) {
	e := newEnv(t)
	const marker = "Zq9-unmistakable-text"
	e.fake.Enqueue(chatmodtest.Reply{Status: 401, Body: `{"error":"` + marker + ` ` + testKey + `","code":"unauthorized"}`})
	e.pump()
	id := e.say("1", marker+" first")
	e.at(time.Second)
	e.say("2", marker+" second")
	e.at(time.Second)
	e.say("2", marker+" third")
	e.clock.Add(ProbeEvery)
	e.pump()
	e.fake.Enqueue(chatmodtest.Reply{Status: 500, Body: marker + " " + testKey}, chatmodtest.Reply{Status: 422, Body: `{"error":"` + marker + `","code":"bad_request"}`})
	e.clock.Add(time.Minute)
	e.pump()
	e.clock.Add(time.Hour)
	e.pump()
	e.fake.Close() // no connection: the error of the client names the address
	QueueAuthorDeletion(e.st.DB, e.keyer.AuthorKeys("uuid-alpha", "", ""), e.clock.Now())
	e.clock.Add(time.Hour)
	e.pump()
	e.s.SetVerdict("srv1", id, "abuse", "moderator")
	e.s.Discard()
	e.s.Keep()
	e.s.Close()
	out := e.log.String()
	secrets := []string{marker, testKey, "Bearer", e.keyer.AuthorKey("uuid", "uuid-alpha"), "uuid-alpha", "Alpha", "Bravo", e.fake.URL, "127.0.0.1", "srv1"}
	for _, s := range secrets {
		if strings.Contains(out, s) {
			t.Errorf("the log holds %q:\n%s", s, out)
		}
	}
	if out == "" {
		t.Error("the test saw no log at all: it checks nothing")
	}
}
