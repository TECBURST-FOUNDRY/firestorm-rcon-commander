// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

// sseConn is an open SSE request; lines receives every line, closed when the
// stream ends.
type sseConn struct {
	lines chan string
	close func()
}

func openSSE(t *testing.T, e *testEnv, path, cookie string, hdr map[string]string) *sseConn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	req, _ := http.NewRequestWithContext(ctx, "GET", e.ts.URL+path, nil)
	req.AddCookie(&http.Cookie{Name: CookieName, Value: cookie})
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	r, err := http.DefaultClient.Do(req)
	if err != nil || r.StatusCode != 200 {
		cancel()
		t.Fatalf("open %s: %v", path, err)
	}
	c := &sseConn{lines: make(chan string, 1000), close: func() { cancel(); r.Body.Close() }}
	t.Cleanup(c.close)
	go func() {
		sc := bufio.NewScanner(r.Body)
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		for sc.Scan() {
			c.lines <- sc.Text()
		}
		close(c.lines)
	}()
	return c
}

// waitFor reads lines until one contains needle; false when the stream ends
// or d passes first.
func (c *sseConn) waitFor(needle string, d time.Duration) bool {
	_, ok := c.find(needle, d)
	return ok
}

// find is waitFor that returns the line.
func (c *sseConn) find(needle string, d time.Duration) (string, bool) {
	timeout := time.After(d)
	for {
		select {
		case l, ok := <-c.lines:
			if !ok {
				return "", false
			}
			if strings.Contains(l, needle) {
				return l, true
			}
		case <-timeout:
			return "", false
		}
	}
}

// ended reports whether the stream closes within d, ignoring what it still sends.
func (c *sseConn) ended(d time.Duration) bool {
	timeout := time.After(d)
	for {
		select {
		case _, ok := <-c.lines:
			if !ok {
				return true
			}
		case <-timeout:
			return false
		}
	}
}

var streamPaths = func(id string) []string {
	return []string{"/api/events", "/api/events?server=" + id, "/api/servers/" + id + "/stream", "/api/servers/" + id + "/log"}
}

func TestStreamsEndWhenSessionLogsOut(t *testing.T) {
	t.Parallel()
	e := setup(t)
	a := e.login()
	id := e.addServer(a)
	var conns []*sseConn
	for _, p := range streamPaths(id) {
		conns = append(conns, openSSE(t, e, p, a, nil))
	}
	b := e.login()
	if rr := e.do("POST", "/api/auth/logout", nil, nil, a); rr.Code != 204 {
		t.Fatalf("logout %d", rr.Code)
	}
	for i, c := range conns {
		if !c.ended(time.Second) {
			t.Errorf("stream %s still open after logout", streamPaths(id)[i])
		}
	}
	// the other session is untouched
	if rr := e.do("GET", "/api/auth/me", nil, nil, b); rr.Code != 200 {
		t.Fatalf("b %d", rr.Code)
	}
}

func TestStreamsEndWhenOtherSessionChangesPassword(t *testing.T) {
	t.Parallel()
	e := setup(t)
	a := e.login()
	id := e.addServer(a)
	b := e.login()
	var conns []*sseConn
	for _, p := range streamPaths(id) {
		conns = append(conns, openSSE(t, e, p, a, nil))
	}
	keep := openSSE(t, e, "/api/events?server="+id, b, nil)
	if rr := e.do("POST", "/api/auth/password", map[string]string{"current": e.pw, "next": "a-much-longer-password"}, nil, b); rr.Code != 204 {
		t.Fatalf("pw %d %s", rr.Code, rr.Body)
	}
	e.do("PATCH", "/api/servers/"+id, map[string]any{"tags": []string{"after-pwchange"}}, nil, b)
	for i, c := range conns {
		if !c.ended(time.Second) {
			t.Errorf("stream %s of the ended session still open", streamPaths(id)[i])
		}
	}
	if !keep.waitFor("after-pwchange", 3*time.Second) {
		t.Error("the session that changed the password lost its stream")
	}
}

func TestMultiplexedEvents(t *testing.T) {
	t.Parallel()
	e := setup(t)
	a := e.login()
	id := e.addServer(a)
	if rr := e.do("GET", "/api/events?server=nope", nil, nil, a); rr.Code != 404 {
		t.Fatalf("unknown server: %d", rr.Code)
	}
	if rr := e.do("POST", "/api/servers/"+id+"/actions", map[string]any{"action": "say", "text": "first-line"}, nil, a); rr.Code != 200 {
		t.Fatalf("say %d %s", rr.Code, rr.Body)
	}
	c := openSSE(t, e, "/api/events?server="+id, a, nil)
	for _, want := range []string{"event: servers", "event: detail", "event: line", "first-line"} {
		if !c.waitFor(want, 3*time.Second) {
			t.Fatalf("missing %q on the multiplexed stream", want)
		}
	}
	// live: a change shows up as detail, a new line as line
	e.do("PATCH", "/api/servers/"+id, map[string]any{"tags": []string{"live-tag"}}, nil, a)
	e.do("POST", "/api/servers/"+id+"/actions", map[string]any{"action": "say", "text": "second-line"}, nil, a)
	for _, want := range []string{"live-tag", "second-line"} {
		if !c.waitFor(want, 3*time.Second) {
			t.Fatalf("missing live %q", want)
		}
	}
	// without ?server= no detail or line is sent
	plain := openSSE(t, e, "/api/events", a, nil)
	if !plain.waitFor("event: servers", 2*time.Second) {
		t.Fatal("no servers")
	}
	e.do("POST", "/api/servers/"+id+"/actions", map[string]any{"action": "say", "text": "third-line"}, nil, a)
	if plain.waitFor("event: line", 500*time.Millisecond) {
		t.Fatal("plain /api/events sent a log line")
	}
}

func TestMultiplexedEventsResume(t *testing.T) {
	t.Parallel()
	e := setup(t)
	a := e.login()
	id := e.addServer(a)
	for _, txt := range []string{"one-aaa", "two-bbb", "three-ccc"} {
		e.do("POST", "/api/servers/"+id+"/actions", map[string]any{"action": "say", "text": txt}, nil, a)
	}
	// find the seq of "one-aaa"
	first := openSSE(t, e, "/api/events?server="+id, a, nil)
	var seq string
	var prevID string
	timeout := time.After(3 * time.Second)
loop:
	for {
		select {
		case l := <-first.lines:
			if strings.HasPrefix(l, "id: ") {
				prevID = strings.TrimPrefix(l, "id: ")
			}
			if strings.Contains(l, "one-aaa") {
				seq = prevID
				break loop
			}
		case <-timeout:
			t.Fatal("no one-aaa")
		}
	}
	// reconnect: Last-Event-ID wins over the stale ?since=0
	re := openSSE(t, e, "/api/events?server="+id+"&since=0", a, map[string]string{"Last-Event-ID": seq})
	if !re.waitFor("two-bbb", 3*time.Second) {
		t.Fatal("resume lost two-bbb")
	}
	if re.waitFor("one-aaa", 300*time.Millisecond) {
		t.Fatal("resume replayed one-aaa")
	}
	// ?since= alone resumes too
	s2 := openSSE(t, e, "/api/events?server="+id+"&since="+seq, a, nil)
	if !s2.waitFor("two-bbb", 3*time.Second) {
		t.Fatal("since resume lost two-bbb")
	}
}

func TestLogStreamOnStoppedInstanceEnds(t *testing.T) {
	t.Parallel()
	e := setup(t)
	a := e.login()
	id := e.addServer(a)
	in, _ := e.fleet.Get(id)
	in.Stop()
	_, live, cancel := in.SubscribeLog(0)
	defer cancel()
	select {
	case _, ok := <-live:
		if ok {
			t.Fatal("line on a stopped instance")
		}
	case <-time.After(time.Second):
		t.Fatal("log subscription on a stopped instance stays open")
	}
}

func TestSlowBodyIsCut(t *testing.T) {
	old := bodyReadTimeout
	bodyReadTimeout = 300 * time.Millisecond
	t.Cleanup(func() { bodyReadTimeout = old })
	e := setup(t)
	conn, err := net.Dial("tcp", strings.TrimPrefix(e.ts.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// announce a body, send a fragment, then stall
	conn.Write([]byte("POST /api/auth/login HTTP/1.1\r\nHost: 127.0.0.1\r\nX-Panel: 1\r\nContent-Type: application/json\r\nContent-Length: 100\r\n\r\n{\"pass"))
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	st, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil || !strings.Contains(st, "400") {
		t.Fatalf("slow body not cut: %q %v", st, err)
	}
}

func TestPlaceholderHasNoInlineStyle(t *testing.T) {
	t.Parallel()
	e := setup(t, func(d *Deps) { d.UI = nil })
	rr := e.do("GET", "/", nil, nil, "")
	if strings.Contains(string(rr.Body), "style=") || strings.Contains(string(rr.Body), "<script") {
		t.Fatalf("placeholder needs unsafe-inline under the CSP: %s", rr.Body)
	}
}

// A session can end behind the back of this process (the command line resets a password, another process deletes the
// row): no open stream outlives it by more than one tick.
func TestEveryStreamEndsWithItsSessionInTheDatabase(t *testing.T) {
	old := pingEvery
	pingEvery = 100 * time.Millisecond
	t.Cleanup(func() { pingEvery = old })
	e := setup(t)
	c := e.login()
	id := e.addServer(c)
	paths := append(streamPaths(id), "/api/events")
	var conns []*sseConn
	for _, p := range paths {
		conns = append(conns, openSSE(t, e, p, c, nil))
	}
	for i, conn := range conns {
		if !conn.waitFor(": ping", 3*time.Second) {
			t.Fatalf("%s: no sign of life with a live session", paths[i])
		}
	}
	if _, err := e.st.DB.Exec(`DELETE FROM auth_sessions`); err != nil {
		t.Fatal(err)
	}
	for i, conn := range conns {
		if !conn.ended(3 * time.Second) {
			t.Errorf("%s goes on without a session", paths[i])
		}
	}
}

// Live lines go another way than the backlog: whoever may not see identifiers gets none of them on an open stream.
func TestLiveLinesAreRedactedOnEveryStream(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for _, c := range []struct {
		who, cookie string
		sees        bool
	}{{"moderator", w.mod, false}, {"admin", w.admin, true}} {
		for i, p := range []string{"/api/servers/" + w.eu1 + "/log", "/api/events?server=" + w.eu1} {
			mark := fmt.Sprintf("%s-%d", c.who, i) // the backlog has the lines of the streams before
			conn := openSSE(t, w.testEnv, p, c.cookie, nil)
			time.Sleep(200 * time.Millisecond) // the backlog is out, what follows is live
			w.rcon.Emit("CHAT", "Say;", "GDI,5,Anna", "said:", mark, "from", secretIP)
			line, ok := conn.find(mark, 3*time.Second)
			if !ok {
				t.Errorf("%s as %s: the line never came", p, c.who)
			} else if strings.Contains(line, secretIP) != c.sees {
				t.Errorf("%s as %s: %s", p, c.who, line)
			}
			conn.close()
		}
	}
}
