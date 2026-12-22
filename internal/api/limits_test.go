// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

// limitedServe serves h the way the commander does (ApplyLimits, LimitListener) on its own port and returns the
// address. total and per are the connection caps of the listener.
func limitedServe(t *testing.T, h http.Handler, total, per int, trusted ...netip.Prefix) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h}
	ApplyLimits(srv)
	go srv.Serve(newLimitListener(l, trusted, total, per))
	t.Cleanup(func() { srv.Close() })
	return l.Addr().String()
}

func dialFrom(t *testing.T, from, to string) net.Conn {
	t.Helper()
	d := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(from)}, Timeout: 2 * time.Second}
	c, err := d.Dial("tcp", to)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// closedByServer says whether the server shuts the connection without waiting for more of a request.
func closedByServer(c net.Conn) bool {
	c.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	_, err := c.Read(make([]byte, 1))
	ne, ok := err.(net.Error)
	return err != nil && !(ok && ne.Timeout())
}

func TestUnreadBodyIsCut(t *testing.T) {
	old := bodyReadTimeout
	bodyReadTimeout = 300 * time.Millisecond
	t.Cleanup(func() { bodyReadTimeout = old })
	e := setup(t)
	conn, err := net.Dial("tcp", strings.TrimPrefix(e.ts.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// a route that never reads its body, a body that is announced and never sent
	conn.Write([]byte("POST /api/auth/logout HTTP/1.1\r\nHost: 127.0.0.1\r\nX-Panel: 1\r\nContent-Length: 100\r\n\r\n"))
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := io.ReadAll(conn); err != nil {
		t.Fatalf("the connection is still held after the read time: %v", err)
	}
}

func TestGetWithBodyIsRefused(t *testing.T) {
	e := setup(t)
	conn, err := net.Dial("tcp", strings.TrimPrefix(e.ts.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.Write([]byte("GET /api/health HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Length: 100\r\n\r\n"))
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	res, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("a GET that announces a body is held: %v", err)
	}
	if res.StatusCode != 400 {
		t.Fatalf("GET with a body: %d", res.StatusCode)
	}
}

func TestPublicRoutesTakeSmallBodies(t *testing.T) {
	e := setup(t)
	body := `{"username":"a","password":"` + strings.Repeat("x", 10<<10) + `"}`
	r := e.do("POST", "/api/auth/login", json.RawMessage(body), nil, "")
	if r.Code != 400 {
		t.Fatalf("10 KB body to a public route: %d %s", r.Code, r.Body)
	}
}

func TestHeadersAreCapped(t *testing.T) {
	e := setup(t)
	addr := limitedServe(t, e.ts.Config.Handler, maxConns, maxConnsPerClient)
	conn := dialFrom(t, "127.0.0.1", addr)
	conn.Write([]byte("GET /api/health HTTP/1.1\r\nHost: 127.0.0.1\r\nX-Big: " + strings.Repeat("a", 64<<10) + "\r\n\r\n"))
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	res, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != http.StatusRequestHeaderFieldsTooLarge {
		t.Fatalf("64 KB of headers: %d", res.StatusCode)
	}
}

// many unfinished requests from one address: the caps hold it at its share, and everybody else is still served
func TestUnfinishedRequestsDoNotTakeTheCommanderDown(t *testing.T) {
	e := setup(t)
	addr := limitedServe(t, e.ts.Config.Handler, maxConns, maxConnsPerClient)
	var held []net.Conn
	closed := 0
	for i := 0; i < 500; i++ {
		c := dialFrom(t, "127.0.0.1", addr)
		c.Write([]byte("POST /api/auth/login HTTP/1.1\r\nHost: 127.0.0.1\r\nX-Panel: 1\r\nContent-Length: 50\r\n\r\n{"))
		held = append(held, c)
	}
	// the server answers a connection over its cap by closing it
	for _, c := range held {
		if closedByServer(c) {
			closed++
		}
	}
	if closed < 500-maxConnsPerClient {
		t.Fatalf("only %d of 500 unfinished requests were refused: the server holds %d of them", closed, 500-closed)
	}
	c := dialFrom(t, "127.0.0.2", addr)
	c.Write([]byte("GET /api/health HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n"))
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	res, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("health while the flood goes on: %v %v", res, err)
	}
}

func TestAProxyIsCountedInTheTotalOnly(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})
	addr := limitedServe(t, h, 5, 2, netip.MustParsePrefix("127.0.0.1/32"))
	var cs []net.Conn
	for i := 0; i < 6; i++ {
		c := dialFrom(t, "127.0.0.1", addr)
		c.Write([]byte("GET / HTTP/1.1\r\nHost: x\r\n")) // unfinished
		cs = append(cs, c)
	}
	for i, c := range cs {
		if got := closedByServer(c); got != (i == 5) {
			t.Fatalf("connection %d from the proxy: closed=%v", i, got)
		}
	}
	// and an address that is no proxy is held to its own share
	addr = limitedServe(t, h, 5, 2)
	cs = nil
	for i := 0; i < 3; i++ {
		c := dialFrom(t, "127.0.0.1", addr)
		c.Write([]byte("GET / HTTP/1.1\r\nHost: x\r\n"))
		cs = append(cs, c)
	}
	for i, c := range cs {
		if got := closedByServer(c); got != (i == 2) {
			t.Fatalf("connection %d of a plain client: closed=%v", i, got)
		}
	}
}

func TestClientKeyCountsAnIPv6NetworkAsOne(t *testing.T) {
	a, b := netip.MustParseAddr("2001:db8:1:2::1"), netip.MustParseAddr("2001:db8:1:2:ffff::9")
	if clientKey(a) != clientKey(b) || clientKey(a) == clientKey(netip.MustParseAddr("2001:db8:1:3::1")) {
		t.Fatal("an IPv6 client is its /64")
	}
	if clientKey(netip.MustParseAddr("::ffff:10.0.0.1")) != netip.MustParseAddr("10.0.0.1") {
		t.Fatal("a mapped IPv4 address is the IPv4 address")
	}
}

// requests behind a trusted proxy are counted by the client the proxy names
func TestRequestsBehindAProxyAreCountedByRealClient(t *testing.T) {
	old := bodyReadTimeout
	bodyReadTimeout = 2 * time.Second
	t.Cleanup(func() { bodyReadTimeout = old })
	e := setup(t, func(d *Deps) { d.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")} })
	addr := strings.TrimPrefix(e.ts.URL, "http://")
	cookie := e.login()
	// a handler that waits for the rest of its body is a request in flight
	send := func(xff string) net.Conn {
		c, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		fmt.Fprintf(c, "POST /api/servers HTTP/1.1\r\nHost: 127.0.0.1\r\nX-Panel: 1\r\nCookie: %s=%s\r\nX-Forwarded-For: %s\r\nContent-Length: 100\r\n\r\n{", CookieName, cookie, xff)
		return c
	}
	var cs []net.Conn
	for i := 0; i < maxInFlightPerClient+1; i++ {
		cs = append(cs, send("203.0.113.7"))
	}
	other := send("203.0.113.8")
	codeOf := func(c net.Conn) int {
		c.SetReadDeadline(time.Now().Add(5 * time.Second))
		res, err := http.ReadResponse(bufio.NewReader(c), nil)
		if err != nil {
			t.Fatal(err)
		}
		return res.StatusCode
	}
	// the connections are served in no fixed order: one of them, not a particular one, is the one too many
	refused := 0
	for _, c := range cs {
		if codeOf(c) == 429 {
			refused++
		}
	}
	if refused != 1 {
		t.Fatalf("%d requests of one client refused, want 1", refused)
	}
	if got := codeOf(other); got == 429 {
		t.Fatalf("another client behind the same proxy: %d", got)
	}
}

func openStream(t *testing.T, e *testEnv, cookie string) (*http.Response, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "GET", e.ts.URL+"/api/events", nil)
	req.AddCookie(&http.Cookie{Name: CookieName, Value: cookie})
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); res.Body.Close() })
	return res, cancel
}

func TestStreamsAreLimitedPerAccount(t *testing.T) {
	e := setup(t)
	c := e.login()
	var cancels []context.CancelFunc
	for i := 0; i < maxStreamsPerAccount; i++ {
		res, cancel := openStream(t, e, c)
		if res.StatusCode != 200 {
			t.Fatalf("stream %d: %d", i, res.StatusCode)
		}
		cancels = append(cancels, cancel)
	}
	res, _ := openStream(t, e, c)
	if res.StatusCode != 429 {
		t.Fatalf("one stream too many: %d", res.StatusCode)
	}
	var body bytes.Buffer
	body.ReadFrom(res.Body)
	if errCode(body.Bytes()) != "too_many_streams" {
		t.Fatalf("one stream too many: %s", body.String())
	}
	// another account has its own share
	other := e.newUser("second", rbac.RoleViewer, rbac.AllScope)
	if res, _ := openStream(t, e, other); res.StatusCode != 200 {
		t.Fatalf("another account: %d", res.StatusCode)
	}
	// a stream that ends gives its place back
	cancels[0]()
	deadline := time.Now().Add(3 * time.Second)
	for {
		res, _ := openStream(t, e, c)
		if res.StatusCode == 200 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the place of a closed stream is not given back: %d", res.StatusCode)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestStreamsInAllAreLimited(t *testing.T) {
	e := setup(t)
	e.srv.streams = newLimiter(5, 2)
	a := e.login()
	b := e.newUser("second", rbac.RoleViewer, rbac.AllScope)
	openStream(t, e, a)
	openStream(t, e, b)
	if res, _ := openStream(t, e, a); res.StatusCode != 429 {
		t.Fatalf("a stream over the total: %d", res.StatusCode)
	}
}

// a reader that stops reading does not hold a stream for ever
func TestAStreamWriteHasADeadline(t *testing.T) {
	old := sseWriteTimeout
	sseWriteTimeout = 200 * time.Millisecond
	t.Cleanup(func() { sseWriteTimeout = old })
	ended := make(chan struct{})
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(ended)
		s := newSSE(w)
		big := strings.Repeat("x", 60<<10)
		for s.event("line", big) == nil {
		}
	})
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	conn, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.(*net.TCPConn).SetReadBuffer(1024)
	conn.Write([]byte("GET / HTTP/1.1\r\nHost: x\r\n\r\n")) // and then never reads
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("a stream whose reader stopped reading is never ended")
	}
}

// the person was disabled while the body of a request was still arriving
func TestDisabledWhileTheBodyArrives(t *testing.T) {
	e := setup(t)
	cookie := e.newUser("vtwo", rbac.RoleSuperAdmin, rbac.AllScope)
	u, _ := e.au.UserOf(cookie)
	body, _ := json.Marshal(map[string]any{"name": "Late", "host": "127.0.0.1", "rconPort": e.rcon.Port(), "password": "pw", "runtime": "none"})
	conn, err := net.Dial("tcp", strings.TrimPrefix(e.ts.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "POST /api/servers HTTP/1.1\r\nHost: 127.0.0.1\r\nX-Panel: 1\r\nContent-Type: application/json\r\nCookie: %s=%s\r\nContent-Length: %d\r\n\r\n", CookieName, cookie, len(body))
	conn.Write(body[:10])
	time.Sleep(100 * time.Millisecond) // the handler is reading
	if err := e.au.SetDisabled(u.ID, true); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	conn.Write(body[10:])
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	res, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != 401 {
		t.Fatalf("a request that finished arriving after the account was disabled: %d", res.StatusCode)
	}
	if n := e.fleet.Count(); n != 0 {
		t.Fatalf("the server was created anyway (%d)", n)
	}
	_ = strconv.Itoa
}

// logins that wait for their body are limited per client: one client does not keep the others from logging in
func TestUnfinishedLoginsOfOneClientDoNotBlockOthers(t *testing.T) {
	old := bodyReadTimeout
	bodyReadTimeout = 2 * time.Second
	t.Cleanup(func() { bodyReadTimeout = old })
	e := setup(t)
	addr := strings.TrimPrefix(e.ts.URL, "http://")
	partial := func(from string) net.Conn {
		c := dialFrom(t, from, addr)
		c.Write([]byte("POST /api/auth/login HTTP/1.1\r\nHost: 127.0.0.1\r\nX-Panel: 1\r\nContent-Length: 100\r\n\r\n{"))
		return c
	}
	var cs []net.Conn
	for i := 0; i < maxPublicPerClient+1; i++ {
		cs = append(cs, partial("127.0.0.1"))
	}
	other := partial("127.0.0.2")
	codeOf := func(c net.Conn) int {
		c.SetReadDeadline(time.Now().Add(5 * time.Second))
		res, err := http.ReadResponse(bufio.NewReader(c), nil)
		if err != nil {
			t.Fatal(err)
		}
		return res.StatusCode
	}
	if r := e.do("GET", "/api/health", nil, nil, ""); r.Code != 200 {
		t.Fatalf("health during the flood: %d", r.Code)
	}
	refused := 0
	for _, c := range cs {
		if codeOf(c) == 429 {
			refused++
		}
	}
	if refused != 1 {
		t.Fatalf("%d logins of one client refused, want 1", refused)
	}
	if got := codeOf(other); got == 429 {
		t.Fatal("another client was refused")
	}
}
