// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/bans"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/fleet"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/gamelog"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/instance"
)

// I3: a ban from a player row that knows only an IP is not silently an IP ban.
func TestRowBanWithOnlyIPNeedsMatchIP(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.login()
	id := e.addServer(c) // player 5 "Anna" is known from the poll only: IP, no HWID/SteamID/UUID
	url := "/api/servers/" + id + "/players/5/ban"
	r := e.do("POST", url, map[string]any{"playerName": "Anna", "reason": "grief", "matchIp": false}, nil, c)
	if r.Code != 400 || errCode(r.Body) != "no_identifier" {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if n := len(e.get(t, "/api/bans?active=all", c)); n != 0 {
		t.Fatalf("a ban was created: %d", n)
	}
	r = e.do("POST", url, map[string]any{"playerName": "Anna", "reason": "grief", "matchIp": true}, nil, c)
	var b bans.Ban
	json.Unmarshal(r.Body, &b)
	if r.Code != 201 || !b.MatchIP || b.IP != "10.0.0.5" {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
}

func (e *testEnv) get(t *testing.T, path, cookie string) []bans.Ban {
	t.Helper()
	var l []bans.Ban
	json.Unmarshal(e.do("GET", path, nil, nil, cookie).Body, &l)
	return l
}

// An explicit IP-only ban through POST /api/bans matches on the IP.
func TestExplicitIPBanImpliesMatchIP(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.login()
	r := e.do("POST", "/api/bans", map[string]any{"ip": "1.2.3.4", "reason": "x"}, nil, c)
	var b bans.Ban
	json.Unmarshal(r.Body, &b)
	if r.Code != 201 || !b.MatchIP {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
}

// I6: an old session of another person with the same player ID lends nothing.
func TestRowBanIgnoresSessionOfAnotherPerson(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.login()
	id := e.addServer(c)
	t0 := time.Now().Add(-time.Hour)
	e.hist.Track(id, gamelog.Event{Kind: gamelog.KindEnter, PlayerID: "5", Name: "Someone Else", IP: "9.9.9.9", HWID: "HW-OTHER"}, t0)
	e.hist.Track(id, gamelog.Event{Kind: gamelog.KindExit, PlayerID: "5"}, t0.Add(time.Minute))
	r := e.do("POST", "/api/servers/"+id+"/players/5/ban", map[string]any{"playerName": "Anna", "reason": "x"}, nil, c)
	if r.Code != 400 || errCode(r.Body) != "no_identifier" {
		t.Fatalf("banned with identifiers of another person: %d %s", r.Code, r.Body)
	}
}

// M9
func TestBanDurationCap(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.login()
	id := e.addServer(c)
	for name, url := range map[string]string{"bans": "/api/bans", "row": "/api/servers/" + id + "/players/5/ban"} {
		r := e.do("POST", url, map[string]any{"hwid": "H", "reason": "x", "matchIp": true, "durationMinutes": 5256001}, nil, c)
		if r.Code != 400 || errCode(r.Body) != "bad_request" || !strings.Contains(string(r.Body), "durationMinutes") {
			t.Errorf("%s over the cap: %d %s", name, r.Code, r.Body)
		}
		r = e.do("POST", url, map[string]any{"hwid": "H", "reason": "x", "matchIp": true, "durationMinutes": 9223372036854775807}, nil, c)
		if r.Code != 400 {
			t.Errorf("%s overflow: %d %s", name, r.Code, r.Body)
		}
	}
	r := e.do("POST", "/api/bans", map[string]any{"hwid": "H", "reason": "x", "durationMinutes": 5256000}, nil, c)
	if r.Code != 201 {
		t.Fatalf("at the cap: %d %s", r.Code, r.Body)
	}
}

// M1
func TestPasswordTooLongIs400(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.login()
	r := e.do("POST", "/api/auth/password", map[string]string{"current": e.pw, "next": strings.Repeat("a", 73)}, nil, c)
	if r.Code != 400 || errCode(r.Body) != "bad_request" || !strings.Contains(string(r.Body), `"next"`) {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
}

// M2 and the codes the frontend sees
func TestErrorMapping(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		err    error
		status int
		code   string
		field  string
	}{
		{instance.ErrNoUpdateCommand, 400, "bad_request", "updateCommand"},
		{fleet.ErrPasswordRequired, 400, "bad_request", "password"},
		{bans.ErrNoIdentifier, 400, "no_identifier", ""},
		{context.Canceled, 500, "internal", ""},
	} {
		w := httptest.NewRecorder()
		fail(w, tc.err)
		if w.Code != tc.status || errCode(w.Body.Bytes()) != tc.code || (tc.field != "" && !strings.Contains(w.Body.String(), `"`+tc.field+`"`)) {
			t.Errorf("%v: %d %s", tc.err, w.Code, w.Body)
		}
	}
}

// I5 over HTTP
func TestPatchHostNeedsPassword(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.login()
	id := e.addServer(c)
	r := e.do("PATCH", "/api/servers/"+id, map[string]any{"host": "attacker.example"}, nil, c)
	if r.Code != 400 || errCode(r.Body) != "bad_request" || !strings.Contains(string(r.Body), `"password"`) {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	in, _ := e.fleet.Get(id)
	if in.Config().Host != "127.0.0.1" {
		t.Fatal("host changed")
	}
	r = e.do("PATCH", "/api/servers/"+id, map[string]any{"name": "Renamed"}, nil, c)
	if r.Code != 200 {
		t.Fatalf("unrelated patch: %d %s", r.Code, r.Body)
	}
}

func TestPasswordFileNotAcceptedWithoutDir(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.login()
	r := e.do("POST", "/api/servers", map[string]any{"name": "X", "host": "127.0.0.1", "rconPort": e.rcon.Port(), "passwordFile": "/etc/hostname", "runtime": "none"}, nil, c)
	if r.Code != 400 || errCode(r.Body) != "invalid_server" || !strings.Contains(string(r.Body), "passwordFile") {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
}

// M5
func TestHostHeaderIsChecked(t *testing.T) {
	t.Parallel()
	e := setup(t)
	for _, h := range []string{"evil.example", "evil.example:8790", "127.0.0.1.evil.example"} {
		if r := e.do("GET", "/api/health", nil, map[string]string{"Host": h}, ""); r.Code != 403 || errCode(r.Body) != "forbidden" {
			t.Errorf("Host %s: %d %s", h, r.Code, r.Body)
		}
		if r := e.do("GET", "/", nil, map[string]string{"Host": h}, ""); r.Code != 403 {
			t.Errorf("UI with Host %s: %d", h, r.Code)
		}
	}
	for _, h := range []string{"localhost", "localhost:8790", "127.0.0.1:1234", "[::1]:8790", "LOCALHOST"} {
		if r := e.do("GET", "/api/health", nil, map[string]string{"Host": h}, ""); r.Code != 200 {
			t.Errorf("Host %s: %d", h, r.Code)
		}
	}
	e2 := setup(t, func(d *Deps) { d.AllowedHosts = []string{"panel.example.org"} })
	if r := e2.do("GET", "/api/health", nil, map[string]string{"Host": "panel.example.org:443"}, ""); r.Code != 200 {
		t.Errorf("configured host: %d", r.Code)
	}
	if r := e2.do("GET", "/api/health", nil, map[string]string{"Host": "localhost"}, ""); r.Code != 403 {
		t.Errorf("localhost with a configured list: %d", r.Code)
	}
	e3 := setup(t, func(d *Deps) { d.AllowedHosts = []string{"*"} })
	if r := e3.do("GET", "/api/health", nil, map[string]string{"Host": "anything.example"}, ""); r.Code != 200 {
		t.Errorf("wildcard: %d", r.Code)
	}
}

func TestDefaultAllowedHosts(t *testing.T) {
	t.Parallel()
	has := func(l []string, h string) bool {
		for _, x := range l {
			if x == h {
				return true
			}
		}
		return false
	}
	if l := DefaultAllowedHosts("192.168.1.5:8790"); !has(l, "192.168.1.5") || !has(l, "localhost") {
		t.Fatal(l)
	}
	if l := DefaultAllowedHosts("127.0.0.1:8780", "192.168.1.50:8780", "0.0.0.0:9", "[fe80::1]:1"); len(l) != 5 || !has(l, "192.168.1.50") || !has(l, "fe80::1") || !has(l, "localhost") {
		t.Fatal(l)
	}
	for _, listen := range []string{":8790", "0.0.0.0:8790", "[::]:8790"} {
		if l := DefaultAllowedHosts(listen); len(l) != 3 {
			t.Fatalf("%s: %v", listen, l)
		}
	}
}

// I2
func TestClientIPOnlyFromTrustedProxy(t *testing.T) {
	t.Parallel()
	s := &Server{d: Deps{TrustedProxies: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}}}
	req := func(remote, xff string) *http.Request {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = remote
		if xff != "" {
			r.Header.Set("X-Forwarded-For", xff)
		}
		return r
	}
	for _, tc := range []struct{ remote, xff, want string }{
		{"203.0.113.9:5555", "1.1.1.1", "203.0.113.9"},              // not a proxy: header is a lie
		{"10.1.1.1:5555", "198.51.100.7", "198.51.100.7"},           // proxy: believe it
		{"10.1.1.1:5555", "6.6.6.6, 198.51.100.7", "198.51.100.7"},  // client-supplied prefix is ignored
		{"10.1.1.1:5555", "198.51.100.7, 10.2.2.2", "198.51.100.7"}, // chain of proxies
		{"10.1.1.1:5555", "", "10.1.1.1"},                           // no header
		{"10.1.1.1:5555", "garbage", "10.1.1.1"},                    // unparsable
		{"[::ffff:10.1.1.1]:5555", "198.51.100.7", "198.51.100.7"},  // mapped address
	} {
		if got := s.clientIP(req(tc.remote, tc.xff)); got != tc.want {
			t.Errorf("%s %q: %s, want %s", tc.remote, tc.xff, got, tc.want)
		}
	}
}

func TestThrottleIsPerRealClientBehindProxy(t *testing.T) {
	t.Parallel()
	e := setup(t, func(d *Deps) { d.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")} })
	first := e.do("POST", "/api/auth/login", map[string]string{"username": "admin", "password": e.pw}, map[string]string{"X-Forwarded-For": "198.51.100.2"}, "")
	var dev string // the owner's browser keeps its device token
	for _, c := range first.H.Values("Set-Cookie") {
		if strings.HasPrefix(c, DeviceCookieName) {
			dev = strings.SplitN(c, ";", 2)[0]
		}
	}
	var last resp
	for i := 0; i < 8; i++ {
		last = e.do("POST", "/api/auth/login", map[string]string{"username": "admin", "password": "x"}, map[string]string{"X-Forwarded-For": "198.51.100.1"}, "")
	}
	if last.Code != 429 {
		t.Fatalf("attacker not throttled: %d", last.Code)
	}
	// the admin, from another address behind the same proxy, still gets in
	r := e.do("POST", "/api/auth/login", map[string]string{"username": "admin", "password": e.pw}, map[string]string{"X-Forwarded-For": "198.51.100.2", "X-Forwarded-Proto": "https", "Cookie": dev}, "")
	if r.Code != 204 || !strings.Contains(strings.Join(r.H.Values("Set-Cookie"), ";"), "Secure") {
		t.Fatalf("admin locked out or cookie not Secure: %d %v", r.Code, r.H.Values("Set-Cookie"))
	}
}

func TestForwardedHeadersIgnoredWithoutProxy(t *testing.T) {
	t.Parallel()
	e := setup(t)
	var last resp
	for i := 0; i < 8; i++ { // a spoofed header must not give a fresh budget
		last = e.do("POST", "/api/auth/login", map[string]string{"username": "admin", "password": "x"}, map[string]string{"X-Forwarded-For": "198.51.100." + string(rune('1'+i))}, "")
	}
	if last.Code != 429 {
		t.Fatalf("spoofed X-Forwarded-For bypassed the throttle: %d", last.Code)
	}
}

// M7
func TestLogSSEIDsAndLastEventID(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.login()
	id := e.addServer(c)
	e.rcon.Emit("CHAT", "Say;", "GDI,5,Anna", "said:", "one")
	e.rcon.Emit("CHAT", "Say;", "GDI,5,Anna", "said:", "two")
	open := func(url string, hdr map[string]string) (*bufio.Scanner, func()) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		req, _ := http.NewRequestWithContext(ctx, "GET", e.ts.URL+url, nil)
		req.AddCookie(&http.Cookie{Name: CookieName, Value: c})
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return bufio.NewScanner(r.Body), func() { cancel(); r.Body.Close() }
	}
	// collects (id, text) of line events until the text "two" has been seen
	collect := func(sc *bufio.Scanner) (ids []string, texts string) {
		var cur string
		for sc.Scan() {
			l := sc.Text()
			if strings.HasPrefix(l, "id: ") {
				cur = l[4:]
			}
			if strings.HasPrefix(l, "data: ") {
				ids = append(ids, cur)
				texts += l
				if strings.Contains(l, "two") {
					return
				}
			}
		}
		return
	}
	sc, done := open("/api/servers/"+id+"/log", nil)
	ids, _ := collect(sc)
	done()
	if len(ids) < 2 {
		t.Fatalf("ids %v", ids)
	}
	for _, i := range ids {
		if i == "" {
			t.Fatalf("event without id: %v", ids)
		}
	}
	// the browser reconnects to the same URL with Last-Event-ID: no replay
	oneID := ids[len(ids)-2]
	sc, done = open("/api/servers/"+id+"/log?since=0", map[string]string{"Last-Event-ID": oneID})
	defer done()
	ids2, texts := collect(sc)
	if len(ids2) != 1 || strings.Contains(texts, "one") {
		t.Fatalf("replayed lines after Last-Event-ID %s: %v %s", oneID, ids2, texts)
	}
}

func TestDetailStream(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.login()
	id := e.addServer(c)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", e.ts.URL+"/api/servers/"+id+"/stream", nil)
	req.AddCookie(&http.Cookie{Name: CookieName, Value: c})
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("content type %q", ct)
	}
	sc := bufio.NewScanner(r.Body)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	var event string
	for sc.Scan() {
		l := sc.Text()
		if strings.HasPrefix(l, "event: ") {
			event = l[7:]
		}
		if strings.HasPrefix(l, "data: ") {
			if event != "detail" || !strings.Contains(l, `"playerList"`) || !strings.Contains(l, `"config"`) {
				t.Fatalf("event %q data %.200s", event, l)
			}
			return
		}
	}
	t.Fatal("no detail event")
}
