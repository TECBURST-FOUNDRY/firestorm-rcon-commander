// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package chatmod

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/chatmod/chatmodtest"
)

func TestURLRules(t *testing.T) {
	good := map[string]string{
		"https://mod.example.org":           "https://mod.example.org",
		"https://mod.example.org/":          "https://mod.example.org",
		"https://Mod.Example.org:8443/api/": "https://mod.example.org:8443/api",
		"http://127.0.0.1:9100":             "http://127.0.0.1:9100",
		"http://localhost:1":                "http://localhost:1",
		"http://[::1]:9000/x":               "http://[::1]:9000/x",
		"http://127.1.2.3":                  "http://127.1.2.3",
		" https://mod.example.org  ":        "https://mod.example.org",
	}
	for in, want := range good {
		u, err := ParseURL(in)
		if err != nil || u.String() != want {
			t.Errorf("%q: %v %v", in, u, err)
		}
	}
	for _, in := range []string{
		"", "mod.example.org", "ftp://mod.example.org", "http://mod.example.org", "http://10.0.0.5:80", "http://192.168.1.1",
		"https://user@mod.example.org", "https://user:pw@mod.example.org", "https://mod.example.org?x=1", "https://mod.example.org/?",
		"https://mod.example.org#frag", "https://mod.example.org/a#", "https://", "https:///x", "//mod.example.org", "https://mod example.org",
		"http://localhost.evil.example", "http://evil.localhost", "http://a.b.localhost:8080", "javascript:alert(1)", "https:mod.example.org", "https://mod.example.org\\@evil",
	} {
		if u, err := ParseURL(in); !errors.Is(err, ErrURL) {
			t.Errorf("%q was accepted as %v", in, u)
		}
	}
}

func TestOriginsAreCompared(t *testing.T) {
	a, _ := ParseURL("https://Mod.example.org")
	b, _ := ParseURL("https://mod.example.org:443/path")
	c, _ := ParseURL("https://mod.example.org:444")
	d, _ := ParseURL("http://127.0.0.1")
	e, _ := ParseURL("http://127.0.0.1:80")
	if Origin(a) != Origin(b) || Origin(a) == Origin(c) || Origin(d) != Origin(e) {
		t.Fatalf("%s %s %s %s %s", Origin(a), Origin(b), Origin(c), Origin(d), Origin(e))
	}
}

func TestTheKeyIsSealedAndNotReadable(t *testing.T) {
	e := newEnv(t)
	enc := e.st.Setting(KeySetting)
	if enc == "" || strings.Contains(enc, testKey) {
		t.Fatalf("the stored key: %q", enc)
	}
	for _, k := range []string{SettingKey, KeySetting, ClientSetting} {
		if strings.Contains(e.st.Setting(k), testKey) {
			t.Errorf("%s holds the key", k)
		}
	}
	// bound to its own row: it opens with its own aad and with no other
	if got, err := e.s.box.Open(enc, KeyAAD); err != nil || got != testKey {
		t.Fatalf("%q %v", got, err)
	}
	if _, err := e.s.box.Open(enc, "provider:x:client_secret"); err == nil {
		t.Fatal("the sealed key opens under another purpose")
	}
	// the service reads it back after a restart
	s2, err := New(Options{DB: e.st, Box: e.s.box, Keyer: e.keyer, Clock: e.clock.Now})
	if err != nil {
		t.Fatal(err)
	}
	if st, keySet := s2.Settings(); !st.Enabled || !keySet || s2.cfg.key != testKey {
		t.Fatalf("%+v %v", st, keySet)
	}
	if !s2.Enabled() {
		t.Fatal("not enabled after the restart")
	}
}

func TestAKeyThatCannotBeOpenedStopsTheSenderAndSaysSo(t *testing.T) {
	e := newEnv(t)
	other, _ := newBareEnv2(t)
	s2, err := New(Options{DB: e.st, Box: other, Keyer: e.keyer, Clock: e.clock.Now})
	if err != nil {
		t.Fatal(err)
	}
	st, err := s2.Status()
	if err != nil || st.State != StateKeyUnreadable || !st.KeySet {
		t.Fatalf("%+v %v", st, err)
	}
	if s2.Step(t.Context()) {
		t.Fatal("it sent although the key does not open")
	}
}

func TestANewAddressNeedsTheKeyInTheSameRequest(t *testing.T) {
	e := newEnv(t)
	other := chatmodtest.New(map[string]string{"other-key": "client-b"})
	defer other.Close()
	// same origin, other path: fine without a key
	if err := e.s.Save(SaveInput{Enabled: true, URL: e.fake.URL + "/prefix"}); err != nil {
		t.Fatal(err)
	}
	// another origin without the key: refused, nothing changes
	err := e.s.Save(SaveInput{Enabled: true, URL: other.URL})
	if !errors.Is(err, ErrKeyNeeded) {
		t.Fatalf("%v", err)
	}
	if st, _ := e.s.Settings(); st.URL != e.fake.URL+"/prefix" {
		t.Fatalf("changed: %s", st.URL)
	}
	// an empty key does not count as one
	if err := e.s.Save(SaveInput{Enabled: true, URL: other.URL, Key: ptr(" ")}); !errors.Is(err, ErrKeyNeeded) && !errors.Is(err, ErrIncomplete) {
		t.Fatalf("%v", err)
	}
	if err := e.s.Save(SaveInput{Enabled: true, URL: other.URL, Key: ptr("other-key")}); err != nil {
		t.Fatal(err)
	}
	if st, _ := e.s.Settings(); st.URL != other.URL {
		t.Fatal("not changed")
	}
	// a bad address is refused first
	if err := e.s.Save(SaveInput{Enabled: true, URL: "http://example.org", Key: ptr("k")}); !errors.Is(err, ErrURL) {
		t.Fatalf("%v", err)
	}
	// it cannot be switched on without both
	if err := e.s.Save(SaveInput{Enabled: true, URL: ""}); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("%v", err)
	}
}

func TestAddressAndKeyStayWhileDeletionsAreOutstanding(t *testing.T) {
	e := newEnv(t)
	other := chatmodtest.New(map[string]string{"other-key": "client-b"})
	defer other.Close()
	if err := QueueAuthorDeletion(e.st.DB, []string{"k_" + strings.Repeat("a", 32)}, e.clock.Now()); err != nil {
		t.Fatal(err)
	}
	for name, in := range map[string]SaveInput{
		"a new origin": {Enabled: true, URL: other.URL, Key: ptr("other-key")},
		"no address":   {Enabled: false, URL: ""},
		"no key":       {Enabled: false, URL: e.fake.URL, Key: ptr("")},
	} {
		if err := e.s.Save(in); !errors.Is(err, ErrDeletionsPending) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if st, _ := e.s.Settings(); st.URL != e.fake.URL || !st.Enabled {
		t.Fatalf("changed: %+v", st)
	}
	// switching off and a new key for the same service are fine
	if err := e.s.Save(SaveInput{Enabled: false, URL: e.fake.URL}); err != nil {
		t.Fatal(err)
	}
	if err := e.s.Save(SaveInput{Enabled: true, URL: e.fake.URL, Key: ptr(testKey)}); err != nil {
		t.Fatal(err)
	}
	// a deletion that was refused is outstanding too: the person is still stored
	e.st.DB.Exec(`UPDATE chat_deletions SET refused='{"status":422}'`)
	if err := e.s.Save(SaveInput{Enabled: false, URL: ""}); !errors.Is(err, ErrDeletionsPending) {
		t.Fatalf("%v", err)
	}
	// once it is done, they can be changed
	e.st.DB.Exec(`UPDATE chat_deletions SET done_at='2026-12-01T00:00:00Z'`)
	if err := e.s.Save(SaveInput{Enabled: true, URL: other.URL, Key: ptr("other-key")}); err != nil {
		t.Fatal(err)
	}
}

// A stored key never goes to another origin: not by a new address without a key, and not by a redirect.
func TestTheKeyNeverGoesToAnotherOriginAndNoRedirectIsFollowed(t *testing.T) {
	var elsewhere atomic.Int32
	var leaked atomic.Value
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		elsewhere.Add(1)
		leaked.Store(r.Header.Get("Authorization"))
		w.WriteHeader(204)
	}))
	defer target.Close()
	e := newEnv(t)
	for _, status := range []int{301, 302, 307, 308} {
		e.fake.Enqueue(chatmodtest.Reply{Status: status, Header: map[string]string{"Location": target.URL + "/v1/status"}})
	}
	for i := 0; i < 4; i++ {
		e.s.mu.Lock()
		e.s.stopped, e.s.nextProbe = "", e.clock.Now()
		e.s.cfg.client = ""
		e.s.mu.Unlock()
		e.pump()
		e.clock.Add(ProbeEvery)
	}
	if elsewhere.Load() != 0 {
		t.Fatalf("a redirect was followed, the other host got %v", leaked.Load())
	}
	st, _ := e.s.Status()
	if st.State != StateWrongAddress {
		t.Fatalf("state %s", st.State)
	}
	// the Test button with another address and no key is refused: the stored key stays here
	if _, _, err := e.s.Probe(target.URL, ""); !errors.Is(err, ErrKeyNeeded) {
		t.Fatalf("%v", err)
	}
	if elsewhere.Load() != 0 {
		t.Fatal("the stored key was sent to a new address")
	}
	// a key that is typed goes where the person typed it
	if _, _, err := e.s.Probe(target.URL, "typed-key"); err == nil || elsewhere.Load() != 1 || leaked.Load() != "Bearer typed-key" {
		t.Fatalf("%v %d %v", err, elsewhere.Load(), leaked.Load())
	}
	_ = time.Now
}
