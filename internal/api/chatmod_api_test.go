// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/auth"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/chatmod"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/chatmod/chatmodtest"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/gamelog"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/secretbox"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// The values the tests look for in answers they must never be in: they are odd on purpose.
const (
	chatKey   = "chat-key-must-not-leak-4711"
	chatKeyB  = "second-key-must-not-leak-4712"
	scoreAbu  = 0.8731
	scoreSpam = 0.1234
	modelName = "model-zeta"
	langCode  = "xq"
)

type chatEnv struct {
	*testEnv
	svc    *chatmod.Service
	fake   *chatmodtest.Server
	clock  *chatClock
	roster []chatmod.Player
}

// withChat builds the service against a fake service and hands it to the API. Nothing runs by itself: the tests drive the
// intake and the sender step by step, so nothing sleeps.
func (e *testEnv) withChat() *chatEnv {
	e.t.Helper()
	box, err := secretbox.NewFromKey(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		e.t.Fatal(err)
	}
	clock := &chatClock{t: time.Now().UTC().Truncate(time.Second)}
	svc, err := chatmod.New(chatmod.Options{DB: e.st, Box: box, Keyer: e.keys, Clock: clock.Now})
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(svc.Close)
	fake := chatmodtest.New(map[string]string{chatKey: "panel-a", chatKeyB: "panel-b"})
	e.t.Cleanup(fake.Close)
	fake.Scorer = func(c chatmodtest.Check) chatmodtest.Verdict {
		for _, m := range c.Messages {
			if m.Target && strings.Contains(m.Text, "flagme") {
				return chatmodtest.Verdict{Abuse: scoreAbu, AbuseThreshold: 0.5, Spam: scoreSpam, SpamThresh: 0.5, Review: "flagged", Language: langCode, Model: modelName}
			}
		}
		return chatmodtest.Verdict{Abuse: 0.0417, AbuseThreshold: 0.5, Spam: 0.0203, SpamThresh: 0.5, Language: langCode, Model: modelName}
	}
	e.srv.d.Chat = svc
	return &chatEnv{testEnv: e, svc: svc, fake: fake, clock: clock, roster: []chatmod.Player{
		{ID: "1", Name: "Mallow", Team: "GDI", UUID: "uuid-mallow-1"},
		{ID: "2", Name: "Nettle", Team: "Nod", UUID: "uuid-nettle-2"},
	}}
}

// on switches the service on against the fake, as the settings page would.
func (c *chatEnv) on() {
	c.t.Helper()
	k := chatKey
	if err := c.svc.Save(chatmod.SaveInput{Enabled: true, URL: c.fake.URL, Key: &k}); err != nil {
		c.t.Fatal(err)
	}
}

func (c *chatEnv) pump() {
	c.t.Helper()
	for i := 0; c.svc.Step(context.Background()); i++ {
		if i > 500 {
			c.t.Fatal("the sender does not stop")
		}
	}
}

// clock is the time of the service in a test: it moves when the test says so.
type chatClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *chatClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *chatClock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// say takes one message of a player (by number) in and returns its check id.
func (c *chatEnv) say(server, who, text string) string {
	c.t.Helper()
	var p chatmod.Player
	for _, q := range c.roster {
		if q.ID == who {
			p = q
		}
	}
	id := c.svc.Observe(chatmod.Snapshot{ServerID: server, At: c.clock.Now(), Channel: gamelog.ChannelAll, Team: p.Team, PlayerID: p.ID, Name: p.Name, Text: text, Players: c.roster})
	if id == "" {
		c.t.Fatal("the message was not taken in")
	}
	c.svc.Sync()
	return id
}

// finish lets the conversation end (nobody writes for a while) and sends what is ready.
func (c *chatEnv) finish() {
	c.t.Helper()
	c.clock.add(6 * time.Minute)
	c.svc.Sync()
	c.pump()
}

// check takes in a message of Mallow, alone in its conversation, and returns the id of its check. It is sent and answered when
// send is set; else it waits for the end of its conversation.
func (c *chatEnv) check(server, text string, send bool) string {
	c.t.Helper()
	c.clock.add(20 * time.Minute)
	id := c.say(server, "1", text)
	if send {
		c.finish()
	}
	return id
}

func (e *testEnv) getJSON(path, cookie string, code int) m {
	e.t.Helper()
	return jm(e.t, e.expect(e.do("GET", path, nil, nil, cookie), code, ""))
}

// customUser makes a user with a custom role (perms, on scope).
func (e *testEnv) customUser(name string, perms []rbac.Perm, sc rbac.Scope) string {
	e.t.Helper()
	if err := e.rbac.PutRole(rbac.Role{ID: "r_" + name, Name: name, Perms: perms}); err != nil {
		e.t.Fatal(err)
	}
	return e.newUser(name, "r_"+name, sc)
}

func serversScope(ids ...string) rbac.Scope { return rbac.Scope{Kind: rbac.ScopeServers, Servers: ids} }

// ---- permissions ----

func TestChatRoutesNeedTheirPermissionsAndScopes(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.withChat()
	c.on()
	admin := e.login()
	a, b := e.addNamed(admin, "Alpha", nil), e.addNamed(admin, "Bravo", nil)
	checkA := c.check(a, "hello a", true)
	checkB := c.check(b, "hello b", true)

	modAll := e.newUser("modall", rbac.RoleModerator, rbac.AllScope)
	modA := e.newUser("moda", rbac.RoleModerator, serversScope(a))
	viewer := e.newUser("viewer", rbac.RoleViewer, rbac.AllScope)
	adminRole := e.newUser("adm", rbac.RoleAdmin, rbac.AllScope)
	// chat.review is held, log.view only elsewhere: it counts nowhere
	noLog := e.customUser("nolog", []rbac.Perm{rbac.ServersView, rbac.ChatReview}, rbac.AllScope)
	nobody := e.newUser("nobody", "", rbac.AllScope)

	settings := []struct {
		method, path string
		body         any
	}{
		{"GET", "/api/chat-moderation", nil},
		{"PUT", "/api/chat-moderation", m{"enabled": true, "url": c.fake.URL}},
		{"POST", "/api/chat-moderation/test", m{}},
		{"POST", "/api/chat-moderation/resend", m{"since": "2026-01-01T00:00:00Z"}},
		{"POST", "/api/chat-moderation/discard", nil},
	}
	for _, r := range settings {
		// settings.manage is global: not even Admin holds it, and a Super admin does
		for name, ck := range map[string]string{"moderator": modAll, "viewer": viewer, "admin role": adminRole, "nobody": nobody} {
			e.expect(e.do(r.method, r.path, r.body, nil, ck), 403, "forbidden")
			_ = name
		}
		e.expect(e.do(r.method, r.path, r.body, nil, ""), 401, "")
	}
	e.expect(e.do("GET", "/api/chat-moderation", nil, nil, admin), 200, "")

	// the list: only the servers with chat.review (and log.view)
	ids := func(cookie, q string) []string {
		o := e.getJSON("/api/chat-reviews?view=other"+q, cookie, 200)
		var out []string
		for _, it := range o["items"].([]any) {
			out = append(out, it.(m)["id"].(string))
		}
		return out
	}
	if got := ids(modAll, ""); len(got) != 2 {
		t.Fatalf("moderator on all: %v", got)
	}
	if got := ids(modA, ""); len(got) != 1 || got[0] != checkA {
		t.Fatalf("moderator on a: %v", got)
	}
	if got := ids(admin, "&server="+b); len(got) != 1 || got[0] != checkB {
		t.Fatalf("server filter: %v", got)
	}
	// totals and the open count follow the same servers
	o := e.getJSON("/api/chat-reviews?view=other", modA, 200)
	if o["total"].(float64) != 1 {
		t.Fatalf("total of a scoped list: %v", o)
	}
	// no chat.review anywhere: 403; a server the account does not see: 404; one it sees but may not review: 403
	for _, ck := range []string{viewer, noLog, nobody} {
		e.expect(e.do("GET", "/api/chat-reviews", nil, nil, ck), 403, "forbidden")
	}
	e.expect(e.do("GET", "/api/chat-reviews", nil, nil, ""), 401, "")
	e.expect(e.do("GET", "/api/chat-reviews?server="+b, nil, nil, modA), 404, "not_found")
	e.expect(e.do("GET", "/api/chat-reviews?server=nope", nil, nil, modA), 404, "not_found")
	seeBOnly := e.customUser("seeb", []rbac.Perm{rbac.ServersView, rbac.LogView}, serversScope(b))
	if e.do("GET", "/api/chat-reviews", nil, nil, seeBOnly).Code != 403 {
		t.Fatal("log.view without chat.review lists")
	}
	mixed := e.customUser("mixed", []rbac.Perm{rbac.ServersView, rbac.LogView, rbac.ChatReview}, serversScope(a))
	e.expect(e.do("GET", "/api/chat-reviews?server="+b, nil, nil, mixed), 404, "not_found") // servers.view is not held on b

	// verdicts
	put := func(cookie, server, check string) resp {
		return e.do("PUT", "/api/servers/"+server+"/chat-reviews/"+check, m{"verdict": "neither"}, nil, cookie)
	}
	e.expect(put("", a, checkA), 401, "")
	e.expect(put(viewer, a, checkA), 403, "forbidden")
	e.expect(put(noLog, a, checkA), 403, "forbidden")
	e.expect(put(modA, b, checkB), 404, "not_found")         // the server is not even visible
	e.expect(put(modA, "nope", checkA), 404, "not_found")    // no such server
	e.expect(put(modA, a, checkB), 404, "check_not_found")   // a check of another server is not found through this one
	e.expect(put(modAll, a, checkB), 404, "check_not_found") // ... not even with rights on both
	e.expect(put(modA, a, "00000000-0000-4000-8000-000000000000"), 404, "check_not_found")
	e.expect(put(modA, a, checkA), 200, "")
	e.expect(put(adminRole, b, checkB), 200, "")
	// the account that sees b and may read its log, but not review it
	e.expect(put(seeBOnly, b, checkB), 403, "forbidden")
}

func TestChatRoutesAnswer404WithoutTheService(t *testing.T) {
	t.Parallel()
	e := setup(t)
	admin := e.login()
	for _, r := range []struct{ method, path string }{{"GET", "/api/chat-moderation"}, {"POST", "/api/chat-moderation/discard"}, {"GET", "/api/chat-reviews"}} {
		e.expect(e.do(r.method, r.path, nil, nil, admin), 404, "not_found")
	}
	if me := e.getJSON("/api/auth/me", admin, 200); me["chatModeration"] != false {
		t.Fatalf("%v", me)
	}
}

// ---- no scores before a verdict ----

func TestScoresAndReasonLeaveOnlyWithAVerdict(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.withChat()
	c.on()
	admin := e.login()
	srv := e.addNamed(admin, "Alpha", nil)
	flagged := c.check(srv, "flagme please", true)
	plain := c.check(srv, "good morning", true)
	waiting := c.check(srv, "not sent yet", false)
	mod := e.newUser("mod", rbac.RoleModerator, rbac.AllScope)

	secrets := []string{"0.8731", "0.1234", "0.0417", "0.0203", modelName, `"language"`, `"abuse"`, `"spam"`, `"threshold"`, `"review"`, `"flagged"`, langCode}
	noLeak := func(what string, r resp) {
		t.Helper()
		all := string(r.Body) + fmt.Sprint(r.H)
		for _, s := range secrets {
			if strings.Contains(all, s) {
				t.Fatalf("%s: %q leaves before a verdict: %s %v", what, s, r.Body, r.H)
			}
		}
	}
	paths := []string{"/api/chat-reviews", "/api/chat-reviews?view=open", "/api/chat-reviews?view=other", "/api/chat-reviews?view=done",
		"/api/chat-reviews?view=other&limit=1&offset=1", "/api/chat-reviews?server=" + srv + "&view=open"}
	for _, ck := range []string{mod, admin} {
		for _, p := range paths {
			noLeak(p, e.expect(e.do("GET", p, nil, nil, ck), 200, ""))
		}
	}
	// the views are what they are: the flagged one is "open", the others "other"; nothing says more
	open := e.getJSON("/api/chat-reviews?view=open", mod, 200)
	items := open["items"].([]any)
	if len(items) != 1 || items[0].(m)["id"] != flagged || open["total"].(float64) != 1 || open["open"].(float64) != 1 {
		t.Fatalf("open view: %v", open)
	}
	it := items[0].(m)
	if it["result"] != nil || it["verdict"] != nil || it["state"] != "scored" || it["serverId"] != srv || it["channel"] != "all" {
		t.Fatalf("item: %v", it)
	}
	msgs := it["messages"].([]any)
	first := msgs[0].(m)
	if len(msgs) != 1 || first["name"] != "Mallow" || first["text"] != "flagme please" || first["target"] != true || first["team"] != "GDI" || first["seconds"] != 0.0 {
		t.Fatalf("messages: %v", msgs)
	}
	if other := e.getJSON("/api/chat-reviews?view=other", mod, 200); other["total"].(float64) != 1 || other["items"].([]any)[0].(m)["id"] != plain || other["open"].(float64) != 1 {
		t.Fatalf("other view: %v", other)
	}
	// an unsent check is not in a list at all
	for _, v := range []string{"open", "other", "done"} {
		if strings.Contains(string(e.do("GET", "/api/chat-reviews?view="+v, nil, nil, mod).Body), waiting) {
			t.Fatalf("the unsent check is listed in %s", v)
		}
	}

	// a verdict on the flagged one: the answer is the item, now with what the service said
	r := e.expect(e.do("PUT", "/api/servers/"+srv+"/chat-reviews/"+flagged, m{"verdict": "abuse"}, nil, mod), 200, "")
	got := jm(t, r)
	res := got["result"].(m)
	if got["verdict"] != "abuse" || got["verdictBy"] != "mod" || got["verdictAt"] == nil || got["verdictState"] != "queued" ||
		res["review"] != "flagged" || res["language"] != langCode || res["model"] != modelName ||
		res["abuse"].(m)["score"] != scoreAbu || res["abuse"].(m)["flagged"] != true || res["spam"].(m)["score"] != scoreSpam {
		t.Fatalf("after the verdict: %v", got)
	}
	// ... and the same item in the "done" view, still nothing for the others
	done := e.getJSON("/api/chat-reviews?view=done", mod, 200)
	if done["total"].(float64) != 1 || done["items"].([]any)[0].(m)["result"] == nil || done["open"].(float64) != 0 {
		t.Fatalf("done view: %v", done)
	}
	noLeak("open after the verdict", e.expect(e.do("GET", "/api/chat-reviews?view=open", nil, nil, mod), 200, ""))
	other := e.expect(e.do("GET", "/api/chat-reviews?view=other", nil, nil, mod), 200, "")
	if strings.Contains(string(other.Body), "0.8731") || strings.Contains(string(other.Body), "model-zeta") {
		t.Fatalf("the verdict of one check opened another: %s", other.Body)
	}

	// a verdict on a check that has not been sent yet is accepted; result stays null and the state says why
	w := jm(t, e.expect(e.do("PUT", "/api/servers/"+srv+"/chat-reviews/"+waiting, m{"verdict": "spam"}, nil, mod), 200, ""))
	if w["verdict"] != "spam" || w["result"] != nil || (w["state"] != "ready" && w["state"] != "waiting") || w["verdictState"] != "queued" {
		t.Fatalf("verdict on an unsent check: %v", w)
	}
	if w["state"] != "waiting" {
		t.Fatalf("the check was not waiting: %v", w)
	}
	// the conversation ends, the service answers, the verdict goes out and the item has its result
	c.finish()
	w = jm(t, e.expect(e.do("PUT", "/api/servers/"+srv+"/chat-reviews/"+waiting, m{"verdict": "unsure"}, nil, mod), 200, ""))
	if w["state"] != "scored" || w["result"] == nil || w["verdict"] != "unsure" {
		t.Fatalf("after the answer: %v", w)
	}
	// changing a verdict works, and a verdict that is not one is refused
	w = jm(t, e.expect(e.do("PUT", "/api/servers/"+srv+"/chat-reviews/"+waiting, m{"verdict": "neither"}, nil, mod), 200, ""))
	if w["verdict"] != "neither" {
		t.Fatalf("changed: %v", w)
	}
	for _, bad := range []any{"", "banned", "ABUSE", 5, nil} {
		r := e.expect(e.do("PUT", "/api/servers/"+srv+"/chat-reviews/"+waiting, m{"verdict": bad}, nil, mod), 400, "bad_request")
		if _, isText := bad.(string); isText && !strings.Contains(string(r.Body), `"field":"verdict"`) {
			t.Fatalf("%s", r.Body)
		}
	}
	c.pump()
	if v := c.fake.Verdicts("panel-a")[waiting]; v != "neither" {
		t.Fatalf("the service holds %q", v)
	}
}

// ---- the key ----

func TestTheKeyIsNeverReturnedLoggedOrAudited(t *testing.T) {
	// not parallel: it reads the program log
	e := setup(t)
	c := e.withChat()
	var logged bytes.Buffer
	before := log.Writer()
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(before) })
	admin := e.login()
	srv := e.addNamed(admin, "Alpha", nil)

	var answers [][]byte
	keep := func(r resp) resp { answers = append(answers, r.Body, []byte(fmt.Sprint(r.H))); return r }
	keep(e.expect(e.do("GET", "/api/chat-moderation", nil, nil, admin), 200, ""))
	r := keep(e.expect(e.do("PUT", "/api/chat-moderation", m{"enabled": true, "url": c.fake.URL, "key": chatKey}, nil, admin), 200, ""))
	put := jm(t, r)
	if put["enabled"] != true || put["keySet"] != true || put["url"] != c.fake.URL || put["state"] == nil {
		t.Fatalf("%v", put)
	}
	if _, ok := put["key"]; ok {
		t.Fatalf("the key is returned: %v", put)
	}
	keep(e.expect(e.do("GET", "/api/chat-moderation", nil, nil, admin), 200, ""))
	test := jm(t, keep(e.expect(e.do("POST", "/api/chat-moderation/test", m{}, nil, admin), 200, "")))
	if test["ok"] != true || test["contextReady"] != true || test["error"] != nil {
		t.Fatalf("test: %v", test)
	}
	keep(e.expect(e.do("POST", "/api/chat-moderation/test", m{"url": c.fake.URL, "key": chatKey}, nil, admin), 200, ""))
	keep(e.expect(e.do("PUT", "/api/chat-moderation", m{"enabled": true, "url": c.fake.URL, "key": chatKeyB}, nil, admin), 200, "")) // replaced
	// errors do not echo it either
	keep(e.expect(e.do("PUT", "/api/chat-moderation", m{"enabled": true, "url": "ftp://" + chatKey, "key": chatKey}, nil, admin), 400, "bad_request"))
	keep(e.expect(e.do("PUT", "/api/chat-moderation", m{"enabled": true, "url": c.fake.URL, "key": chatKey + " with space"}, nil, admin), 400, "bad_request"))
	keep(e.expect(e.do("PUT", "/api/chat-moderation", m{"enabled": true, "url": c.fake.URL, "key": chatKey + strings.Repeat("x", 600)}, nil, admin), 400, "bad_request"))
	// the sender works with it and stores what the service says
	c.check(srv, "flagme once", true)
	keep(e.expect(e.do("GET", "/api/chat-reviews", nil, nil, admin), 200, ""))
	// a discarded check is deleted at the service: until that happened the address and the key stay
	e.expect(e.do("POST", "/api/chat-moderation/discard", nil, nil, admin), 200, "")
	keep(e.expect(e.do("PUT", "/api/chat-moderation", m{"enabled": false, "url": ""}, nil, admin), 409, "deletions_pending"))
	keep(e.expect(e.do("PUT", "/api/chat-moderation", m{"enabled": false, "url": c.fake.URL, "key": ""}, nil, admin), 409, "deletions_pending"))
	c.pump()
	if len(c.fake.Stored("panel-b")) != 0 {
		t.Fatalf("the deletion did not reach the service: %v", c.fake.Stored("panel-b"))
	}

	e.audit.Flush()
	rows, err := e.st.DB.Query(`SELECT actor, server_id, action, target, detail FROM audit`)
	if err != nil {
		t.Fatal(err)
	}
	var dump strings.Builder
	for rows.Next() {
		var a, s, ac, tg, d string
		rows.Scan(&a, &s, &ac, &tg, &d)
		fmt.Fprintln(&dump, a, s, ac, tg, d)
	}
	rows.Close()
	for _, where := range []string{dump.String(), logged.String(), string(bytes.Join(answers, []byte{'\n'}))} {
		for _, k := range []string{chatKey, chatKeyB} {
			if strings.Contains(where, k) {
				t.Fatalf("the key %q is in: %.600s", k, where)
			}
		}
	}
	// the settings table holds it sealed only
	var raw string
	e.st.DB.QueryRow(`SELECT value FROM settings WHERE key=?`, chatmod.KeySetting).Scan(&raw)
	if raw == "" || strings.Contains(raw, chatKey) || strings.Contains(raw, chatKeyB) {
		t.Fatalf("stored key: %q", raw)
	}
	// the rows say what changed and where the key goes (the host), not the key
	var detail string
	e.st.DB.QueryRow(`SELECT detail FROM audit WHERE action=? ORDER BY id LIMIT 1`, audit.ChatModerationUpdate).Scan(&detail)
	host := strings.TrimPrefix(c.fake.URL, "http://")
	if detail != "enabled=true host="+host+" key=set" {
		t.Fatalf("audit detail: %q", detail)
	}
	if got := e.auditRows(audit.ChatModerationUpdate); len(got) != 2 || got[0].Detail != "key=replaced" {
		t.Fatalf("rows: %+v", got)
	}
}

func TestAnotherOriginNeedsTheKeyAndTheStoredKeyNeverGoesThere(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.withChat()
	c.on()
	admin := e.login()
	elsewhere := chatmodtest.New(map[string]string{chatKey: "panel-a", chatKeyB: "panel-b"})
	t.Cleanup(elsewhere.Close)
	other := elsewhere.URL
	calls := func() int { return len(elsewhere.Calls()) }

	// the address changes, the key does not come with it
	e.expect(e.do("PUT", "/api/chat-moderation", m{"enabled": true, "url": other}, nil, admin), 409, "key_needed")
	e.expect(e.do("POST", "/api/chat-moderation/test", m{"url": other}, nil, admin), 409, "key_needed")
	e.expect(e.do("PUT", "/api/chat-moderation", m{"enabled": true, "url": other, "key": nil}, nil, admin), 409, "key_needed")
	if calls() != 0 {
		t.Fatalf("the stored key went to another host: %v", elsewhere.Calls())
	}
	if s, _ := c.svc.Settings(); s.URL != c.fake.URL {
		t.Fatalf("the refused save changed the address: %q", s.URL)
	}
	// another spelling of the same origin is no change of origin (and needs no key)
	same := c.fake.URL + "/"
	e.expect(e.do("PUT", "/api/chat-moderation", m{"enabled": true, "url": same}, nil, admin), 200, "")
	// with the key it works, and the test goes to the new place with the typed key only
	e.expect(e.do("POST", "/api/chat-moderation/test", m{"url": other, "key": chatKeyB}, nil, admin), 200, "")
	if got := elsewhere.Calls(); len(got) != 1 || got[0].Auth != "Bearer "+chatKeyB {
		t.Fatalf("calls: %+v", got)
	}
	// outstanding deletions hold the address, the key and the name of the service
	if err := chatmod.QueueCheckDeletion(e.st.DB, "11111111-1111-4111-8111-111111111111", time.Now()); err != nil {
		t.Fatal(err)
	}
	r := e.expect(e.do("PUT", "/api/chat-moderation", m{"enabled": true, "url": other, "key": chatKeyB}, nil, admin), 409, "deletions_pending")
	if strings.Contains(string(r.Body), chatKeyB) {
		t.Fatal("echo")
	}
	e.expect(e.do("PUT", "/api/chat-moderation", m{"enabled": false, "url": "", "key": chatKey}, nil, admin), 409, "deletions_pending")
	// the same key and address are not touched by it
	e.expect(e.do("PUT", "/api/chat-moderation", m{"enabled": false, "url": c.fake.URL}, nil, admin), 200, "")
	// no deletions: the origin may change now
	e.st.DB.Exec(`DELETE FROM chat_deletions`)
	e.expect(e.do("PUT", "/api/chat-moderation", m{"enabled": true, "url": other, "key": chatKeyB}, nil, admin), 200, "")
	if s, set := c.svc.Settings(); s.URL != other || !set {
		t.Fatalf("%+v", s)
	}
}

func TestSavingNeedsWhatTheSettingNeeds(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.withChat()
	admin := e.login()
	put := func(body m) resp { return e.do("PUT", "/api/chat-moderation", body, nil, admin) }
	field := func(r resp, want string) {
		t.Helper()
		e.expect(r, 400, "bad_request")
		if !strings.Contains(string(r.Body), `"field":"`+want+`"`) {
			t.Fatalf("want field %s: %s", want, r.Body)
		}
	}
	field(put(m{"url": c.fake.URL}), "enabled")
	field(put(m{"enabled": true}), "url")
	e.expect(put(m{"enabled": "yes", "url": ""}), 400, "bad_request")
	for _, bad := range []string{"http://example.org", "ftp://127.0.0.1", "https://user:pw@example.org", "https://example.org/?q=1", "https://example.org/#x", "not an address", "https:///x", strings.Repeat("a", 3000)} {
		field(put(m{"enabled": false, "url": bad}), "url")
	}
	field(put(m{"enabled": false, "url": "", "key": strings.Repeat("k", 513)}), "key")
	field(put(m{"enabled": false, "url": "", "key": "a\tb"}), "key")
	field(put(m{"enabled": false, "url": "", "key": "ключ"}), "key")
	// on without an address or a key
	e.expect(put(m{"enabled": true, "url": ""}), 409, "incomplete")
	e.expect(put(m{"enabled": true, "url": c.fake.URL}), 409, "incomplete")
	e.expect(put(m{"enabled": false, "url": c.fake.URL}), 409, "key_needed")
	e.expect(put(m{"enabled": true, "url": "https://svc.example.org:8443/api", "key": chatKey}), 200, "")
	st := e.getJSON("/api/chat-moderation", admin, 200)
	if st["url"] != "https://svc.example.org:8443/api" || st["enabled"] != true || st["keySet"] != true {
		t.Fatalf("%v", st)
	}
	// off, address and key stay
	st = jm(t, e.expect(put(m{"enabled": false, "url": "https://svc.example.org:8443/api"}), 200, ""))
	if st["enabled"] != false || st["keySet"] != true || st["state"] != "off" {
		t.Fatalf("%v", st)
	}
	// the key can be removed when nothing is outstanding; then it cannot be switched on again
	st = jm(t, e.expect(put(m{"enabled": false, "url": "https://svc.example.org:8443/api", "key": ""}), 200, ""))
	if st["keySet"] != false {
		t.Fatalf("%v", st)
	}
	e.expect(put(m{"enabled": true, "url": "https://svc.example.org:8443/api"}), 409, "incomplete")
	// the shape of the answer
	for _, k := range []string{"enabled", "url", "keySet", "state", "stateSince", "dropped", "skipped", "waiting", "open", "deletions"} {
		if _, ok := st[k]; !ok {
			t.Fatalf("missing %s: %v", k, st)
		}
	}
	del := st["deletions"].(m)
	if del["pending"].(float64) != 0 || len(del["refused"].([]any)) != 0 {
		t.Fatalf("%v", del)
	}
}

func TestTheConnectionTestAnswersWithCodesOnly(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.withChat()
	c.on()
	c.pump() // the first request learns the name of the service
	admin := e.login()
	test := func(body m) m {
		return jm(t, e.expect(e.do("POST", "/api/chat-moderation/test", body, nil, admin), 200, ""))
	}
	if r := test(m{}); r["ok"] != true || r["contextReady"] != true || r["error"] != nil {
		t.Fatalf("%v", r)
	}
	c.fake.ContextReady = false
	if r := test(m{}); r["ok"] != true || r["contextReady"] != false || r["error"] != "context_not_ready" {
		t.Fatalf("%v", r)
	}
	c.fake.ContextReady = true
	const words = "SERVICE-TEXT-THAT-MUST-NOT-LEAK"
	cases := []struct {
		reply chatmodtest.Reply
		code  string
	}{
		{chatmodtest.Reply{Status: 401, Body: `{"error":"` + words + `","code":"unauthorized"}`}, "unauthorized"},
		{chatmodtest.Reply{Status: 404, Body: `{"error":"` + words + `"}`}, "wrong_address"},
		{chatmodtest.Reply{Status: 200, Body: `<html>` + words + `</html>`}, "wrong_address"},
		{chatmodtest.Reply{Status: 302, Header: map[string]string{"Location": "https://elsewhere.example/"}}, "wrong_address"},
		{chatmodtest.Reply{Status: 429, Body: `{"error":"` + words + `"}`}, "rate_limited"},
		{chatmodtest.Reply{Status: 500, Body: `{"error":"` + words + `","code":"internal"}`}, "service_error"},
		{chatmodtest.Reply{Status: 503, Body: `{"error":"` + words + `","code":"busy"}`}, "service_error"},
		{chatmodtest.Reply{Status: 418, Body: words}, "unexpected_answer"},
	}
	for _, tc := range cases {
		c.fake.Enqueue(tc.reply)
		r := e.expect(e.do("POST", "/api/chat-moderation/test", m{}, nil, admin), 200, "")
		o := jm(t, r)
		if o["ok"] != false || o["error"] != tc.code || strings.Contains(string(r.Body), words) {
			t.Fatalf("%d: %s", tc.reply.Status, r.Body)
		}
	}
	// a key the service does not know
	if r := test(m{"key": "a-key-nobody-knows"}); r["ok"] != false || r["error"] != "unauthorized" {
		t.Fatalf("%v", r)
	}
	// nobody there
	gone := httptest.NewServer(http.NotFoundHandler())
	url := gone.URL
	gone.Close()
	if r := test(m{"url": url, "key": chatKey}); r["ok"] != false || r["error"] != "no_connection" {
		t.Fatalf("%v", r)
	}
	// another name than the checks were sent under
	c.fake.ClientName = "somebody-else"
	if r := test(m{}); r["ok"] != true || r["error"] != "other_client" {
		t.Fatalf("%v", r)
	}
	// bad input is an error, not an answer
	e.expect(e.do("POST", "/api/chat-moderation/test", m{"url": "http://example.org", "key": "x"}, nil, admin), 400, "bad_request")
	e.expect(e.do("POST", "/api/chat-moderation/test", m{"key": "has space"}, nil, admin), 400, "bad_request")
}

func TestSavingNeedsAFreshLoginWhateverItChanges(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.withChat()
	clock := e.skewClock()
	admin := e.login()
	e.expect(e.do("PUT", "/api/chat-moderation", m{"enabled": true, "url": c.fake.URL, "key": chatKey}, nil, admin), 200, "") // fresh after the login
	clock.add(auth.FreshTTL + time.Minute)

	stale := func(method, path string, body any) {
		t.Helper()
		e.expect(e.do(method, path, body, nil, admin), 428, "reauth_required")
	}
	stale("PUT", "/api/chat-moderation", m{"enabled": true, "url": c.fake.URL, "key": chatKeyB})
	stale("PUT", "/api/chat-moderation", m{"enabled": true, "url": c.fake.URL, "key": ""})
	stale("PUT", "/api/chat-moderation", m{"enabled": true, "url": "https://svc.example.org", "key": chatKeyB})
	stale("PUT", "/api/chat-moderation", m{"enabled": true, "url": ""})
	stale("PUT", "/api/chat-moderation", m{"enabled": true, "url": c.fake.URL + "/prefix"}) // the stored key to another path
	stale("POST", "/api/chat-moderation/test", m{"key": chatKey})
	stale("POST", "/api/chat-moderation/test", m{"url": "https://svc.example.org", "key": chatKey})
	stale("POST", "/api/chat-moderation/test", m{"url": c.fake.URL + "/prefix"})
	if s, _ := c.svc.Settings(); s.URL != c.fake.URL || !s.Enabled {
		t.Fatalf("a refused change was applied: %+v", s)
	}
	// the switch alone and a save that changes nothing need it as well; reading and the test of the stored key do not
	stale("PUT", "/api/chat-moderation", m{"enabled": false, "url": c.fake.URL})
	stale("PUT", "/api/chat-moderation", m{"enabled": true, "url": c.fake.URL + "/"})
	if s, _ := c.svc.Settings(); !s.Enabled {
		t.Fatalf("a refused change was applied: %+v", s)
	}
	e.expect(e.do("POST", "/api/chat-moderation/test", m{}, nil, admin), 200, "")
	e.expect(e.do("POST", "/api/chat-moderation/test", m{"url": c.fake.URL}, nil, admin), 200, "")
	e.expect(e.do("GET", "/api/chat-moderation", nil, nil, admin), 200, "")
	// a fresh login again, and it works
	e.reauthPassword(admin, e.pw)
	e.expect(e.do("PUT", "/api/chat-moderation", m{"enabled": false, "url": c.fake.URL}, nil, admin), 200, "")
	e.expect(e.do("PUT", "/api/chat-moderation", m{"enabled": true, "url": c.fake.URL, "key": chatKeyB}, nil, admin), 200, "")
}

func TestAnApiTokenNeverChangesTheChatSettings(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.withChat()
	c.on()
	admin := e.login()
	if err := e.rbac.PutRole(rbac.Role{ID: "r_set", Name: "Settings", Perms: []rbac.Perm{rbac.SettingsManage}}); err != nil {
		t.Fatal(err)
	}
	tok := e.mkToken(admin, "svc", bind("r_set", rbac.AllScope))
	hdr := bearer(tok.Secret)
	for _, r := range []struct {
		method, path string
		body         any
	}{{"PUT", "/api/chat-moderation", m{"enabled": false, "url": c.fake.URL}}, {"POST", "/api/chat-moderation/test", m{}},
		{"POST", "/api/chat-moderation/resend", m{"since": "2026-01-01T00:00:00Z"}}, {"POST", "/api/chat-moderation/discard", nil}} {
		if got := e.do(r.method, r.path, r.body, hdr, ""); got.Code != 403 || !strings.Contains(string(got.Body), `"reason":"token"`) {
			t.Fatalf("%s %s with a token: %d %s", r.method, r.path, got.Code, got.Body)
		}
	}
	if s, _ := c.svc.Settings(); !s.Enabled {
		t.Fatal("a token switched it off")
	}
}

// ---- resend, discard ----

func TestResendAndDiscard(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.withChat()
	c.on()
	admin := e.login()
	srv := e.addNamed(admin, "Alpha", nil)

	// two deletions went through at different times, one is still waiting
	t0 := time.Now().UTC()
	for i, at := range []time.Time{t0.Add(-72 * time.Hour), t0.Add(-24 * time.Hour), t0.Add(-time.Hour)} {
		if err := chatmod.QueueCheckDeletion(e.st.DB, fmt.Sprintf("0000000%d-0000-4000-8000-000000000000", i), at); err != nil {
			t.Fatal(err)
		}
	}
	e.st.DB.Exec(`UPDATE chat_deletions SET done_at=created_at WHERE id IN (SELECT id FROM chat_deletions ORDER BY id LIMIT 2)`)
	since := t0.Add(-48 * time.Hour).Format(time.RFC3339)
	r := jm(t, e.expect(e.do("POST", "/api/chat-moderation/resend", m{"since": since}, nil, admin), 200, ""))
	if r["count"].(float64) != 1 {
		t.Fatalf("resend: %v", r)
	}
	if st := e.getJSON("/api/chat-moderation", admin, 200); st["deletions"].(m)["pending"].(float64) != 2 {
		t.Fatalf("%v", st)
	}
	for _, bad := range []any{"", "yesterday", 5, nil, "1970-01-01T00:00:00Z"} {
		e.expect(e.do("POST", "/api/chat-moderation/resend", m{"since": bad}, nil, admin), 400, "bad_request")
	}
	rows := e.auditRows(audit.ChatModerationResend)
	if len(rows) != 1 || !strings.HasPrefix(rows[0].Detail, "count=1 since=") || rows[0].Actor != "admin" {
		t.Fatalf("%+v", rows)
	}

	// discard: every check nobody decided goes, decided ones stay
	flagged := c.check(srv, "flagme again", true)
	c.check(srv, "nice", true)
	c.check(srv, "waiting one", false)
	e.expect(e.do("PUT", "/api/servers/"+srv+"/chat-reviews/"+flagged, m{"verdict": "spam"}, nil, admin), 200, "")
	d := jm(t, e.expect(e.do("POST", "/api/chat-moderation/discard", nil, nil, admin), 200, ""))
	if d["count"].(float64) != 2 {
		t.Fatalf("discard: %v", d)
	}
	if e.count(`SELECT COUNT(*) FROM chat_checks`) != 1 {
		t.Fatal("what was decided must stay")
	}
	rows = e.auditRows(audit.ChatModerationDiscard)
	if len(rows) != 1 || rows[0].Detail != "count=2" {
		t.Fatalf("%+v", rows)
	}
	// nothing of the discarded text is in the audit log
	e.audit.Flush()
	for _, r := range e.auditRows("") {
		for _, bad := range []string{"nice", "Mallow", "flagme"} {
			if strings.Contains(r.Target+r.Detail, bad) {
				t.Fatalf("audit row names %q: %+v", bad, r)
			}
		}
	}
}

// ---- audit of a verdict ----

func TestAVerdictIsAuditedWithoutTextOrName(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.withChat()
	c.on()
	admin := e.login()
	srv := e.addNamed(admin, "Alpha", nil)
	id := c.check(srv, "flagme secretword", true)
	e.expect(e.do("PUT", "/api/servers/"+srv+"/chat-reviews/"+id, m{"verdict": "abuse"}, nil, admin), 200, "")
	e.expect(e.do("PUT", "/api/servers/"+srv+"/chat-reviews/"+id, m{"verdict": "neither"}, nil, admin), 200, "")
	e.expect(e.do("PUT", "/api/servers/"+srv+"/chat-reviews/"+id, m{"verdict": "nonsense"}, nil, admin), 400, "")
	rows := e.auditRows(audit.ChatReview)
	if len(rows) != 2 {
		t.Fatalf("%d rows: %+v", len(rows), rows)
	}
	for _, r := range rows {
		if r.Target != id || r.ServerID != srv || r.Actor != "admin" || (r.Detail != "abuse" && r.Detail != "neither") {
			t.Fatalf("%+v", r)
		}
		if strings.Contains(r.Target+r.Detail+r.Actor, "secretword") || strings.Contains(r.Detail, "Mallow") {
			t.Fatalf("text or name in %+v", r)
		}
	}
	e.expect(e.do("PUT", "/api/servers/"+srv+"/chat-reviews/"+id, m{"verdict": "neither"}, nil, e.newUser("mod2", rbac.RoleViewer, rbac.AllScope)), 403, "")
	if len(e.auditRows(audit.ChatReview)) != 2 {
		t.Fatal("a refused verdict was audited as a verdict")
	}
}

// ---- paging ----

func TestTheReviewListPagesAndValidates(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.withChat()
	c.on()
	admin := e.login()
	srv := e.addNamed(admin, "Alpha", nil)
	var want []string
	for i := 0; i < 5; i++ {
		want = append(want, c.check(srv, fmt.Sprintf("line %d", i), true))
	}
	page := func(q string) ([]string, resp) {
		r := e.expect(e.do("GET", "/api/chat-reviews?view=other"+q, nil, nil, admin), 200, "")
		o := jm(t, r)
		var ids []string
		for _, it := range o["items"].([]any) {
			ids = append(ids, it.(m)["id"].(string))
		}
		if r.H.Get("X-Total-Count") != "5" || o["total"].(float64) != 5 {
			t.Fatalf("total: %s %s", r.H.Get("X-Total-Count"), r.Body)
		}
		return ids, r
	}
	all, _ := page("")
	if len(all) != 5 || all[0] != want[4] || all[4] != want[0] { // newest first
		t.Fatalf("order: %v want %v", all, want)
	}
	p1, _ := page("&limit=2")
	p2, _ := page("&limit=2&offset=2")
	p3, _ := page("&limit=2&offset=4")
	p4, _ := page("&limit=2&offset=6")
	if strings.Join(append(append(p1, p2...), p3...), ",") != strings.Join(all, ",") || len(p1) != 2 || len(p2) != 2 || len(p3) != 1 || len(p4) != 0 {
		t.Fatalf("pages: %v %v %v %v", p1, p2, p3, p4)
	}
	for _, q := range []string{"view=nope", "view=OPEN", "limit=0", "limit=201", "limit=-1", "limit=x", "limit=1.5", "offset=-1", "offset=x", "offset=99999999999999999999"} {
		r := e.expect(e.do("GET", "/api/chat-reviews?"+q, nil, nil, admin), 400, "bad_request")
		field := strings.SplitN(q, "=", 2)[0]
		if !strings.Contains(string(r.Body), `"field":"`+field+`"`) {
			t.Fatalf("%s: %s", q, r.Body)
		}
	}
	if o := e.getJSON("/api/chat-reviews?limit=200", admin, 200); o["items"] == nil {
		t.Fatalf("%v", o)
	}
	// the default view is the open one; an empty list is a list, not null
	o := e.getJSON("/api/chat-reviews", admin, 200)
	if items, ok := o["items"].([]any); !ok || len(items) != 0 || o["open"].(float64) != 0 {
		t.Fatalf("%v", o)
	}
}

// ---- /api/auth/me ----

func TestAnItemShowsTheConversationAroundTheMessage(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.withChat()
	c.on()
	admin := e.login()
	srv := e.addNamed(admin, "Alpha", nil)
	c.clock.add(time.Hour)
	c.say(srv, "2", "anyone here?")
	c.clock.add(2 * time.Second)
	target := c.say(srv, "1", "yes, Nettle, I am")
	c.clock.add(3 * time.Second)
	c.say(srv, "2", "good")
	c.clock.add(4 * time.Second)
	c.say(srv, "1", "see you")
	c.finish()
	o := e.getJSON("/api/chat-reviews?view=other&limit=200", admin, 200)
	var it m
	for _, x := range o["items"].([]any) {
		if x.(m)["id"] == target {
			it = x.(m)
		}
	}
	if it == nil {
		t.Fatalf("not listed: %v", o)
	}
	var got []string
	for _, x := range it["messages"].([]any) {
		mm := x.(m)
		got = append(got, fmt.Sprintf("%s|%s|%s|%v|%v", mm["name"], mm["team"], mm["text"], mm["seconds"], mm["target"]))
	}
	// names and texts as the log shows them (no @n: that is only what the service gets), the marked message at second 0
	want := "Nettle|Nod|anyone here?|-2|false, Mallow|GDI|yes, Nettle, I am|0|true, Nettle|Nod|good|3|false, Mallow|GDI|see you|7|false"
	if strings.Join(got, ", ") != want {
		t.Fatalf("%v", got)
	}
}

func TestMeSaysWhetherTheChatModerationHasAPage(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.withChat()
	admin := e.login()
	srv := e.addNamed(admin, "Alpha", nil)
	other := e.addNamed(admin, "Bravo", nil)
	modA := e.newUser("moda", rbac.RoleModerator, serversScope(srv))
	modB := e.newUser("modb", rbac.RoleModerator, serversScope(other))
	viewer := e.newUser("viewer", rbac.RoleViewer, rbac.AllScope)
	adm := e.newUser("adm", rbac.RoleAdmin, rbac.AllScope)
	me := func(ck string) bool {
		t.Helper()
		v, ok := e.getJSON("/api/auth/me", ck, 200)["chatModeration"].(bool)
		if !ok {
			t.Fatal("chatModeration is missing")
		}
		return v
	}
	// off and nothing waiting: nobody has a page
	for _, ck := range []string{admin, modA, modB, viewer, adm} {
		if me(ck) {
			t.Fatal("off, and the page is there")
		}
	}
	c.on()
	if !me(admin) || !me(modA) || !me(modB) || !me(adm) {
		t.Fatal("on: whoever reviews or manages has the page")
	}
	if me(viewer) {
		t.Fatal("a viewer cannot review: no page")
	}
	// off again, with an open flagged message on one server: the page stays for those who may decide on it
	flagged := c.check(srv, "flagme now", true)
	if err := c.svc.Save(chatmod.SaveInput{Enabled: false, URL: c.fake.URL}); err != nil {
		t.Fatal(err)
	}
	if !me(admin) || !me(modA) {
		t.Fatal("open flagged messages keep the page")
	}
	if me(modB) || me(viewer) {
		t.Fatal("the flagged messages of another server open a page")
	}
	// the verdict still goes out while it is off, and then the page goes
	e.expect(e.do("PUT", "/api/servers/"+srv+"/chat-reviews/"+flagged, m{"verdict": "abuse"}, nil, modA), 200, "")
	c.pump()
	if v := c.fake.Verdicts("panel-a")[flagged]; v != "abuse" {
		t.Fatalf("the verdict did not go out while it is off: %q", v)
	}
	if me(admin) || me(modA) {
		t.Fatal("nothing open, off: no page")
	}
}

// ---- what must not reach the database, and what must not be lost ----

func TestACheckIdThatIsNoIdIsNotFoundWithoutAQuery(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.withChat()
	c.on()
	admin := e.login()
	srv := e.addNamed(admin, "Alpha", nil)
	real := c.check(srv, "hello", true)
	// every lookup of the table fails: an id that is no id must not even be looked up (PostgreSQL refuses a NUL byte or invalid
	// UTF-8 in a text, which would be a 500 there)
	storetest.FailTable(t, e.st, "chat_checks")
	for _, bad := range []string{"%00", "a%00b", "%ff%fe", "nope", strings.ToUpper(real), real + "x", strings.Repeat("a", 5000), "..%2f..", real[:35]} {
		r := e.expect(e.do("PUT", "/api/servers/"+srv+"/chat-reviews/"+bad, m{"verdict": "abuse"}, nil, admin), 404, "check_not_found")
		if strings.Contains(string(r.Body), "internal") {
			t.Fatalf("%q: %s", bad, r.Body)
		}
	}
	// a well-formed id does reach the database, which then answers that it cannot say
	e.expect(e.do("PUT", "/api/servers/"+srv+"/chat-reviews/"+real, m{"verdict": "abuse"}, nil, admin), 503, "internal")
	storetest.Heal(e.st)
	if len(e.auditRows(audit.ChatReview)) != 0 {
		t.Fatal("audited a verdict that was not stored")
	}
}

func TestAVerdictIsAnswered503OnlyWhenNothingWasStored(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.withChat()
	c.on()
	admin := e.login()
	srv := e.addNamed(admin, "Alpha", nil)
	id := c.check(srv, "hello", true)
	e.audit.Flush()
	storetest.Fail(t, e.st, func(q string) bool { return strings.HasPrefix(q, "SELECT id,server_id,ts,channel,state,messages") })
	e.expect(e.do("PUT", "/api/servers/"+srv+"/chat-reviews/"+id, m{"verdict": "spam"}, nil, admin), 503, "internal")
	storetest.Heal(e.st)
	o := e.getJSON("/api/chat-reviews?view=other", admin, 200)
	it := o["items"].([]any)[0].(m)
	if it["verdict"] != nil || len(e.auditRows(audit.ChatReview)) != 0 {
		t.Fatalf("the verdict was stored although the answer was 503: %v", it)
	}
	e.expect(e.do("PUT", "/api/servers/"+srv+"/chat-reviews/"+id, m{"verdict": "spam"}, nil, admin), 200, "")
}

// A request of the sender that hangs must not make the connection test of another address time out.
func TestTheConnectionTestDoesNotWaitForAHangingSender(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.withChat()
	c.on()
	c.pump()
	admin := e.login()
	srv := e.addNamed(admin, "Alpha", nil)
	c.check(srv, "hello", false)
	c.clock.add(6 * time.Minute)
	c.svc.Sync() // ready
	elsewhere := chatmodtest.New(map[string]string{chatKeyB: "panel-b"})
	t.Cleanup(elsewhere.Close)

	hang := make(chan struct{})
	t.Cleanup(func() { close(hang) })
	c.fake.Enqueue(chatmodtest.Reply{Status: 201, Block: hang})
	stepped := make(chan struct{})
	go func() { defer close(stepped); c.svc.Step(context.Background()) }()
	e.waitFor("the sender is in a request", func() bool { return len(c.fake.CallsTo("POST", "/v1/checks")) > 0 })

	r := jm(t, e.expect(e.do("POST", "/api/chat-moderation/test", m{"url": elsewhere.URL, "key": chatKeyB}, nil, admin), 200, ""))
	if r["ok"] != true || r["error"] != nil {
		t.Fatalf("test while the sender hangs: %v", r)
	}
	<-stepped // the request of the sender was cancelled for it
	if st := e.getJSON("/api/chat-moderation", admin, 200); st["waiting"].(float64) != 1 {
		t.Fatalf("the check must still wait to be sent: %v", st)
	}
}

func TestSavingAfterAnotherNameConfirmsItAndSaysSo(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.withChat()
	c.on()
	c.pump()
	admin := e.login()
	srv := e.addNamed(admin, "Alpha", nil)
	c.fake.Enqueue(chatmodtest.Reply{Status: 401}) // the service is away for a while ...
	c.check(srv, "hello", true)
	if st := e.getJSON("/api/chat-moderation", admin, 200); st["state"] != "unauthorized" {
		t.Fatalf("%v", st)
	}
	c.fake.ClientName = "somebody-else" // ... and answers under another name when it is back
	c.clock.add(chatmod.ProbeEvery)
	c.pump()
	if st := e.getJSON("/api/chat-moderation", admin, 200); st["state"] != "other_client" {
		t.Fatalf("%v", st)
	}
	e.expect(e.do("PUT", "/api/chat-moderation", m{"enabled": true, "url": c.fake.URL}, nil, admin), 200, "")
	rows := e.auditRows(audit.ChatModerationUpdate)
	if len(rows) != 1 || rows[0].Detail != "confirmed=other_client" {
		t.Fatalf("%+v", rows)
	}
	c.pump()
	if st := e.getJSON("/api/chat-moderation", admin, 200); st["state"] != "ok" {
		t.Fatalf("%v", st)
	}
}

// ---- another service, refused deletions, a verdict while off ----

func TestMovingToAnotherServiceNeedsNewServiceWhileTheOldOneHoldsSomething(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.withChat()
	c.on()
	c.pump()
	admin := e.login()
	srv := e.addNamed(admin, "Alpha", nil)
	c.check(srv, "a message", true)
	other := chatmodtest.New(map[string]string{"other-key": "panel-z"})
	t.Cleanup(other.Close)
	move := m{"enabled": true, "url": other.URL, "key": "other-key"}
	e.expect(e.do("PUT", "/api/chat-moderation", move, nil, admin), 409, "service_in_use")
	if s, _ := c.svc.Settings(); s.URL != c.fake.URL {
		t.Fatalf("a refused save changed the address: %s", s.URL)
	}
	move["newService"] = true
	e.expect(e.do("PUT", "/api/chat-moderation", move, nil, admin), 200, "")
	if s, _ := c.svc.Settings(); s.URL != other.URL {
		t.Fatalf("%s", s.URL)
	}
	if rows := e.auditRows(audit.ChatModerationUpdate); len(rows) != 1 || strings.Contains(rows[0].Detail, "other-key") {
		t.Fatalf("%+v", rows)
	}
}

func TestRefusedDeletionsAreSentAgainOnRequest(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.withChat()
	c.on()
	c.pump()
	admin := e.login()
	id := "00000001-0000-4000-8000-000000000000"
	if err := chatmod.QueueCheckDeletion(e.st.DB, id, time.Now()); err != nil {
		t.Fatal(err)
	}
	c.fake.Enqueue(chatmodtest.Reply{Status: 422})
	c.pump()
	if st := e.getJSON("/api/chat-moderation", admin, 200); len(st["deletions"].(m)["refused"].([]any)) != 1 {
		t.Fatalf("%v", st)
	}
	// one of the two: not both, not none
	e.expect(e.do("POST", "/api/chat-moderation/resend", m{"refused": true, "since": time.Now().Format(time.RFC3339)}, nil, admin), 400, "bad_request")
	e.expect(e.do("POST", "/api/chat-moderation/resend", m{}, nil, admin), 400, "bad_request")
	r := jm(t, e.expect(e.do("POST", "/api/chat-moderation/resend", m{"refused": true}, nil, admin), 200, ""))
	if r["count"].(float64) != 1 {
		t.Fatalf("%v", r)
	}
	c.pump()
	st := e.getJSON("/api/chat-moderation", admin, 200)
	if st["deletions"].(m)["pending"].(float64) != 0 || len(st["deletions"].(m)["refused"].([]any)) != 0 {
		t.Fatalf("%v", st)
	}
	if rows := e.auditRows(audit.ChatModerationResend); len(rows) != 1 || rows[0].Detail != "count=1 refused=true" {
		t.Fatalf("%+v", rows)
	}
}

func TestAVerdictOnAGivenUpCheckIsRefusedWhileOff(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.withChat()
	c.on()
	c.pump()
	admin := e.login()
	srv := e.addNamed(admin, "Alpha", nil)
	id := c.check(srv, "a message", false)
	e.st.DB.Exec(`UPDATE chat_checks SET state='failed' WHERE id=?`, id)
	off := m{"enabled": false, "url": c.fake.URL}
	e.expect(e.do("PUT", "/api/chat-moderation", off, nil, admin), 200, "")
	e.expect(e.do("PUT", "/api/servers/"+srv+"/chat-reviews/"+id, m{"verdict": "spam"}, nil, admin), 409, "off")
	if e.count(`SELECT COUNT(*) FROM chat_checks WHERE verdict<>''`) != 0 {
		t.Fatal("the refused verdict was stored")
	}
}
