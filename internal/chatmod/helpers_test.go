// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package chatmod

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/chatmod/chatmodtest"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/gamelog"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/privacy"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/secretbox"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

func TestMain(m *testing.M) { os.Exit(storetest.Run(m)) }

const testKey = "test-key-one"
const testClient = "client-a"

// fakeClock is the time of a test: it moves when the test says so.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type env struct {
	t     *testing.T
	s     *Service
	st    *store.Store
	fake  *chatmodtest.Server
	clock *fakeClock
	keyer *privacy.Keyer
	log   *bytes.Buffer
	// roster is who is on the server "srv1"
	roster []Player
}

func ptr[T any](v T) *T { return &v }

// newEnv builds a service that is switched on against a fake service. Nothing runs by itself: the test calls Sync and Step.
func newEnv(t *testing.T) *env {
	t.Helper()
	e := newBareEnv(t)
	if err := e.s.Save(SaveInput{Enabled: true, URL: e.fake.URL, Key: ptr(testKey)}); err != nil {
		t.Fatal(err)
	}
	return e
}

// newBareEnv is newEnv without the settings.
func newBareEnv(t *testing.T) *env {
	t.Helper()
	st, err := storetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	box, err := secretbox.NewFromKey(bytes.Repeat([]byte{9}, 32))
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, st: st, clock: &fakeClock{t: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)}, keyer: privacy.NewKeyerFromSecret("chat test"), log: &bytes.Buffer{}}
	e.fake = chatmodtest.New(map[string]string{testKey: testClient})
	t.Cleanup(e.fake.Close)
	e.s, err = New(Options{DB: st, Box: box, Keyer: e.keyer, Clock: e.clock.Now})
	if err != nil {
		t.Fatal(err)
	}
	// every log line of the test is kept: none may hold a message, a key or an author key (see TestNothingSecretIsLogged)
	log.SetOutput(e.log)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	e.roster = []Player{
		{ID: "1", Name: "Alpha", Team: "GDI", UUID: "uuid-alpha", SteamID: "0x0110000100000001"},
		{ID: "2", Name: "Bravo", Team: "GDI", HWID: "hwid-bravo"},
		{ID: "3", Name: "Charlie", Team: "Nod", UUID: "uuid-charlie"},
		{ID: "4", Name: "Delta", Team: "Nod", UUID: "uuid-delta"},
	}
	return e
}

// snapshot is a message by the player with this number, as the instance would hand it over.
func (e *env) snapshot(server, channel, id, text string) Snapshot {
	var p Player
	for _, q := range e.roster {
		if q.ID == id {
			p = q
		}
	}
	return Snapshot{ServerID: server, At: e.clock.Now(), Channel: channel, Team: p.Team, PlayerID: id, Name: p.Name, Text: text, Players: e.roster}
}

// say takes a message in and returns its check id; the message is processed at once.
func (e *env) say(id, text string) string {
	e.t.Helper()
	return e.sayOn("srv1", gamelog.ChannelAll, id, text)
}

func (e *env) sayOn(server, channel, id, text string) string {
	e.t.Helper()
	cid := e.s.Observe(e.snapshot(server, channel, id, text))
	e.s.Sync()
	return cid
}

// pump runs the sender until it has nothing to do.
func (e *env) pump() int {
	e.t.Helper()
	n := 0
	for e.s.Step(context.Background()) {
		if n++; n > 500 {
			e.t.Fatal("the sender does not stop")
		}
	}
	return n
}

func (e *env) row(id string) (state, request string) {
	e.t.Helper()
	if err := e.st.DB.QueryRow(`SELECT state, request FROM chat_checks WHERE id=?`, id).Scan(&state, &request); err != nil {
		return "", ""
	}
	return
}

func (e *env) count(q string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.st.DB.QueryRow(q, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *env) state(id string) string { s, _ := e.row(id); return s }

// wireOf reads the request stored for a check.
func (e *env) wireOf(id string) wireRequest {
	e.t.Helper()
	_, req := e.row(id)
	var w wireRequest
	if err := json.Unmarshal([]byte(req), &w); err != nil {
		e.t.Fatalf("request of %s: %q %v", id, req, err)
	}
	return w
}

// texts lists the texts of a request in order.
func texts(w wireRequest) []string {
	var out []string
	for _, m := range w.Messages {
		out = append(out, m.Text)
	}
	return out
}

func fail(t *testing.T, format string, a ...any) { t.Helper(); t.Fatalf(format, a...) }

var _ = fmt.Sprint
var _ = strings.Contains

// newBareEnv2 makes a second box with another key.
func newBareEnv2(t *testing.T) (*secretbox.Box, error) {
	return secretbox.NewFromKey(bytes.Repeat([]byte{3}, 32))
}

// rawRow writes a row as the service would have left it: the columns that are given, the rest empty.
func (e *env) rawRow(id, server, state string, cols map[string]string) string {
	e.t.Helper()
	if id == "" {
		id, _ = newID()
	}
	names, marks := []string{"id", "server_id", "ts", "channel", "state"}, []string{"?", "?", "?", "?", "?"}
	args := []any{id, server, store.Time(e.clock.Now()), "all", state}
	for k, v := range cols {
		names, marks, args = append(names, k), append(marks, "?"), append(args, v)
	}
	if _, err := e.st.DB.Exec(`INSERT INTO chat_checks(`+strings.Join(names, ",")+`) VALUES(`+strings.Join(marks, ",")+`)`, args...); err != nil {
		e.t.Fatal(err)
	}
	return id
}
