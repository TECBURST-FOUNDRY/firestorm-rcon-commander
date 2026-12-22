// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package passkey

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/descope/virtualwebauthn"
	"github.com/go-webauthn/webauthn/webauthn"
)

func req(body string) *http.Request {
	return httptest.NewRequest("POST", "/x", strings.NewReader(body))
}

type rig struct {
	t    *testing.T
	svc  *Service
	rp   virtualwebauthn.RelyingParty
	auth virtualwebauthn.Authenticator
	cred virtualwebauthn.Credential
	acct Account
}

func newRig(t *testing.T) *rig {
	svc, err := New("https://panel.example.com", "RCON Commander")
	if err != nil {
		t.Fatal(err)
	}
	a := Account{ID: "u_abc", Name: "ann", Display: "Ann"}
	auth := virtualwebauthn.NewAuthenticator()
	auth.Options.UserHandle = []byte(a.ID)
	return &rig{t: t, svc: svc, rp: virtualwebauthn.RelyingParty{Name: "RCON Commander", ID: "panel.example.com", Origin: "https://panel.example.com"},
		auth: auth, cred: virtualwebauthn.NewCredential(virtualwebauthn.KeyTypeEC2), acct: a}
}

func (r *rig) register(rp virtualwebauthn.RelyingParty) (*webauthn.Credential, error) {
	opts, sd, err := r.svc.BeginRegistration(r.acct, nil)
	if err != nil {
		r.t.Fatal(err)
	}
	raw, _ := json.Marshal(opts)
	parsed, err := virtualwebauthn.ParseAttestationOptions(string(raw))
	if err != nil {
		r.t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"userVerification":"required"`) || !strings.Contains(string(raw), `"attestation":"none"`) || !strings.Contains(string(raw), `"residentKey":"required"`) {
		r.t.Errorf("registration options: %s", raw)
	}
	return r.svc.FinishRegistration(r.acct, nil, *sd, req(virtualwebauthn.CreateAttestationResponse(rp, r.auth, r.cred, *parsed)))
}

func (r *rig) assertion(creds []webauthn.Credential, rp virtualwebauthn.RelyingParty) (string, *Session) {
	opts, sd, err := r.svc.BeginLogin(r.acct, creds)
	if err != nil {
		r.t.Fatal(err)
	}
	raw, _ := json.Marshal(opts)
	parsed, err := virtualwebauthn.ParseAssertionOptions(string(raw))
	if err != nil {
		r.t.Fatal(err)
	}
	return virtualwebauthn.CreateAssertionResponse(rp, r.auth, r.cred, *parsed), sd
}

func TestRegisterAndLogin(t *testing.T) {
	r := newRig(t)
	c, err := r.register(r.rp)
	if err != nil {
		t.Fatal(err)
	}
	r.cred.Counter = 5
	body, sd := r.assertion([]webauthn.Credential{*c}, r.rp)
	got, err := r.svc.FinishLogin(r.acct, []webauthn.Credential{*c}, *sd, req(body))
	if err != nil || got.Authenticator.SignCount != 6 && got.Authenticator.SignCount == 0 {
		t.Fatalf("%v %+v", err, got)
	}
}

func TestChallengeCannotBeUsedTwiceOrForAnotherCeremony(t *testing.T) {
	r := newRig(t)
	c, _ := r.register(r.rp)
	creds := []webauthn.Credential{*c}
	body, sd := r.assertion(creds, r.rp)
	if _, err := r.svc.FinishLogin(r.acct, creds, *sd, req(body)); err != nil {
		t.Fatal(err)
	}
	// the answer replayed against a new ceremony (new challenge) fails
	_, sd2, _ := r.svc.BeginLogin(r.acct, creds)
	if _, err := r.svc.FinishLogin(r.acct, creds, *sd2, req(body)); err == nil {
		t.Error("a replayed assertion passed a new challenge")
	}
}

func TestWrongOriginAndWrongRPID(t *testing.T) {
	r := newRig(t)
	evil := r.rp
	evil.Origin = "https://evil.example.com"
	if _, err := r.register(evil); err == nil {
		t.Error("registration from another origin")
	}
	wrongID := r.rp
	wrongID.ID = "evil.example.com"
	if _, err := r.register(wrongID); err == nil {
		t.Error("registration for another relying party ID")
	}
	c, err := r.register(r.rp)
	if err != nil {
		t.Fatal(err)
	}
	creds := []webauthn.Credential{*c}
	body, sd := r.assertion(creds, evil)
	if _, err := r.svc.FinishLogin(r.acct, creds, *sd, req(body)); err == nil {
		t.Error("login from another origin")
	}
	body, sd = r.assertion(creds, wrongID)
	if _, err := r.svc.FinishLogin(r.acct, creds, *sd, req(body)); err == nil {
		t.Error("login for another relying party ID")
	}
}

func TestUserVerificationIsRequired(t *testing.T) {
	r := newRig(t)
	r.auth = virtualwebauthn.NewAuthenticatorWithOptions(virtualwebauthn.AuthenticatorOptions{UserNotVerified: true, UserHandle: []byte(r.acct.ID)})
	if _, err := r.register(r.rp); err == nil {
		t.Error("a passkey without user verification was registered")
	}
}

func TestSignCounterMustGrow(t *testing.T) {
	r := newRig(t)
	c, _ := r.register(r.rp)
	r.cred.Counter = 10
	creds := []webauthn.Credential{*c}
	body, sd := r.assertion(creds, r.rp)
	got, err := r.svc.FinishLogin(r.acct, creds, *sd, req(body))
	if err != nil {
		t.Fatal(err)
	}
	creds = []webauthn.Credential{*got}
	r.cred.Counter = 3 // a copy that lags behind
	body, sd = r.assertion(creds, r.rp)
	if _, err := r.svc.FinishLogin(r.acct, creds, *sd, req(body)); err != ErrCloned {
		t.Errorf("a counter that went back: %v", err)
	}
}

func TestDiscoverableLoginFindsTheAccount(t *testing.T) {
	r := newRig(t)
	c, _ := r.register(r.rp)
	creds := []webauthn.Credential{*c}
	opts, sd, err := r.svc.BeginDiscoverable()
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(opts)
	parsed, _ := virtualwebauthn.ParseAssertionOptions(string(raw))
	r.cred.Counter = 2
	body := virtualwebauthn.CreateAssertionResponse(r.rp, r.auth, r.cred, *parsed)
	find := func(handle string) Lookup {
		return func(credID, h []byte) (Account, []webauthn.Credential, error) {
			return Account{ID: handle, Name: "ann"}, creds, nil
		}
	}
	// the user handle of the answer must be the account's
	if _, _, err := r.svc.FinishDiscoverable(find("u_other"), *sd, req(body)); err == nil {
		t.Error("a passkey was accepted for an account whose id is not its user handle")
	}
	opts, sd, _ = r.svc.BeginDiscoverable()
	raw, _ = json.Marshal(opts)
	parsed, _ = virtualwebauthn.ParseAssertionOptions(string(raw))
	body = virtualwebauthn.CreateAssertionResponse(r.rp, r.auth, r.cred, *parsed)
	who, _, err := r.svc.FinishDiscoverable(find(r.acct.ID), *sd, req(body))
	if err != nil || who.ID != r.acct.ID {
		t.Fatalf("%v %+v", err, who)
	}
}

func TestRelyingPartyFromPublicURL(t *testing.T) {
	for _, u := range []string{"", "http://127.0.0.1:8790", "http://[::1]:8790", "http://panel.example.com", "ftp://x", "https://10.0.0.1"} {
		if _, err := New(u, "x"); err != ErrUnavailable {
			t.Errorf("%q: %v", u, err)
		}
	}
	for u, id := range map[string]string{"http://localhost:8790": "localhost", "https://Panel.Example.com": "panel.example.com", "https://panel.example.com:8443": "panel.example.com"} {
		s, err := New(u, "x")
		if err != nil || s.RPID != id {
			t.Errorf("%q: %v %+v", u, err, s)
		}
	}
}
