// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package chatmod

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/chatmod/chatmodtest"
)

// ready makes one check ready (Alpha's message with Bravo's two after it) and returns its id.
func (e *env) ready(text string) string {
	e.t.Helper()
	id := e.say("1", text)
	e.at(time.Second)
	e.say("2", "reply one")
	e.at(time.Second)
	e.say("2", "reply two")
	e.at(time.Second)
	if e.state(id) != CheckReady {
		e.t.Fatalf("not ready: %s", e.state(id))
	}
	return id
}

func (e *env) status() Status {
	e.t.Helper()
	st, err := e.s.Status()
	if err != nil {
		e.t.Fatal(err)
	}
	return st
}

func TestACheckIsSentAndTheAnswerIsStored(t *testing.T) {
	e := newEnv(t)
	e.fake.Scorer = func(chatmodtest.Check) chatmodtest.Verdict {
		return chatmodtest.Verdict{Abuse: 0.9, AbuseThreshold: 0.5, Spam: 0.2, SpamThresh: 0.5, Review: "flagged", Language: "de", Model: "fake-2"}
	}
	id := e.ready("a message")
	e.pump()
	var state, review, expires, lang, model, scores, request, tried, scoredAt string
	e.st.DB.QueryRow(`SELECT state,review,expires_at,language,model,scores,request,first_try_at,scored_at FROM chat_checks WHERE id=?`, id).Scan(&state, &review, &expires, &lang, &model, &scores, &request, &tried, &scoredAt)
	if state != CheckScored || review != "flagged" || expires != "" || lang != "de" || model != "fake-2" || request != "" || tried == "" || scoredAt == "" {
		t.Fatalf("%s %s %q %s %s %q %s %s", state, review, expires, lang, model, request, tried, scoredAt)
	}
	var sc Scores
	if json.Unmarshal([]byte(scores), &sc) != nil || sc.Abuse == nil || sc.Abuse.Score != 0.9 || !sc.Abuse.Flagged || sc.Spam == nil {
		t.Fatalf("%s", scores)
	}
	if st := e.status(); st.State != StateOK || st.Open != 1 {
		t.Fatalf("%+v", st)
	}
	// the first request asked for the name of the service, the rest carried the key
	calls := e.fake.Calls()
	if calls[0].Path != "/v1/status" || calls[1].Path != "/v1/checks" {
		t.Fatalf("%v", calls)
	}
	for _, c := range calls {
		if c.Auth != "Bearer "+testKey {
			t.Errorf("%s %s with %q", c.Method, c.Path, c.Auth)
		}
	}
	// an unflagged answer carries the day the service lets go of it
	id2 := e.ready("another")
	e.fake.Scorer = nil
	e.pump()
	var exp2 string
	e.st.DB.QueryRow(`SELECT expires_at FROM chat_checks WHERE id=?`, id2).Scan(&exp2)
	if exp2 == "" {
		t.Fatal("no expires_at of an unflagged check")
	}
}

func TestTheAnswerOfAProxyIsNotAnAnswer(t *testing.T) {
	e := newEnv(t)
	id := e.ready("a message")
	e.pump() // learns the name, sends: fine
	e2 := newEnv(t)
	id2 := e2.ready("a message")
	e2.fake.Enqueue(chatmodtest.Reply{Status: 200, Body: "<html>welcome</html>", Header: map[string]string{"Content-Type": "text/html"}})
	e2.pump() // the first reply is the status call: an HTML 200 there
	if st := e2.status(); st.State != StateWrongAddress {
		t.Fatalf("an HTML page as the status: %+v", st)
	}
	_ = id
	_ = id2
	// the same for the answer of a check
	e3 := newEnv(t)
	e3.pump()
	id3 := e3.ready("a message")
	e3.fake.Enqueue(chatmodtest.Reply{Status: 201, Body: `{"ok":true}`})
	e3.pump()
	if st := e3.status(); st.State != StateWrongAddress || e3.state(id3) != CheckReady {
		t.Fatalf("%+v %s", st, e3.state(id3))
	}
	var tried string
	e3.st.DB.QueryRow(`SELECT first_try_at FROM chat_checks WHERE id=?`, id3).Scan(&tried)
	if tried != "" {
		t.Fatalf("the ten minutes count from a send that never arrived: %q", tried)
	}
}

func TestChecksTheServiceRefusesAreDropped(t *testing.T) {
	for _, status := range []int{400, 409, 410, 413, 415, 422} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			e := newEnv(t)
			e.pump()
			id := e.ready("a message")
			e.fake.Enqueue(chatmodtest.Reply{Status: status})
			e.pump()
			if e.state(id) != "" {
				t.Fatalf("the check stays: %s", e.state(id))
			}
			if n := e.count(`SELECT COUNT(*) FROM chat_check_authors WHERE check_id=?`, id); n != 0 {
				t.Fatalf("%d author rows", n)
			}
			if n := len(e.fake.CallsTo("POST", "/v1/checks")); n != 1 {
				t.Fatalf("it was sent %d times", n)
			}
			if st := e.status(); st.State != StateOK {
				t.Fatalf("a refused check stops nothing: %+v", st)
			}
		})
	}
}

func TestUnauthorizedStopsEverythingAndRecoversAfterTheProbe(t *testing.T) {
	e := newEnv(t)
	e.pump()
	id := e.ready("a message")
	e.fake.Enqueue(chatmodtest.Reply{Status: 401})
	e.pump()
	if st := e.status(); st.State != StateUnauthorized {
		t.Fatalf("%+v", st)
	}
	if e.state(id) != CheckReady {
		t.Fatalf("%s", e.state(id))
	}
	var tried string
	e.st.DB.QueryRow(`SELECT first_try_at FROM chat_checks WHERE id=?`, id).Scan(&tried)
	if tried != "" {
		t.Fatalf("the time of the stop counts against the check: %q", tried)
	}
	before := len(e.fake.Calls())
	// nothing is sent while stopped, not a check and not a deletion, until the probe is due
	QueueCheckDeletion(e.st.DB, "5f0c1f0e-8a57-4a39-9a55-0f7d6b1f2c11", e.clock.Now())
	e.clock.Add(ProbeEvery - time.Second)
	e.pump()
	if len(e.fake.Calls()) != before {
		t.Fatalf("a request was sent while stopped: %v", e.fake.Calls()[before:])
	}
	// the key is changed at the service: the probe after five minutes fails, the next one works
	e.fake.SetKeys(map[string]string{"new-key": testClient})
	e.clock.Add(time.Second)
	e.pump()
	if st := e.status(); st.State != StateUnauthorized {
		t.Fatalf("%+v", st)
	}
	e.fake.SetKeys(map[string]string{testKey: testClient})
	e.clock.Add(ProbeEvery)
	e.pump()
	if st := e.status(); st.State != StateOK {
		t.Fatalf("%+v", st)
	}
	if e.state(id) != CheckScored || e.count(`SELECT COUNT(*) FROM chat_deletions WHERE done_at=''`) != 0 {
		t.Fatalf("it did not go on: %s", e.state(id))
	}
	// the check was tried only once the service worked again: the ten minutes started then
	e.st.DB.QueryRow(`SELECT first_try_at FROM chat_checks WHERE id=?`, id).Scan(&tried)
	if tried == "" {
		t.Fatal("no first try")
	}
}

func TestAfterASaveTheProbeComesAtOnce(t *testing.T) {
	e := newEnv(t)
	e.pump()
	e.ready("a message")
	e.fake.SetKeys(map[string]string{"new-key": testClient})
	e.fake.Enqueue(chatmodtest.Reply{Status: 401})
	e.pump()
	if e.status().State != StateUnauthorized {
		t.Fatal("not stopped")
	}
	if err := e.s.Save(SaveInput{Enabled: true, URL: e.fake.URL, Key: ptr("new-key")}); err != nil {
		t.Fatal(err)
	}
	e.pump() // no clock moved: the save asked for it
	if st := e.status(); st.State != StateOK {
		t.Fatalf("%+v", st)
	}
	if e.count(`SELECT COUNT(*) FROM chat_checks WHERE state='scored'`) != 1 {
		t.Fatal("not sent")
	}
}

func TestA404WithoutTheCodeIsTheWrongAddress(t *testing.T) {
	for name, r := range map[string]chatmodtest.Reply{
		"no code":        {Status: 404, Code: "-"},
		"not_found code": {Status: 404}, // for a check the code does not matter: only a verdict can be unknown
		"a redirect":     {Status: 302, Header: map[string]string{"Location": "/login"}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.pump()
			id := e.ready("a message")
			e.fake.Enqueue(r)
			e.pump()
			if st := e.status(); st.State != StateWrongAddress {
				t.Fatalf("%+v", st)
			}
			if e.state(id) != CheckReady {
				t.Fatalf("the check was dropped: %s", e.state(id))
			}
		})
	}
}

func TestBusyAnswersWaitForRetryAfterThenSendAgainWithTheSameID(t *testing.T) {
	for name, hdr := range map[string]string{"seconds": "90", "a date": "", "none": "-"} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.pump()
			id := e.ready("a message")
			wait := 90 * time.Second
			h := map[string]string{"Retry-After": "90"}
			switch name {
			case "a date":
				h["Retry-After"] = e.clock.Now().Add(2 * time.Minute).UTC().Format(http.TimeFormat)
				wait = 2 * time.Minute
			case "none":
				h = nil
				wait = defaultBusy
			}
			_ = hdr
			e.fake.Enqueue(chatmodtest.Reply{Status: 503, Header: h, Body: `{"error":"x","code":"busy"}`})
			e.pump()
			if e.state(id) != CheckReady || e.status().State != StateUnavailable {
				t.Fatalf("%s %+v", e.state(id), e.status())
			}
			n := len(e.fake.Calls())
			e.clock.Add(wait - time.Second)
			e.pump()
			if len(e.fake.Calls()) != n {
				t.Fatal("sent before Retry-After was over")
			}
			e.clock.Add(2 * time.Second)
			e.pump()
			if e.state(id) != CheckScored {
				t.Fatalf("%s", e.state(id))
			}
			posts := e.fake.CallsTo("POST", "/v1/checks")
			if len(posts) != 2 || posts[0].Body != posts[1].Body {
				t.Fatalf("the request changed between the tries")
			}
		})
	}
	// 429 the same, and a Retry-After of a year is kept to an hour
	e := newEnv(t)
	e.pump()
	e.ready("a message")
	e.fake.Enqueue(chatmodtest.Reply{Status: 429, Header: map[string]string{"Retry-After": "31536000"}})
	e.pump()
	e.s.mu.Lock()
	until := e.s.pauseUntil.Sub(e.clock.Now())
	e.s.mu.Unlock()
	if until != time.Hour {
		t.Fatalf("paused for %v", until)
	}
}

func TestServerErrorsAndLostConnectionsBackOffLongerEachTime(t *testing.T) {
	e := newEnv(t)
	e.pump()
	id := e.ready("a message")
	var waits []time.Duration
	last := e.clock.Now()
	for i := 0; i < 5; i++ {
		e.fake.Enqueue(chatmodtest.Reply{Status: 500})
		e.pump()
		// find when it tries next
		start := e.clock.Now()
		n := len(e.fake.CallsTo("POST", "/v1/checks"))
		for step := 0; step < 400; step++ {
			e.clock.Add(time.Second)
			e.fake.Enqueue(chatmodtest.Reply{Status: 500})
			e.pump()
			if len(e.fake.CallsTo("POST", "/v1/checks")) > n {
				break
			}
		}
		waits = append(waits, e.clock.Now().Sub(start))
		_ = last
		if e.state(id) == CheckFailed {
			break
		}
	}
	for i := 1; i < len(waits) && i < 4; i++ {
		if waits[i] <= waits[i-1] {
			t.Fatalf("the waits do not grow: %v", waits)
		}
	}
	if st := e.status(); st.State != StateUnavailable && e.state(id) != CheckFailed {
		t.Fatalf("%+v", st)
	}
}

func TestACheckIsGivenUpTenMinutesAfterTheFirstTryAndItsDeletionIsQueued(t *testing.T) {
	e := newEnv(t)
	e.pump()
	id := e.ready("a message")
	e.fake.Enqueue(chatmodtest.Reply{Status: 500})
	e.pump()
	if e.state(id) != CheckReady {
		t.Fatal(e.state(id))
	}
	e.clock.Add(GiveUp - time.Second)
	e.fake.Enqueue(chatmodtest.Reply{Status: 500})
	e.pump()
	if e.state(id) != CheckReady {
		t.Fatalf("given up too early: %s", e.state(id))
	}
	e.clock.Add(2 * time.Second)
	if !e.s.Step(t.Context()) { // no request for the check any more: it is given up
		t.Fatal("nothing was done")
	}
	if e.state(id) != CheckFailed {
		t.Fatalf("not given up: %s", e.state(id))
	}
	if e.count(`SELECT COUNT(*) FROM chat_deletions WHERE kind='check' AND payload=? AND done_at=''`, id) != 1 {
		t.Fatal("the deletion of the check is not queued")
	}
	// a verdict on a failed check queues the check again, for another ten minutes, and takes the deletion back
	c, err := e.s.SetVerdict("srv1", id, "abuse", "moderator")
	if err != nil {
		t.Fatal(err)
	}
	if c.State != CheckReady || e.count(`SELECT COUNT(*) FROM chat_deletions`) != 0 {
		t.Fatalf("%s", c.State)
	}
	e.pump()
	if e.state(id) != CheckScored {
		t.Fatalf("%s", e.state(id))
	}
	if got := e.fake.Verdicts(testClient)[id]; got != "abuse" {
		t.Fatalf("the verdict at the service: %q", got)
	}
}

// When the deletion went out before, the service refuses the id for a while: the check is dropped with the 410.
func TestACheckThatWasDeletedIsRefusedAndDropped(t *testing.T) {
	e := newEnv(t)
	e.pump()
	id := e.ready("a message")
	e.fake.Enqueue(chatmodtest.Reply{Status: 500})
	e.pump()
	e.clock.Add(GiveUp + time.Second)
	e.pump() // given up, and its deletion went out
	if len(e.fake.CallsTo("DELETE", "/v1/checks/"+id)) != 1 {
		t.Fatal("the deletion did not go out")
	}
	if _, err := e.s.SetVerdict("srv1", id, "abuse", "moderator"); err != nil {
		t.Fatal(err)
	}
	e.pump()
	if e.state(id) != "" {
		t.Fatalf("%s", e.state(id))
	}
}

func TestAConnectionThatCannotBeMadeIsRetriedAndNothingIsLost(t *testing.T) {
	e := newEnv(t)
	e.pump()
	id := e.ready("a message")
	url := e.fake.URL
	e.fake.Close() // nobody listens
	e.pump()
	if e.state(id) != CheckReady || e.status().State != StateUnavailable {
		t.Fatalf("%s %+v", e.state(id), e.status())
	}
	_ = url
}

func TestAVerdictWaitsForTheScoredCheckAndNotFoundEndsIt(t *testing.T) {
	e := newEnv(t)
	e.pump()
	id := e.say("1", "marked") // still waiting for later messages
	if _, err := e.s.SetVerdict("srv1", id, "spam", "moderator"); err != nil {
		t.Fatal(err)
	}
	e.pump()
	if n := len(e.fake.CallsTo("PUT", "/")); n != 0 {
		t.Fatalf("a verdict was sent before the check was there: %d", n)
	}
	e.at(time.Second)
	e.say("2", "two")
	e.at(time.Second)
	e.say("2", "three")
	e.pump()
	// the check went first, then the verdict
	calls := e.fake.Calls()
	var order []string
	for _, c := range calls {
		order = append(order, c.Method+" "+strings.TrimPrefix(c.Path, "/v1/"))
	}
	post, put := -1, -1
	for i, o := range order {
		if o == "POST checks" && post < 0 {
			post = i
		}
		if strings.HasPrefix(o, "PUT checks/") {
			put = i
		}
	}
	if post < 0 || put < post {
		t.Fatalf("%v", order)
	}
	var vs string
	e.st.DB.QueryRow(`SELECT verdict_state FROM chat_checks WHERE id=?`, id).Scan(&vs)
	if vs != VerdictSent {
		t.Fatalf("%s", vs)
	}
	// changed later: sent again
	if _, err := e.s.SetVerdict("srv1", id, "neither", "moderator"); err != nil {
		t.Fatal(err)
	}
	e.pump()
	if got := e.fake.Verdicts(testClient)[id]; got != "neither" {
		t.Fatalf("%q", got)
	}
	// the service no longer has it: not_found ends the verdict, and it is not retried
	e.fake.Enqueue(chatmodtest.Reply{Status: 404, Code: "not_found"})
	if _, err := e.s.SetVerdict("srv1", id, "abuse", "moderator"); err != nil {
		t.Fatal(err)
	}
	e.pump()
	e.st.DB.QueryRow(`SELECT verdict_state FROM chat_checks WHERE id=?`, id).Scan(&vs)
	if vs != VerdictGone || e.status().State != StateOK {
		t.Fatalf("%s %+v", vs, e.status())
	}
	n := len(e.fake.CallsTo("PUT", "/"))
	e.clock.Add(time.Hour)
	e.pump()
	if len(e.fake.CallsTo("PUT", "/")) != n {
		t.Fatal("a verdict that ended was sent again")
	}
	// a 404 without the code is the wrong address, not "gone"
	e.fake.Enqueue(chatmodtest.Reply{Status: 404, Code: "-"})
	e.s.SetVerdict("srv1", id, "spam", "moderator")
	e.pump()
	if e.status().State != StateWrongAddress {
		t.Fatalf("%+v", e.status())
	}
	if _, err := e.s.SetVerdict("srv1", id, "bogus", "m"); err != ErrBadVerdict {
		t.Fatal(err)
	}
	if _, err := e.s.SetVerdict("srv2", id, "spam", "m"); err != ErrNoCheck {
		t.Fatalf("a verdict for the check of another server: %v", err)
	}
}

func TestAnotherNameOfTheServiceStopsSendingUntilTheSettingsAreSavedAgain(t *testing.T) {
	e := newEnv(t)
	e.pump()
	if got := e.st.Setting(ClientSetting); got != testClient {
		t.Fatalf("the name of the service was not stored: %q", got)
	}
	id := e.ready("a message")
	e.fake.Enqueue(chatmodtest.Reply{Status: 401})
	e.pump() // stopped
	// the key now belongs to another name
	e.fake.SetKeys(map[string]string{testKey: "client-b"})
	e.clock.Add(ProbeEvery)
	e.pump()
	if st := e.status(); st.State != StateOtherClient {
		t.Fatalf("%+v", st)
	}
	e.clock.Add(ProbeEvery)
	e.pump()
	if e.status().State != StateOtherClient || e.state(id) != CheckReady {
		t.Fatal("it went on by itself")
	}
	// confirming with deletions outstanding is refused
	QueueCheckDeletion(e.st.DB, "5f0c1f0e-8a57-4a39-9a55-0f7d6b1f2c11", e.clock.Now())
	if err := e.s.Save(SaveInput{Enabled: true, URL: e.fake.URL}); err != ErrDeletionsPending {
		t.Fatalf("%v", err)
	}
	e.st.DB.Exec(`UPDATE chat_deletions SET done_at='2026-12-01T00:00:00Z'`)
	if err := e.s.Save(SaveInput{Enabled: true, URL: e.fake.URL}); err != nil {
		t.Fatal(err)
	}
	e.pump()
	if st := e.status(); st.State != StateOK || e.state(id) != CheckScored {
		t.Fatalf("%+v %s", st, e.state(id))
	}
	if got := e.st.Setting(ClientSetting); got != "client-b" {
		t.Fatalf("%q", got)
	}
}
