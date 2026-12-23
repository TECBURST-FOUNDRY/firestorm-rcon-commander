// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package chatmod

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/chatmod/chatmodtest"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/secretbox"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// queueDeletion queues the deletion of Alpha's author keys, as erasing a person does.
func (e *env) queueDeletion() {
	e.t.Helper()
	if err := QueueAuthorDeletion(e.st.DB, e.keyer.AuthorKeys("uuid-alpha", "", "0x0110000100000001"), e.clock.Now()); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) deletionsDone() int {
	return e.count(`SELECT COUNT(*) FROM chat_deletions WHERE done_at<>''`)
}

// A new key at the same address belongs to a name the checks may not belong to: until the service has said its name again
// nothing but that question goes out, and a deletion is never marked done at a service that never held the person.
func TestANewKeyAtTheSameAddressIsComparedWithTheNameBeforeAnythingIsSent(t *testing.T) {
	e := newEnv(t)
	e.pump()
	e.ready("hello there")
	e.pump()
	e.queueDeletion()
	e.fake.SetKeys(map[string]string{testKey: testClient, "key-two": "client-b"})
	if err := e.s.Save(SaveInput{Enabled: true, URL: e.fake.URL, Key: ptr("key-two")}); err != nil {
		t.Fatal(err)
	}
	e.pump()
	if st := e.status(); st.State != StateOtherClient {
		t.Fatalf("state %s", st.State)
	}
	if n := len(e.fake.CallsTo("POST", "/v1/authors/delete")); n != 0 || e.deletionsDone() != 0 {
		t.Fatalf("the deletion went to the other name: %d requests, %d done", n, e.deletionsDone())
	}
	// the right key again: the name matches, and the deletion goes out
	if err := e.s.Save(SaveInput{Enabled: true, URL: e.fake.URL, Key: ptr(testKey)}); err != nil {
		t.Fatal(err)
	}
	e.pump()
	if st := e.status(); st.State != StateOK || e.deletionsDone() != 1 {
		t.Fatalf("state %s, %d deletions done", st.State, e.deletionsDone())
	}
}

// A restart keeps the name stored at the first success; it is asked again before anything is sent.
func TestARestartAsksForTheNameBeforeAnythingIsSent(t *testing.T) {
	e := newEnv(t)
	e.pump()
	e.fake.SetKeys(map[string]string{testKey: "client-b"}) // the key was issued again under another name
	box, _ := secretbox.NewFromKey(bytes.Repeat([]byte{9}, 32))
	s2, err := New(Options{DB: e.st, Box: box, Keyer: e.keyer, Clock: e.clock.Now})
	if err != nil {
		t.Fatal(err)
	}
	e.queueDeletion()
	for i := 0; i < 20 && s2.Step(t.Context()); i++ {
	}
	st, _ := s2.Status()
	if st.State != StateOtherClient || e.deletionsDone() != 0 || len(e.fake.CallsTo("POST", "/v1/authors/delete")) != 0 {
		t.Fatalf("state %s, %d deletions done", st.State, e.deletionsDone())
	}
	// the same name again: it goes on
	e.fake.SetKeys(map[string]string{testKey: testClient})
	s3, err := New(Options{DB: e.st, Box: box, Keyer: e.keyer, Clock: e.clock.Now})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20 && s3.Step(t.Context()); i++ {
	}
	if e.deletionsDone() != 1 {
		t.Fatalf("%d deletions done", e.deletionsDone())
	}
}

// Switching on or off does not change where the key goes, so it does not ask for the name again.
func TestSwitchingOffAndOnKeepsTheVerifiedName(t *testing.T) {
	e := newEnv(t)
	e.pump()
	calls := len(e.fake.CallsTo("GET", "/v1/status"))
	if err := e.s.Save(SaveInput{Enabled: false, URL: e.fake.URL}); err != nil {
		t.Fatal(err)
	}
	if err := e.s.Save(SaveInput{Enabled: true, URL: e.fake.URL}); err != nil {
		t.Fatal(err)
	}
	e.pump()
	if n := len(e.fake.CallsTo("GET", "/v1/status")); n != calls {
		t.Fatalf("the name was asked again: %d requests", n-calls)
	}
}

// While the service does not answer, the question for its name is not asked in a loop: every kind of failure makes the
// next try wait longer.
func TestTheQuestionForTheNameWaitsLongerEachTime(t *testing.T) {
	waits := func(t *testing.T, e *env, rounds int) []time.Duration {
		t.Helper()
		var out []time.Duration
		for i := 0; i < rounds; i++ {
			if !e.s.Step(context.Background()) {
				t.Fatal("it did not ask when it was due")
			}
			if e.s.Step(context.Background()) {
				t.Fatal("it asked again at once: a busy loop")
			}
			// the clock moves to the end of the wait
			d := time.Duration(0)
			e.s.mu.Lock()
			if b := e.s.backoff[statusKey]; b != nil {
				d = b.next.Sub(e.clock.Now())
			}
			e.s.mu.Unlock()
			out = append(out, d)
			e.clock.Add(d)
		}
		return out
	}
	grows := func(t *testing.T, w []time.Duration) {
		t.Helper()
		for i := 1; i < len(w); i++ {
			if w[i] <= w[i-1] {
				t.Fatalf("the waits do not grow: %v", w)
			}
		}
	}
	t.Run("nobody answers", func(t *testing.T) {
		e := newBareEnv(t)
		ln, _ := net.Listen("tcp", "127.0.0.1:0")
		addr := "http://" + ln.Addr().String()
		ln.Close()
		if err := e.s.Save(SaveInput{Enabled: true, URL: addr, Key: ptr(testKey)}); err != nil {
			t.Fatal(err)
		}
		grows(t, waits(t, e, 3))
	})
	t.Run("the service is in trouble", func(t *testing.T) {
		e := newEnv(t)
		e.fake.Enqueue(chatmodtest.Reply{Status: 500}, chatmodtest.Reply{Status: 500}, chatmodtest.Reply{Status: 500})
		grows(t, waits(t, e, 3))
	})
	t.Run("the name cannot be stored", func(t *testing.T) {
		e := newEnv(t)
		storetest.Fail(t, e.st, func(q string) bool { return strings.HasPrefix(q, "INSERT INTO settings") })
		grows(t, waits(t, e, 3))
	})
}

// A service is used once a check was sent to it, and that is never forgotten: after the address and the key were cleared an
// erasure still queues its deletion, which waits until an address is set again.
func TestAServiceThatWasUsedStaysConfiguredAfterTheAddressAndKeyWereCleared(t *testing.T) {
	e := newEnv(t)
	e.pump()
	e.ready("hello there")
	e.pump()
	if err := e.s.Save(SaveInput{Enabled: false, URL: "", Key: ptr("")}); err != nil {
		t.Fatal(err)
	}
	if !e.s.Configured() {
		t.Fatal("a service that holds checks counts as never set up")
	}
	e.queueDeletion()
	e.pump()
	if e.deletionsDone() != 0 || len(e.fake.CallsTo("POST", "/v1/authors/delete")) != 0 {
		t.Fatal("a deletion went out without an address")
	}
	// another service is not the one that holds the person: refused while the deletion waits, and the key is not needed to say so
	other := chatmodtest.New(map[string]string{"other-key": "client-z"})
	defer other.Close()
	if err := e.s.Save(SaveInput{Enabled: true, URL: other.URL, Key: ptr("other-key")}); !errors.Is(err, ErrDeletionsPending) {
		t.Fatalf("%v", err)
	}
	// the same service again: the deletion goes out
	if err := e.s.Save(SaveInput{Enabled: true, URL: e.fake.URL, Key: ptr(testKey)}); err != nil {
		t.Fatal(err)
	}
	e.pump()
	if e.deletionsDone() != 1 {
		t.Fatalf("%d deletions done", e.deletionsDone())
	}
}

// A service nothing was ever sent to is not remembered once it is cleared.
func TestAServiceNothingWasSentToIsForgottenWhenCleared(t *testing.T) {
	e := newBareEnv(t)
	if e.s.Configured() {
		t.Fatal("configured from the start")
	}
	if err := e.s.Save(SaveInput{Enabled: false, URL: e.fake.URL, Key: ptr(testKey)}); err != nil {
		t.Fatal(err)
	}
	if err := e.s.Save(SaveInput{Enabled: false, URL: "", Key: ptr("")}); err != nil {
		t.Fatal(err)
	}
	if e.s.Configured() {
		t.Fatal("a service nothing was sent to counts as set up")
	}
	// nothing was sent, so another service may be chosen at will, with a deletion waiting
	other := chatmodtest.New(map[string]string{"other-key": "client-z"})
	defer other.Close()
	e.queueDeletion()
	if err := e.s.Save(SaveInput{Enabled: true, URL: other.URL, Key: ptr("other-key")}); err != nil {
		t.Fatalf("%v", err)
	}
}

// The address moves to another service only when the operator says so while the old one holds checks or reviewed messages.
func TestMovingToAnotherServiceNeedsConfirmationWhileTheOldOneHoldsSomething(t *testing.T) {
	e := newEnv(t)
	e.pump()
	other := chatmodtest.New(map[string]string{"other-key": "client-z"})
	defer other.Close()
	// nothing held yet: free
	e2 := newEnv(t)
	e2.pump()
	if err := e2.s.Save(SaveInput{Enabled: true, URL: other.URL, Key: ptr("other-key")}); err != nil {
		t.Fatalf("a move while nothing is held: %v", err)
	}

	id := e.ready("hello there")
	e.pump()
	if e.state(id) != CheckScored {
		t.Fatal(e.state(id))
	}
	err := e.s.Save(SaveInput{Enabled: true, URL: other.URL, Key: ptr("other-key")})
	if !errors.Is(err, ErrServiceInUse) {
		t.Fatalf("%v", err)
	}
	if s, _ := e.s.Settings(); s.URL != e.fake.URL {
		t.Fatalf("a refused save changed the address: %s", s.URL)
	}
	if err := e.s.Save(SaveInput{Enabled: true, URL: other.URL, Key: ptr("other-key"), NewService: true}); err != nil {
		t.Fatal(err)
	}
	e.pump()
	if st := e.status(); st.State != StateOK {
		t.Fatalf("state %s", st.State)
	}
}

// Reviewed messages stay at the service for good, after the local rows are long gone.
func TestReviewedMessagesKeepTheServiceInUseWhenTheLocalRowsAreGone(t *testing.T) {
	e := newEnv(t)
	e.pump()
	id := e.ready("hello there")
	e.pump()
	if _, err := e.s.SetVerdict("srv1", id, "neither", "someone"); err != nil {
		t.Fatal(err)
	}
	e.pump()
	if e.count(`SELECT COUNT(*) FROM chat_checks WHERE verdict_state=?`, VerdictSent) != 1 {
		t.Fatal("the verdict was not delivered")
	}
	e.st.DB.Exec(`DELETE FROM chat_check_authors`)
	e.st.DB.Exec(`DELETE FROM chat_checks`)
	other := chatmodtest.New(map[string]string{"other-key": "client-z"})
	defer other.Close()
	if err := e.s.Save(SaveInput{Enabled: true, URL: other.URL, Key: ptr("other-key")}); !errors.Is(err, ErrServiceInUse) {
		t.Fatalf("%v", err)
	}
	if err := e.s.Save(SaveInput{Enabled: true, URL: other.URL, Key: ptr("other-key"), NewService: true}); err != nil {
		t.Fatal(err)
	}
	// the new service holds nothing of it: moving on needs no confirmation again
	third := chatmodtest.New(map[string]string{"third": "client-y"})
	defer third.Close()
	if err := e.s.Save(SaveInput{Enabled: true, URL: third.URL, Key: ptr("third")}); err != nil {
		t.Fatalf("%v", err)
	}
}

// A request that is on its way to the old host when the settings are saved is cancelled, and what the old host answers
// later never lands in the new settings.
func TestWhatTheOldHostAnswersNeverLandsInTheNewSettings(t *testing.T) {
	e := newEnv(t)
	e.pump()
	id := e.ready("hello there")
	entered, release := make(chan struct{}), make(chan struct{})
	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/checks" {
			close(entered)
			<-release
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"client":"` + testClient + `","context_ready":true}`))
	}))
	defer old.Close()
	defer close(release)
	if err := e.s.Save(SaveInput{Enabled: true, URL: old.URL, Key: ptr(testKey), NewService: true}); err != nil {
		t.Fatal(err)
	}
	stepped := make(chan struct{})
	go func() {
		defer close(stepped)
		for e.s.Step(context.Background()) {
			select {
			case <-entered:
				return
			default:
			}
		}
	}()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the check never reached the old host")
	}
	saved := make(chan error, 1)
	go func() {
		saved <- e.s.Save(SaveInput{Enabled: true, URL: e.fake.URL, Key: ptr(testKey), NewService: true})
	}()
	select {
	case err := <-saved:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the save waits for the request of the old host")
	}
	<-stepped
	if st := e.status(); st.State == StateUnauthorized {
		t.Fatalf("the answer of the old host stopped the new service: %s", st.State)
	}
	e.pump()
	if st := e.status(); st.State != StateOK || e.state(id) != CheckScored {
		t.Fatalf("state %s, check %s", st.State, e.state(id))
	}
}
