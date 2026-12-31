// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"

	"golang.org/x/crypto/bcrypt"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/auth"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/bans"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/config"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/fleet"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/gamelog"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/history"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/idp"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/instance"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/privacy"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rcon/rcontest"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/updates"
)

type testEnv struct {
	t     *testing.T
	ts    *httptest.Server
	rcon  *rcontest.Server
	pw    string
	fleet *fleet.Fleet
	au    *auth.Service
	cl    *http.Client
	hist  *history.Recorder
	rbac  *rbac.Service
	bans  *bans.Service
	audit *audit.Log
	keys  *privacy.Keyer
	srv   *Server
	st    *store.Store
	idp   *idp.Service
}

func setup(t *testing.T, mods ...func(*Deps)) *testEnv {
	dir := t.TempDir()
	st, err := storetest.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	au, _, err := auth.NewWithOptions(st, dir, auth.Options{Cost: bcrypt.MinCost})
	if err != nil {
		t.Fatal(err)
	}
	au.Cost = bcrypt.MinCost
	pwb, _ := os.ReadFile(au.InitialPath())
	bs, _ := bans.New(st)
	hs, _ := history.New(st)
	t.Cleanup(hs.Close)
	fl := fleet.New(st, testBox(t, dir), instance.Deps{Bans: bs, History: hs, NoJitter: true, PlayerEvery: 50 * time.Millisecond,
		GameEvery: 50 * time.Millisecond, InfoEvery: time.Second, ServiceEvery: time.Hour})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); fl.Shutdown() })
	fl.Load(ctx)
	manifest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"game":{"version_number":18999,"version_name":"Release 9"}}`))
	}))
	t.Cleanup(manifest.Close)
	up := updates.New(manifest.URL, fl)
	ui := fstest.MapFS{"index.html": {Data: []byte("<html>ui</html>")}, "assets/a.js": {Data: []byte("x")}}
	rb, err := rbac.New(st)
	if err != nil {
		t.Fatal(err)
	}
	keys := privacy.NewKeyerFromSecret("test")
	al := audit.New(st)
	box, err := idp.NewBox(dir)
	if err != nil {
		t.Fatal(err)
	}
	ip, err := idp.New(st, box, "")
	if err != nil {
		t.Fatal(err)
	}
	deps := Deps{Auth: au, Fleet: fl, Bans: bs, History: hs, Updates: up, Version: "test", UI: ui, RBAC: rb, Audit: al, Keys: keys, IDP: ip}
	deps.Config = &config.Manager{DataDir: dir, Engine: &config.Engine{DB: st, RBAC: rb, IDP: ip, Auth: au, Fleet: fl, Audit: al}}
	for _, m := range mods {
		m(&deps)
	}
	srv := newServer(deps)
	ts := httptest.NewServer(srv.securityHeaders(srv))
	t.Cleanup(ts.Close)
	if ip.PublicURL == "" { // the panel is its own public address (http on loopback is allowed)
		ip.PublicURL = ts.URL
	}
	rs := rcontest.New(t, "pw")
	rs.Handler = func(cmd string) ([][]string, string) {
		switch {
		case strings.HasPrefix(cmd, "ClientVarList"):
			return [][]string{{"ID", "Name", "Team", "Ping", "Score", "Kills", "Deaths", "KDR", "Credits", "IP", "Admin"},
				{"5", "Anna", "0", "50", "100", "3", "1", "3.0", "200", "10.0.0.5", "None"}}, ""
		case cmd == "Help":
			return [][]string{{"c", "kick", "changemap"}}, ""
		case strings.HasPrefix(cmd, "Help "):
			if cmd == "Help changemap" {
				return [][]string{{"Changes the map."}}, "" // no Syntax part
			}
			return [][]string{{"usage text Syntax: Kick <pid> [reason]"}}, ""
		case cmd == "Bad":
			return nil, "Unknown command"
		case cmd == "GameInfo":
			return [][]string{{"PlayerLimit", "40"}}, ""
		}
		return nil, ""
	}
	return &testEnv{t: t, ts: ts, rcon: rs, pw: strings.TrimSpace(string(pwb)), fleet: fl, au: au, hist: hs, rbac: rb, bans: bs, audit: al, keys: keys, srv: srv, st: st, idp: ip, cl: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

type resp struct {
	Code int
	Body []byte
	H    http.Header
}

func (e *testEnv) do(method, path string, body any, hdr map[string]string, cookie string) resp {
	e.t.Helper()
	var rd *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req, _ := http.NewRequest(method, e.ts.URL+path, rd)
	if method != "GET" {
		req.Header.Set("X-Panel", "1")
	}
	for k, v := range hdr {
		if k == "Host" {
			req.Host = v
		} else if v == "" {
			req.Header.Del(k)
		} else {
			req.Header.Set(k, v)
		}
	}
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: CookieName, Value: cookie})
	}
	r, err := e.cl.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer r.Body.Close()
	var buf bytes.Buffer
	buf.ReadFrom(r.Body)
	return resp{r.StatusCode, buf.Bytes(), r.Header}
}

func (e *testEnv) login() string {
	r := e.do("POST", "/api/auth/login", map[string]string{"username": "admin", "password": e.pw}, nil, "")
	if r.Code != 204 {
		e.t.Fatalf("login %d %s", r.Code, r.Body)
	}
	for _, c := range r.H.Values("Set-Cookie") {
		if strings.HasPrefix(c, CookieName+"=") {
			if !strings.Contains(c, "HttpOnly") || !strings.Contains(c, "SameSite=Strict") {
				e.t.Fatalf("cookie flags: %s", c)
			}
			return strings.TrimPrefix(strings.SplitN(c, ";", 2)[0], CookieName+"=")
		}
	}
	e.t.Fatal("no cookie")
	return ""
}

func (e *testEnv) addServer(cookie string) string {
	r := e.do("POST", "/api/servers", map[string]any{"name": "Home", "host": "127.0.0.1", "rconPort": e.rcon.Port(), "password": "pw", "runtime": "none"}, nil, cookie)
	if r.Code != 201 {
		e.t.Fatalf("add %d %s", r.Code, r.Body)
	}
	var s instance.Summary
	json.Unmarshal(r.Body, &s)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if in, _ := e.fleet.Get(s.ID); in.Summary().Players == 1 {
			return s.ID
		}
		time.Sleep(10 * time.Millisecond)
	}
	e.t.Fatal("server never showed its player")
	return ""
}

func errCode(b []byte) string {
	var v struct {
		Error struct{ Code string }
	}
	json.Unmarshal(b, &v)
	return v.Error.Code
}

func TestAuthFlowAndCSRF(t *testing.T) {
	t.Parallel()
	e := setup(t)
	if r := e.do("GET", "/api/health", nil, nil, ""); r.Code != 200 || !strings.Contains(string(r.Body), `"ok":true`) {
		t.Fatal("health")
	}
	if r := e.do("GET", "/api/servers", nil, nil, ""); r.Code != 401 || errCode(r.Body) != "unauthorized" {
		t.Fatalf("unauthenticated: %d %s", r.Code, r.Body)
	}
	if r := e.do("POST", "/api/auth/login", map[string]string{"username": "admin", "password": "wrong"}, nil, ""); r.Code != 401 || errCode(r.Body) != "invalid_credentials" {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if r := e.do("POST", "/api/auth/login", map[string]string{"username": "admin", "password": e.pw}, map[string]string{"X-Panel": ""}, ""); r.Code != 403 || errCode(r.Body) != "forbidden" {
		t.Fatalf("login without header: %d", r.Code)
	}
	c := e.login()
	if r := e.do("GET", "/api/auth/me", nil, nil, c); r.Code != 200 || !strings.Contains(string(r.Body), `"initialPassword":true`) {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	// writes need the header and a same-origin Origin
	if r := e.do("POST", "/api/servers", map[string]any{}, map[string]string{"X-Panel": ""}, c); r.Code != 403 {
		t.Fatalf("no header: %d", r.Code)
	}
	if r := e.do("POST", "/api/auth/logout", nil, map[string]string{"Origin": "https://evil.example"}, c); r.Code != 403 {
		t.Fatalf("foreign origin: %d", r.Code)
	}
	if r := e.do("POST", "/api/auth/logout", nil, map[string]string{"Origin": e.ts.URL}, c); r.Code != 204 {
		t.Fatalf("same origin: %d", r.Code)
	}
	if r := e.do("GET", "/api/auth/me", nil, nil, c); r.Code != 401 {
		t.Fatal("session survived logout")
	}
}

func TestLoginThrottle(t *testing.T) {
	t.Parallel()
	e := setup(t)
	var last resp
	for i := 0; i < 8; i++ {
		last = e.do("POST", "/api/auth/login", map[string]string{"username": "admin", "password": "x"}, nil, "")
	}
	if last.Code != 429 || errCode(last.Body) != "too_many_attempts" {
		t.Fatalf("%d %s", last.Code, last.Body)
	}
}

func TestPasswordChange(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.login()
	if r := e.do("POST", "/api/auth/password", map[string]string{"current": e.pw, "next": "short"}, nil, c); r.Code != 400 || errCode(r.Body) != "bad_request" {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if r := e.do("POST", "/api/auth/password", map[string]string{"current": e.pw, "next": "a-much-longer-password"}, nil, c); r.Code != 204 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if r := e.do("GET", "/api/auth/me", nil, nil, c); !strings.Contains(string(r.Body), `"initialPassword":false`) {
		t.Fatalf("%s", r.Body)
	}
}

func TestServersCRUD(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.login()
	id := e.addServer(c)
	if r := e.do("POST", "/api/servers", map[string]any{"name": "home", "host": "127.0.0.1", "rconPort": 1, "password": "p"}, nil, c); r.Code != 409 || errCode(r.Body) != "server_name_taken" {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if r := e.do("POST", "/api/servers", map[string]any{"name": "x", "host": "127.0.0.1", "rconPort": 99999, "password": "p"}, nil, c); r.Code != 400 || errCode(r.Body) != "invalid_server" {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	r := e.do("GET", "/api/servers", nil, nil, c)
	var list []instance.Summary
	json.Unmarshal(r.Body, &list)
	if len(list) != 1 || list[0].ID != id || list[0].State != "online" || list[0].Players != 1 || list[0].MaxPlayers != 40 {
		t.Fatalf("%s", r.Body)
	}
	if strings.Contains(string(r.Body), `"pw"`) || strings.Contains(string(r.Body), "assword\":\"") {
		t.Fatal("password leaked in list")
	}
	r = e.do("GET", "/api/servers/"+id, nil, nil, c)
	var d instance.Detail
	json.Unmarshal(r.Body, &d)
	if len(d.PlayerList) != 1 || d.PlayerList[0].Name != "Anna" || !d.Config.PasswordSet || strings.Contains(string(r.Body), `"pw"`) {
		t.Fatalf("%s", r.Body)
	}
	if r := e.do("GET", "/api/servers/nope", nil, nil, c); r.Code != 404 || errCode(r.Body) != "not_found" {
		t.Fatalf("%d", r.Code)
	}
	r = e.do("PATCH", "/api/servers/"+id, map[string]any{"tags": []string{"eu"}, "gamePort": 7778}, nil, c)
	var s instance.Summary
	json.Unmarshal(r.Body, &s)
	if r.Code != 200 || len(s.Tags) != 1 || s.GamePort == nil || *s.GamePort != 7778 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if r := e.do("DELETE", "/api/servers/"+id, nil, nil, c); r.Code != 204 {
		t.Fatalf("%d", r.Code)
	}
	if r := e.do("GET", "/api/servers/"+id, nil, nil, c); r.Code != 404 {
		t.Fatal("still there")
	}
}

func TestActionsConsoleCommandsRuntime(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.login()
	id := e.addServer(c)
	base := "/api/servers/" + id
	if r := e.do("POST", base+"/actions", map[string]string{"action": "kick", "playerId": "5", "text": "afk"}, nil, c); r.Code != 200 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	found := false
	for _, cmd := range e.rcon.Commands() {
		found = found || cmd == "Kick pid5 afk"
	}
	if !found {
		t.Fatalf("%v", e.rcon.Commands())
	}
	for _, tc := range []struct {
		body map[string]string
		code string
	}{
		{map[string]string{"action": "kick", "playerId": "../x"}, "invalid_player"},
		{map[string]string{"action": "say"}, "missing_text"},
		{map[string]string{"action": "changemap", "text": "a b"}, "invalid_map"},
		{map[string]string{"action": "nuke"}, "unknown_action"},
	} {
		if r := e.do("POST", base+"/actions", tc.body, nil, c); r.Code != 400 || errCode(r.Body) != tc.code {
			t.Errorf("%v: %d %s", tc.body, r.Code, r.Body)
		}
	}
	r := e.do("POST", base+"/console", map[string]string{"command": "Bad"}, nil, c)
	if r.Code != 502 || errCode(r.Body) != "rcon_error" || !strings.Contains(string(r.Body), "Unknown command") {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if r := e.do("GET", base+"/commands", nil, nil, c); !strings.Contains(string(r.Body), `["kick","changemap"]`) {
		t.Fatalf("%s", r.Body)
	}
	if r := e.do("GET", base+"/commands/kick", nil, nil, c); !strings.Contains(string(r.Body), "usage text") {
		t.Fatalf("%s", r.Body)
	}
	for _, a := range []string{"restart", "restart_when_empty", "update_when_empty"} {
		if r := e.do("POST", base+"/runtime", map[string]string{"action": a}, nil, c); r.Code != 409 || errCode(r.Body) != "runtime_unavailable" {
			t.Errorf("%s: %d %s", a, r.Code, r.Body)
		}
	}
	if r := e.do("POST", base+"/runtime", map[string]string{"action": "dance"}, nil, c); errCode(r.Body) != "unknown_action" {
		t.Fatalf("%s", r.Body)
	}
	if r := e.do("POST", base+"/runtime", map[string]string{"action": "cancel_pending"}, nil, c); r.Code != 200 {
		t.Fatalf("%d", r.Code)
	}
}

func TestBansFlow(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.login()
	id := e.addServer(c)
	if r := e.do("POST", "/api/bans", map[string]any{"reason": "x"}, nil, c); r.Code != 400 || errCode(r.Body) != "no_identifier" {
		t.Fatalf("ban without identifier: %d", r.Code)
	}
	r := e.do("POST", "/api/bans", map[string]any{"name": "T", "hwid": "H1", "reason": "cheat", "durationMinutes": 60}, nil, c)
	var b bans.Ban
	json.Unmarshal(r.Body, &b)
	if r.Code != 201 || !b.Active || b.ExpiresAt == nil || b.ServerID != nil {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	// ban from a live player: identifiers from state, then kick
	r = e.do("POST", "/api/servers/"+id+"/players/5/ban", map[string]any{"playerName": "Anna", "reason": "grief", "matchIp": true}, nil, c)
	var b2 bans.Ban
	json.Unmarshal(r.Body, &b2)
	if r.Code != 201 || b2.IP != "10.0.0.5" || !b2.MatchIP || b2.ServerID == nil || *b2.ServerID != id || b2.Name != "Anna" {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	kicked := false
	for _, cmd := range e.rcon.Commands() {
		kicked = kicked || cmd == "ForceKick pid5 Banned: grief" // a plain Kick does nothing to an admin of the game
		if strings.Contains(strings.ToLower(cmd), "kickban") {
			t.Fatal("KickBan used")
		}
	}
	if !kicked {
		t.Fatal("player not kicked")
	}
	if r := e.do("POST", "/api/servers/"+id+"/players/999/ban", map[string]any{"reason": "x"}, nil, c); r.Code != 404 || errCode(r.Body) != "invalid_player" {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if r := e.do("DELETE", "/api/bans/9999", nil, nil, c); r.Code != 404 || errCode(r.Body) != "ban_not_found" {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if r := e.do("DELETE", "/api/bans/"+itoa(b.ID), nil, nil, c); r.Code != 204 {
		t.Fatalf("%d", r.Code)
	}
	var list []bans.Ban
	json.Unmarshal(e.do("GET", "/api/bans?active=false", nil, nil, c).Body, &list)
	if len(list) != 1 || list[0].ID != b.ID || list[0].Active || list[0].LiftedAt == nil {
		t.Fatalf("%+v", list)
	}
	json.Unmarshal(e.do("GET", "/api/bans?active=true&q=anna", nil, nil, c).Body, &list)
	if len(list) != 1 || list[0].ID != b2.ID {
		t.Fatalf("%+v", list)
	}
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

func TestUpdatesAndHistory(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.login()
	id := e.addServer(c)
	r := e.do("POST", "/api/updates/check", nil, nil, c)
	var st updates.Status
	json.Unmarshal(r.Body, &st)
	if r.Code != 200 || st.Latest == nil || st.Latest.Build != 18999 || len(st.Servers) != 1 || !st.Servers[0].Outdated || *st.Servers[0].Build != 18775 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if r := e.do("GET", "/api/updates", nil, nil, c); r.Code != 200 {
		t.Fatal("get updates")
	}
	r = e.do("GET", "/api/servers/"+id+"/history?limit=5&q=zzz", nil, nil, c)
	if r.Code != 200 || strings.TrimSpace(string(r.Body)) != "[]" {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	r = e.do("GET", "/api/history?limit=5&q=zzz", nil, nil, c)
	if r.Code != 200 || strings.TrimSpace(string(r.Body)) != "[]" {
		t.Fatalf("history all: %d %s", r.Code, r.Body)
	}
	if r := e.do("GET", "/api/history", nil, nil, ""); r.Code != 401 {
		t.Fatalf("history all needs a session: %d", r.Code)
	}
}

func TestEventsSSE(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.login()
	e.addServer(c)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", e.ts.URL+"/api/events", nil)
	req.AddCookie(&http.Cookie{Name: CookieName, Value: c})
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatal(r.Header)
	}
	sc := bufio.NewScanner(r.Body)
	var ev, data string
	for sc.Scan() {
		l := sc.Text()
		if strings.HasPrefix(l, "event: ") {
			ev = l[7:]
		}
		if strings.HasPrefix(l, "data: ") {
			data = l[6:]
			break
		}
	}
	var list []instance.Summary
	if ev != "servers" || json.Unmarshal([]byte(data), &list) != nil || len(list) != 1 {
		t.Fatalf("%q %q", ev, data)
	}
}

func TestLogSSE(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.login()
	id := e.addServer(c)
	e.rcon.Emit("CHAT", "Say;", "GDI,5,Anna", "said:", "hello")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", e.ts.URL+"/api/servers/"+id+"/log", nil)
	req.AddCookie(&http.Cookie{Name: CookieName, Value: c})
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	sc := bufio.NewScanner(r.Body)
	for sc.Scan() {
		l := sc.Text()
		if strings.HasPrefix(l, "data: ") && strings.Contains(l, "hello") {
			var ll instance.LogLine
			json.Unmarshal([]byte(l[6:]), &ll)
			if ll.Kind != "chat" || ll.Seq == 0 {
				t.Fatalf("%+v", ll)
			}
			return
		}
	}
	t.Fatal("no chat line")
}

func TestSecurityHeadersAndUI(t *testing.T) {
	t.Parallel()
	e := setup(t)
	r := e.do("GET", "/", nil, nil, "")
	if r.Code != 200 || !strings.Contains(string(r.Body), "ui") {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	for k, want := range map[string]string{"X-Content-Type-Options": "nosniff"} {
		if r.H.Get(k) != want {
			t.Errorf("%s=%q", k, r.H.Get(k))
		}
	}
	csp := r.H.Get("Content-Security-Policy")
	if !strings.Contains(csp, "default-src 'self'") || !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Fatalf("csp %q", csp)
	}
	if r := e.do("GET", "/servers/home/players", nil, nil, ""); r.Code != 200 || !strings.Contains(string(r.Body), "ui") {
		t.Fatal("SPA fallback")
	}
	if r := e.do("GET", "/assets/a.js", nil, nil, ""); r.Code != 200 || !strings.Contains(r.H.Get("Cache-Control"), "immutable") {
		t.Fatal("asset")
	}
	if r := e.do("GET", "/assets/missing.js", nil, nil, ""); r.Code != 404 {
		t.Fatal("missing asset must 404")
	}
	if r := e.do("GET", "/api/unknown", nil, nil, e.login()); r.Code != 404 || errCode(r.Body) != "not_found" {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if r.H.Get("Content-Security-Policy") == "" {
		t.Fatal("no csp")
	}
}

func TestPlaceholderWithoutUI(t *testing.T) {
	t.Parallel()
	s := &Server{d: Deps{}}
	w := httptest.NewRecorder()
	s.serveUI(w, httptest.NewRequest("GET", "/anything", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "not built") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestPlaceholderWhenDistHasNoIndex(t *testing.T) {
	t.Parallel()
	s := &Server{d: Deps{UI: fstest.MapFS{".gitkeep": {}}}}
	for _, p := range []string{"/", "/index.html", "/servers/x"} {
		w := httptest.NewRecorder()
		s.serveUI(w, httptest.NewRequest("GET", p, nil))
		if w.Code != 200 || !strings.Contains(w.Body.String(), "not built") {
			t.Fatalf("%s: %d %s", p, w.Code, w.Body)
		}
	}
}

func TestCommandsHelpParam(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.login()
	id := e.addServer(c)
	base := "/api/servers/" + id
	// without ?help=1 the plain list stays as it was
	if r := e.do("GET", base+"/commands", nil, nil, c); strings.TrimSpace(string(r.Body)) != `{"commands":["kick","changemap"]}` {
		t.Fatalf("plain list changed: %s", r.Body)
	}
	var got struct {
		Commands []struct{ Name, Help, Syntax string }
	}
	r := e.do("GET", base+"/commands?help=1", nil, nil, c)
	if r.Code != 200 || json.Unmarshal(r.Body, &got) != nil || len(got.Commands) != 2 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if k := got.Commands[0]; k.Name != "kick" || k.Help != "usage text" || k.Syntax != "Kick <pid> [reason]" {
		t.Fatalf("%+v", k)
	}
	if k := got.Commands[1]; k.Name != "changemap" || k.Help != "Changes the map." || k.Syntax != "" {
		t.Fatalf("%+v", k)
	}
	// cached: a second call sends no more Help commands
	helps := func() (n int) { // the server's own polling sends commands too: count only Help
		for _, c := range e.rcon.Commands() {
			if strings.HasPrefix(c, "Help") {
				n++
			}
		}
		return n
	}
	n := helps()
	e.do("GET", base+"/commands?help=1", nil, nil, c)
	if m := helps(); m != n {
		t.Fatalf("help not cached: %d new Help commands", m-n)
	}
}

func TestBansPaging(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.login()
	for i := 1; i <= 5; i++ {
		if r := e.do("POST", "/api/bans", map[string]any{"name": "N" + itoa(int64(i)), "hwid": "H" + itoa(int64(i)), "reason": "r"}, nil, c); r.Code != 201 {
			t.Fatalf("%d %s", r.Code, r.Body)
		}
	}
	page := func(qs string) ([]bans.Ban, string) {
		r := e.do("GET", "/api/bans"+qs, nil, nil, c)
		var l []bans.Ban
		if r.Code != 200 || json.Unmarshal(r.Body, &l) != nil {
			t.Fatalf("%s: %d %s", qs, r.Code, r.Body)
		}
		return l, r.H.Get("X-Total-Count")
	}
	if l, tot := page(""); len(l) != 5 || tot != "5" || l[0].Name != "N5" {
		t.Fatalf("default: %d %s", len(l), tot)
	}
	if l, tot := page("?limit=2&offset=2"); len(l) != 2 || tot != "5" || l[0].Name != "N3" || l[1].Name != "N2" {
		t.Fatalf("middle: %+v %s", l, tot)
	}
	if l, tot := page("?limit=2&offset=4"); len(l) != 1 || tot != "5" || l[0].Name != "N1" {
		t.Fatalf("last: %+v %s", l, tot)
	}
	if l, tot := page("?limit=2&offset=99"); len(l) != 0 || tot != "5" {
		t.Fatalf("beyond the end: %+v %s", l, tot)
	}
	if l, tot := page("?q=n3&limit=1"); len(l) != 1 || tot != "1" {
		t.Fatalf("filter: %+v %s", l, tot)
	}
	if l, tot := page("?serverId=*"); len(l) != 5 || tot != "5" {
		t.Fatalf("serverId=* lists the all-server bans: %d %s", len(l), tot)
	}
	if _, tot := page("?serverId=nope"); tot != "0" {
		t.Fatalf("a server with no own bans: %s", tot)
	}
	if l, _ := page("?limit=0&offset=-4"); len(l) != 5 {
		t.Fatalf("bad numbers fall back to defaults: %d", len(l))
	}
}

func TestHistoryPaging(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.login()
	id := e.addServer(c)
	t0 := time.Date(2026, 12, 19, 7, 0, 0, 0, time.UTC)
	for i := 0; i < 260; i++ {
		e.hist.Track(id, gamelog.Event{Kind: gamelog.KindEnter, PlayerID: itoa(int64(i)), Name: "Gen_" + itoa(int64(i)), IP: "9.9.9.9"}, t0.Add(time.Duration(i)*time.Second))
	}
	for _, path := range []string{"/api/history", "/api/servers/" + id + "/history"} {
		r := e.do("GET", path+"?q=gen_", nil, nil, c)
		var l []history.Session
		json.Unmarshal(r.Body, &l)
		if len(l) != 50 || r.H.Get("X-Total-Count") != "260" || l[0].PlayerID != "259" {
			t.Fatalf("%s: default limit 50, total 260, newest first: %d %s", path, len(l), r.H.Get("X-Total-Count"))
		}
	}
	r := e.do("GET", "/api/history?q=gen_&limit=1000&offset=250", nil, nil, c)
	var l []history.Session
	json.Unmarshal(r.Body, &l)
	if len(l) != 10 || r.H.Get("X-Total-Count") != "260" {
		t.Fatalf("limit capped, tail page: %d", len(l))
	}
	r = e.do("GET", "/api/history?q=gen_&limit=1000", nil, nil, c)
	json.Unmarshal(r.Body, &l)
	if len(l) != 200 {
		t.Fatalf("max limit 200: %d", len(l))
	}
	// LIKE wildcards stay literal
	if r := e.do("GET", "/api/history?q=gen%25", nil, nil, c); r.H.Get("X-Total-Count") != "0" {
		t.Fatalf("%% is literal: %s", r.H.Get("X-Total-Count"))
	}
}

func TestBanPlayerIdentifiers(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.login()
	id := e.addServer(c)
	url := "/api/servers/" + id + "/players/5/ban"
	body := func(ids any) map[string]any {
		return map[string]any{"playerName": "Anna", "reason": "x", "identifiers": ids}
	}
	if r := e.do("POST", url, body([]string{"bogus"}), nil, c); r.Code != 400 || errCode(r.Body) != "bad_request" {
		t.Fatalf("unknown identifier: %d %s", r.Code, r.Body)
	}
	if r := e.do("POST", url, body([]string{}), nil, c); r.Code != 400 || errCode(r.Body) != "no_identifier" {
		t.Fatalf("empty set: %d %s", r.Code, r.Body)
	}
	if r := e.do("POST", url, body([]string{"hwid", "steamId"}), nil, c); r.Code != 400 || errCode(r.Body) != "no_identifier" {
		t.Fatalf("chosen but unknown: %d %s", r.Code, r.Body)
	}
	// matchIp alone does not widen the chosen set
	r := e.do("POST", url, map[string]any{"playerName": "Anna", "reason": "x", "matchIp": true, "identifiers": []string{"hwid"}}, nil, c)
	if r.Code != 400 || errCode(r.Body) != "no_identifier" {
		t.Fatalf("matchIp is ignored when identifiers are sent: %d %s", r.Code, r.Body)
	}
	r = e.do("POST", url, body([]string{"ip"}), nil, c)
	var b bans.Ban
	json.Unmarshal(r.Body, &b)
	if r.Code != 201 || b.IP != "10.0.0.5" || !b.MatchIP || b.HWID != "" {
		t.Fatalf("ip chosen implies matchIp: %d %s", r.Code, r.Body)
	}
}

func TestManifestContentType(t *testing.T) {
	t.Parallel()
	s := &Server{d: Deps{UI: fstest.MapFS{"index.html": {Data: []byte("x")}, "manifest.webmanifest": {Data: []byte("{}")}}}}
	w := httptest.NewRecorder()
	s.serveUI(w, httptest.NewRequest("GET", "/manifest.webmanifest", nil))
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/manifest+json" {
		t.Fatalf("%d %q", w.Code, w.Header().Get("Content-Type"))
	}
}
