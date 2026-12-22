// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/descope/virtualwebauthn"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

// passkeyRig is a simulated authenticator (no real one was used) against the test server, which answers as
// http://localhost:<port> so that it has a relying party ID.
type passkeyRig struct {
	e    *testEnv
	rp   virtualwebauthn.RelyingParty
	auth virtualwebauthn.Authenticator
	cred virtualwebauthn.Credential
}

func newPasskeyRig(e *testEnv, userID string) *passkeyRig {
	port := e.ts.URL[strings.LastIndex(e.ts.URL, ":")+1:]
	e.idp.PublicURL = "http://localhost:" + port
	a := virtualwebauthn.NewAuthenticator()
	a.Options.UserHandle = []byte(userID)
	return &passkeyRig{e: e, auth: a, cred: virtualwebauthn.NewCredential(virtualwebauthn.KeyTypeEC2),
		rp: virtualwebauthn.RelyingParty{Name: "RCON Commander", ID: "localhost", Origin: "http://localhost:" + port}}
}

// register adds the passkey for the session (and returns the recovery codes when it was the first factor).
func (p *passkeyRig) register(cookie, name string) (resp, []string) {
	p.e.t.Helper()
	p.e.reauthIfNeeded(cookie)
	r := p.e.do("POST", "/api/account/passkeys/begin", map[string]string{"name": name}, nil, cookie)
	if r.Code != 200 {
		p.e.t.Fatalf("begin: %d %s", r.Code, r.Body)
	}
	opts, err := virtualwebauthn.ParseAttestationOptions(string(r.Body))
	if err != nil {
		p.e.t.Fatal(err)
	}
	ans := virtualwebauthn.CreateAttestationResponse(p.rp, p.auth, p.cred, *opts)
	r = p.e.do("POST", "/api/account/passkeys/finish", json.RawMessage(ans), nil, cookie)
	var out struct{ RecoveryCodes []string }
	json.Unmarshal(r.Body, &out)
	return r, out.RecoveryCodes
}

func (p *passkeyRig) assert(beginPath string, hdr map[string]string, rp virtualwebauthn.RelyingParty) (string, resp) {
	r := p.e.do("POST", beginPath, map[string]any{}, hdr, "")
	if r.Code != 200 {
		p.e.t.Fatalf("%s: %d %s", beginPath, r.Code, r.Body)
	}
	opts, err := virtualwebauthn.ParseAssertionOptions(string(r.Body))
	if err != nil {
		p.e.t.Fatal(err)
	}
	return virtualwebauthn.CreateAssertionResponse(rp, p.auth, p.cred, *opts), r
}

func TestPasskeyAsSecondFactor(t *testing.T) {
	t.Parallel()
	e := setup(t)
	ann := e.newUser("ann", rbac.RoleViewer, rbac.AllScope)
	annID, _ := e.au.UserByID(e.userIDByName("ann"))
	p := newPasskeyRig(e, annID.ID)
	r, codes := p.register(ann, "Laptop")
	if r.Code != 201 || len(codes) != 10 {
		t.Fatalf("register: %d %s", r.Code, r.Body)
	}
	// the answer of a ceremony cannot be used again
	if r := e.do("POST", "/api/account/passkeys/finish", json.RawMessage(`{}`), nil, ann); r.Code != 400 {
		t.Errorf("finish without a ceremony: %d", r.Code)
	}
	sec := jsonOf(e.do("GET", "/api/account/security", nil, nil, ann).Body)
	if ks := sec["passkeys"].([]any); len(ks) != 1 || ks[0].(map[string]any)["name"] != "Laptop" || sec["hasSecondFactor"] != true {
		t.Fatalf("security: %v", sec)
	}

	login := func() string {
		lr := e.loginRaw("ann", "a-long-enough-pass", nil)
		if lr.Code != 200 || !strings.Contains(string(lr.Body), `"passkey"`) {
			t.Fatalf("password step: %d %s", lr.Code, lr.Body)
		}
		return setCookie(lr, TicketCookieName)
	}
	tk := login()
	p.cred.Counter = 10
	ans, _ := p.assert("/api/auth/2fa/passkey/begin", ticketHdr(tk), p.rp)
	r = e.do("POST", "/api/auth/2fa/passkey/finish", json.RawMessage(ans), ticketHdr(tk), "")
	if r.Code != 204 || setCookie(r, CookieName) == "" {
		t.Fatalf("passkey second step: %d %s", r.Code, r.Body)
	}
	// replay: the spent ticket, and the same answer against a new challenge
	if r := e.do("POST", "/api/auth/2fa/passkey/finish", json.RawMessage(ans), ticketHdr(tk), ""); r.Code != 401 {
		t.Errorf("replay with the spent ticket: %d", r.Code)
	}
	tk2 := login()
	e.do("POST", "/api/auth/2fa/passkey/begin", map[string]any{}, ticketHdr(tk2), "")
	if r := e.do("POST", "/api/auth/2fa/passkey/finish", json.RawMessage(ans), ticketHdr(tk2), ""); r.Code != 401 || errCode(r.Body) != "invalid_code" {
		t.Errorf("the old answer against a new challenge: %d %s", r.Code, r.Body)
	}
	tk3 := login()
	p.cred.Counter = 11
	ans3, _ := p.assert("/api/auth/2fa/passkey/begin", ticketHdr(tk3), p.rp)
	if r := e.do("POST", "/api/auth/2fa/passkey/finish", json.RawMessage(ans3), ticketHdr(tk3), ""); r.Code != 204 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	// wrong origin and wrong relying party ID
	evil := p.rp
	evil.Origin = "https://evil.example.com"
	for name, rp := range map[string]virtualwebauthn.RelyingParty{"origin": evil, "rpid": {Name: "x", ID: "evil.example.com", Origin: p.rp.Origin}} {
		tk := login()
		p.cred.Counter = 20
		a, _ := p.assert("/api/auth/2fa/passkey/begin", ticketHdr(tk), rp)
		if r := e.do("POST", "/api/auth/2fa/passkey/finish", json.RawMessage(a), ticketHdr(tk), ""); r.Code != 401 {
			t.Errorf("wrong %s: %d %s", name, r.Code, r.Body)
		}
	}
	// a sign counter that does not grow is refused
	tk4 := login()
	p.cred.Counter = 2
	a4, _ := p.assert("/api/auth/2fa/passkey/begin", ticketHdr(tk4), p.rp)
	if r := e.do("POST", "/api/auth/2fa/passkey/finish", json.RawMessage(a4), ticketHdr(tk4), ""); r.Code != 401 {
		t.Errorf("a cloned passkey: %d %s", r.Code, r.Body)
	}
}

func (e *testEnv) userIDByName(name string) string {
	var id string
	e.st.DB.QueryRow(`SELECT id FROM users WHERE username=?`, name).Scan(&id)
	return id
}

func TestPasskeyOnlySignIn(t *testing.T) {
	t.Parallel()
	e := setup(t)
	ann := e.newUser("ann", rbac.RoleViewer, rbac.AllScope)
	p := newPasskeyRig(e, e.userIDByName("ann"))
	p.register(ann, "Phone")
	signIn := func(rp virtualwebauthn.RelyingParty) resp {
		a, br := p.assert("/api/auth/passkey/begin", nil, p.rp)
		_ = rp
		hdr := map[string]string{"Cookie": PasskeyCookieName + "=" + setCookie(br, PasskeyCookieName)}
		return e.do("POST", "/api/auth/passkey/finish", json.RawMessage(a), hdr, "")
	}
	// off by default: a passkey is only a second factor
	p.cred.Counter = 1
	if r := signIn(p.rp); r.Code != 401 {
		t.Fatalf("a passkey signed in before the account allowed it: %d %s", r.Code, r.Body)
	}
	if r := e.do("PUT", "/api/account/passkey-login", map[string]bool{"enabled": true}, nil, ann); r.Code != 204 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	p.cred.Counter = 2
	r := signIn(p.rp)
	if r.Code != 204 || setCookie(r, CookieName) == "" {
		t.Fatalf("passkey sign-in: %d %s", r.Code, r.Body)
	}
	// the challenge is used once: the same answer again has no ceremony
	a, br := p.assert("/api/auth/passkey/begin", nil, p.rp)
	hdr := map[string]string{"Cookie": PasskeyCookieName + "=" + setCookie(br, PasskeyCookieName)}
	p.cred.Counter = 3
	if r := e.do("POST", "/api/auth/passkey/finish", json.RawMessage(a), hdr, ""); r.Code != 204 && r.Code != 401 {
		t.Fatalf("%d", r.Code)
	}
	if r := e.do("POST", "/api/auth/passkey/finish", json.RawMessage(a), hdr, ""); r.Code != 401 {
		t.Errorf("an answer was used twice: %d", r.Code)
	}
	// local login switched off: the passkey is a local credential, only the break-glass account keeps working
	e.au.SetLocalLoginOff(true)
	p.cred.Counter = 4
	if r := signIn(p.rp); r.Code != 401 {
		t.Errorf("a passkey signed in while local login is off: %d %s", r.Code, r.Body)
	}
	e.au.SetLocalLoginOff(false)
	// a disabled account cannot sign in either
	e.au.SetDisabled(e.userIDByName("ann"), true)
	p.cred.Counter = 5
	if r := signIn(p.rp); r.Code != 401 {
		t.Errorf("a disabled account signed in with a passkey: %d", r.Code)
	}
}

func TestPasskeysNeedAPublicNameAndRemovalRules(t *testing.T) {
	t.Parallel()
	e := setup(t)
	ann := e.newUser("ann", rbac.RoleViewer, rbac.AllScope)
	// the test server is http://127.0.0.1: an IP is no relying party ID
	e.reauthIfNeeded(ann)
	if r := e.do("POST", "/api/account/passkeys/begin", map[string]string{"name": "x"}, nil, ann); r.Code != 409 || errCode(r.Body) != "no_public_url" {
		t.Errorf("passkeys on an IP address: %d %s", r.Code, r.Body)
	}
	if jsonOf(e.do("GET", "/api/account/security", nil, nil, ann).Body)["passkeysAvailable"] != false {
		t.Error("passkeys offered without a usable public URL")
	}
	p := newPasskeyRig(e, e.userIDByName("ann"))
	p.register(ann, "A")
	sec := jsonOf(e.do("GET", "/api/account/security", nil, nil, ann).Body)
	id := sec["passkeys"].([]any)[0].(map[string]any)["id"].(float64)
	if r := e.do("PATCH", "/api/account/passkeys/"+jsonNum(id), map[string]string{"name": "Renamed"}, nil, ann); r.Code != 204 {
		t.Errorf("rename: %d", r.Code)
	}
	// a registration of the same credential twice is refused
	if r, _ := p.register(ann, "again"); r.Code == 201 {
		t.Errorf("the same passkey twice: %d", r.Code)
	}
	if r := e.do("DELETE", "/api/account/passkeys/"+jsonNum(id), nil, nil, ann); r.Code != 204 {
		t.Errorf("remove: %d %s", r.Code, r.Body)
	}
	if sec := jsonOf(e.do("GET", "/api/account/security", nil, nil, ann).Body); sec["hasSecondFactor"] != false || sec["recoveryLeft"].(float64) != 0 {
		t.Errorf("after the last factor went: %v", sec)
	}
}

func jsonNum(f float64) string { b, _ := json.Marshal(int64(f)); return string(b) }

func TestOneClientCannotFillThePasswordlessCeremonies(t *testing.T) {
	t.Parallel()
	c := newCeremonies()
	now := time.Now()
	c.putFor("victim", "login:v", ceremony{}, now)
	for i := 0; i < 3*maxCeremoniesPerClient; i++ {
		c.putFor("flooder", fmt.Sprintf("login:f%d", i), ceremony{}, now)
	}
	if _, ok := c.take("login:v", now); !ok {
		t.Error("another client's ceremony was evicted")
	}
	if _, ok := c.take("login:f0", now); ok {
		t.Error("a client holds more ceremonies than its quota")
	}
	if _, ok := c.take(fmt.Sprintf("login:f%d", 3*maxCeremoniesPerClient-1), now); !ok {
		t.Error("the newest ceremony of the client is gone")
	}
}
