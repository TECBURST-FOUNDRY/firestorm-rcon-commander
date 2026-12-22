// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/instance"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

type sseEvent struct{ Name, ID, Data string }

// openEvents opens GET /api/events with the query and sends every event on the channel; the channel closes when the stream ends.
func openEvents(t *testing.T, e *testEnv, cookie, query string) <-chan sseEvent {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, "GET", e.ts.URL+"/api/events"+query, nil)
	req.AddCookie(&http.Cookie{Name: CookieName, Value: cookie})
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if r.StatusCode != 200 {
		t.Fatalf("events %s: %d", query, r.StatusCode)
	}
	out := make(chan sseEvent, 256)
	go func() {
		defer r.Body.Close()
		defer close(out)
		var cur sseEvent
		sc := bufio.NewScanner(r.Body)
		for sc.Scan() {
			switch l := sc.Text(); {
			case strings.HasPrefix(l, "event: "):
				cur.Name = l[7:]
			case strings.HasPrefix(l, "id: "):
				cur.ID = l[4:]
			case strings.HasPrefix(l, "data: "):
				cur.Data = l[6:]
			case l == "":
				if cur.Name != "" {
					out <- cur
				}
				cur = sseEvent{}
			}
		}
	}()
	return out
}

// next waits for the next event named name (others are skipped); ok is false when the stream ended first.
func next(t *testing.T, ch <-chan sseEvent, name string, wait time.Duration) (sseEvent, bool) {
	t.Helper()
	timeout := time.After(wait)
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				return sseEvent{}, false
			}
			if ev.Name == name {
				return ev, true
			}
		case <-timeout:
			t.Fatalf("no %q event within %v", name, wait)
		}
	}
}

// Web finding 1: a corrected RCON password replaces the instance; the stream of the old one must end so the browser
// connects again and gets the new one (before, it stayed open with no source and the page stood still).
func TestEventsStreamEndsWhenInstanceIsReplaced(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.login()
	id := e.addServer(c)
	ch := openEvents(t, e, c, "?server="+id)
	if _, ok := next(t, ch, "detail", 5*time.Second); !ok {
		t.Fatal("no detail")
	}
	r := e.do("PATCH", "/api/servers/"+id, map[string]any{"password": "pw2"}, nil, c)
	if r.Code != 200 {
		t.Fatalf("patch %d %s", r.Code, r.Body)
	}
	deadline := time.After(5 * time.Second)
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				// a new stream gets the new instance's detail
				ch2 := openEvents(t, e, c, "?server="+id)
				if _, ok := next(t, ch2, "detail", 5*time.Second); !ok {
					t.Fatal("no detail after reconnect")
				}
				return
			}
		case <-deadline:
			t.Fatal("the stream of the replaced instance stayed open")
		}
	}
}

// A deleted server does not end the stream (a reconnect would only meet 404): `removed` arrives on it.
func TestEventsStreamStaysForRemoved(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.login()
	id := e.addServer(c)
	ch := openEvents(t, e, c, "?server="+id)
	if _, ok := next(t, ch, "detail", 5*time.Second); !ok {
		t.Fatal("no detail")
	}
	if r := e.do("DELETE", "/api/servers/"+id, nil, nil, c); r.Code != 204 {
		t.Fatalf("delete %d %s", r.Code, r.Body)
	}
	ev, ok := next(t, ch, "removed", 5*time.Second)
	if !ok || !strings.Contains(ev.Data, id) {
		t.Fatalf("removed: %v %+v", ok, ev)
	}
}

// Web finding 2: line numbers belong to one run of an instance. The stream names the run (`epoch`), and a client that
// resumes with another one gets the log from the start instead of nothing.
func TestEventsEpochRestartsTheLog(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.login()
	id := e.addServer(c)
	e.rcon.Emit("CHAT", "Say;", "GDI,5,Anna", "said:", "hello")
	in, _ := e.fleet.Get(id)
	deadline := time.Now().Add(3 * time.Second)
	for {
		b, _, cancel := in.SubscribeLog(0)
		cancel()
		if containsText(b, "hello") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no chat line in the ring")
		}
		time.Sleep(10 * time.Millisecond)
	}
	ch := openEvents(t, e, c, "?server="+id)
	ev, ok := next(t, ch, "epoch", 5*time.Second)
	var got struct{ Epoch string }
	if !ok || json.Unmarshal([]byte(ev.Data), &got) != nil || got.Epoch == "" || got.Epoch != in.Epoch() {
		t.Fatalf("epoch event: %v %+v", ok, ev)
	}
	first, ok := next(t, ch, "line", 5*time.Second)
	if !ok || first.ID == "" {
		t.Fatalf("no first line: %+v", first)
	}
	// resuming after seq 1 with the right epoch skips it; with another epoch it starts over
	same := openEvents(t, e, c, "?server="+id+"&since=1&epoch="+got.Epoch)
	l1, _ := next(t, same, "line", 5*time.Second)
	other := openEvents(t, e, c, "?server="+id+"&since=1&epoch=old")
	l2, _ := next(t, other, "line", 5*time.Second)
	if l1.ID == "1" || l2.ID != "1" {
		t.Fatalf("same epoch resumed at %q, other epoch at %q", l1.ID, l2.ID)
	}
	// a replaced instance has another epoch
	if r := e.do("PATCH", "/api/servers/"+id, map[string]any{"password": "pw2"}, nil, c); r.Code != 200 {
		t.Fatalf("patch %d %s", r.Code, r.Body)
	}
	in2, _ := e.fleet.Get(id)
	if in2.Epoch() == in.Epoch() {
		t.Fatal("the new instance kept the epoch of the old one")
	}
}

func containsText(b []instance.LogLine, s string) bool {
	for _, l := range b {
		if strings.Contains(l.Text, s) {
			return true
		}
	}
	return false
}

// Web finding 11: settings.manage guards no route; the role editor's catalogue does not offer it, a role that holds it
// stays valid and can be saved.
func TestRoleCatalogueHidesSettingsManage(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.login()
	r := e.do("POST", "/api/roles", map[string]any{"name": "Old", "permissions": []string{"servers.view", "settings.manage"}}, nil, c)
	if r.Code != 201 && r.Code != 200 {
		t.Fatalf("create role with settings.manage: %d %s", r.Code, r.Body)
	}
	var made struct{ ID string }
	json.Unmarshal(r.Body, &made)
	r = e.do("GET", "/api/roles", nil, nil, c)
	var out struct {
		Roles []struct {
			ID          string
			Permissions []string
		}
		Catalogue []struct{ Permission string }
	}
	if err := json.Unmarshal(r.Body, &out); err != nil {
		t.Fatal(err)
	}
	for _, p := range out.Catalogue {
		if p.Permission == string(rbac.SettingsManage) {
			t.Fatal("the catalogue offers settings.manage")
		}
	}
	if len(out.Catalogue) == 0 {
		t.Fatal("empty catalogue")
	}
	held := false
	for _, ro := range out.Roles {
		if ro.ID == made.ID {
			for _, p := range ro.Permissions {
				held = held || p == "settings.manage"
			}
		}
	}
	if !held {
		t.Fatal("the role lost settings.manage")
	}
	r = e.do("PATCH", "/api/roles/"+made.ID, map[string]any{"name": "Old2", "permissions": []string{"servers.view", "settings.manage"}}, nil, c)
	if r.Code != 200 {
		t.Fatalf("save the role: %d %s", r.Code, r.Body)
	}
}
