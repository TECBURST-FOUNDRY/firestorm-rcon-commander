// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Package idptest has fake OpenID and Discord servers for tests: no real
// provider is ever called.
package idptest

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// OIDC is an OpenID provider: discovery, JWKS, token (authorization code
// with PKCE, refresh), userinfo. Nothing leaves the test process.
type OIDC struct {
	*httptest.Server
	key *rsa.PrivateKey

	ClientID, Secret string
	mu               sync.Mutex
	codes            map[string]*fakeCode
	refresh          map[string]*fakeRefresh
	Groups           map[string][]string // subject -> groups claim
	// knobs
	Issuer       string        // claim iss ("" = the server URL)
	Audience     string        // claim aud ("" = client id)
	ExpiresIn    time.Duration // 0 = 1h
	Nonce        string        // nonce claim override ("" = the one asked for)
	NoRefresh    bool
	RefreshFail  int // http status the refresh grant answers ("" = ok)
	RefreshError string
	Email        string
	EmailOK      bool
	NoIDToken    bool
	GroupClaim   string
	Nested       bool
	Calls        []string
	// JWKSStatus and UserinfoStatus force the answer of the key set and of the userinfo route (0 = normal);
	// NoGroupsInIDToken keeps the group claim out of the ID token (it is then only in the userinfo answer).
	JWKSStatus, UserinfoStatus int
	// OnUserinfo runs at every userinfo request, before it is answered (a test looks at what the commander stored
	// while the refresh is still running).
	OnUserinfo        func()
	NoGroupsInIDToken bool
	// ISSSupported advertises authorization_response_iss_parameter_supported (RFC 9207).
	ISSSupported bool
	// ExtraAudience is a second audience; AZP the authorized-party claim ("" = none).
	ExtraAudience, AZP string
	// OmitEmailVerified leaves email_verified out (as Entra does); HD is Google's hosted-domain claim.
	OmitEmailVerified bool
	HD                string
	// OmitAuthTime leaves auth_time out; AuthTimeAgo is how long before the token the person last signed in at the
	// provider (0 = just now).
	OmitAuthTime bool
	AuthTimeAgo  time.Duration
}

type fakeCode struct {
	sub, nonce, challenge, redirect string
	used                            bool
}
type fakeRefresh struct{ sub string }

func NewOIDC(t *testing.T) *OIDC {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &OIDC{key: key, ClientID: "cid", Secret: "oidc-client-secret-value", codes: map[string]*fakeCode{}, refresh: map[string]*fakeRefresh{},
		Groups: map[string][]string{}, GroupClaim: "groups", Email: "ann@example.org", EmailOK: true}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"issuer": f.URL, "authorization_endpoint": f.URL + "/auth", "token_endpoint": f.URL + "/token",
			"jwks_uri": f.URL + "/jwks", "userinfo_endpoint": f.URL + "/userinfo", "id_token_signing_alg_values_supported": []string{"RS256"},
			"scopes_supported": []string{"openid", "profile", "email", "offline_access"}, "authorization_response_iss_parameter_supported": f.ISSSupported})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		forced := f.JWKSStatus
		f.mu.Unlock()
		if forced != 0 {
			w.WriteHeader(forced)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"keys": []any{map[string]any{"kty": "RSA", "kid": "k1", "use": "sig", "alg": "RS256",
			"n": b64(f.key.N.Bytes()), "e": b64(big.NewInt(int64(f.key.E)).Bytes())}}})
	})
	mux.HandleFunc("/userinfo", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		forced, hook := f.UserinfoStatus, f.OnUserinfo
		f.mu.Unlock()
		if hook != nil {
			hook()
		}
		if forced != 0 {
			w.WriteHeader(forced)
			return
		}
		sub := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer at-")
		out := map[string]any{"sub": sub, "email": f.Email, "email_verified": f.EmailOK}
		f.putGroups(out, sub)
		json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("/token", f.token)
	f.Server = httptest.NewServer(mux)
	t.Cleanup(f.Close)
	return f
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func (f *OIDC) putGroups(m map[string]any, sub string) {
	g, ok := f.Groups[sub]
	if !ok {
		return
	}
	if f.Nested {
		parts := strings.Split(f.GroupClaim, ".")
		cur := m
		for _, p := range parts[:len(parts)-1] {
			n := map[string]any{}
			cur[p] = n
			cur = n
		}
		cur[parts[len(parts)-1]] = g
		return
	}
	m[f.GroupClaim] = g
}

// Authorize is the user's visit at the provider: it returns the code for the
// request the panel built (query of the authorization URL).
func (f *OIDC) Authorize(t *testing.T, authURL, sub string) string {
	t.Helper()
	u, err := url.Parse(authURL)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("nonce") == "" || q.Get("state") == "" || q.Get("client_id") != f.ClientID || q.Get("response_type") != "code" {
		t.Fatalf("authorization request lacks PKCE, nonce, state or client: %v", q)
	}
	code := randToken(12)
	f.mu.Lock()
	f.codes[code] = &fakeCode{sub: sub, nonce: q.Get("nonce"), challenge: q.Get("code_challenge"), redirect: q.Get("redirect_uri")}
	f.mu.Unlock()
	return code
}

// RefreshValid says whether the provider still accepts this refresh token (it was issued and not spent).
func (f *OIDC) RefreshValid(tok string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.refresh[tok] != nil
}

func (f *OIDC) token(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r.ParseForm()
	f.Calls = append(f.Calls, r.Form.Get("grant_type"))
	if id, pw, ok := r.BasicAuth(); !ok || id != f.ClientID || pw != f.Secret {
		if r.Form.Get("client_id") != f.ClientID || r.Form.Get("client_secret") != f.Secret {
			w.WriteHeader(401)
			json.NewEncoder(w).Encode(map[string]any{"error": "invalid_client"})
			return
		}
	}
	fail := func(status int, code string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(map[string]any{"error": code})
	}
	var sub, nonce string
	switch r.Form.Get("grant_type") {
	case "authorization_code":
		c := f.codes[r.Form.Get("code")]
		if c == nil || c.used || c.redirect != r.Form.Get("redirect_uri") {
			fail(400, "invalid_grant")
			return
		}
		c.used = true
		h := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
		if b64(h[:]) != c.challenge {
			fail(400, "invalid_grant")
			return
		}
		sub, nonce = c.sub, c.nonce
	case "refresh_token":
		if f.RefreshFail != 0 {
			fail(f.RefreshFail, f.RefreshError)
			return
		}
		rt := f.refresh[r.Form.Get("refresh_token")]
		if rt == nil {
			fail(400, "invalid_grant")
			return
		}
		delete(f.refresh, r.Form.Get("refresh_token")) // rotated
		sub = rt.sub
	default:
		fail(400, "unsupported_grant_type")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	out := map[string]any{"access_token": "at-" + sub, "token_type": "Bearer", "expires_in": 3600}
	if !f.NoRefresh {
		rt := "rt-" + randToken(10)
		f.refresh[rt] = &fakeRefresh{sub: sub}
		out["refresh_token"] = rt
	}
	if !f.NoIDToken {
		out["id_token"] = f.idToken(sub, nonce)
	}
	json.NewEncoder(w).Encode(out)
}

func (f *OIDC) idToken(sub, nonce string) string {
	iss, aud, exp := f.Issuer, f.Audience, f.ExpiresIn
	if iss == "" {
		iss = f.URL
	}
	if aud == "" {
		aud = f.ClientID
	}
	if exp == 0 {
		exp = time.Hour
	}
	if f.Nonce != "" {
		nonce = f.Nonce
	}
	now := time.Now()
	c := map[string]any{"iss": iss, "aud": aud, "sub": sub, "iat": now.Unix(), "exp": now.Add(exp).Unix(), "nonce": nonce,
		"name": "Ann <b>Example</b>", "email": f.Email, "email_verified": f.EmailOK}
	if f.ExtraAudience != "" {
		c["aud"] = []string{aud, f.ExtraAudience}
	}
	if f.AZP != "" {
		c["azp"] = f.AZP
	}
	if !f.OmitAuthTime {
		c["auth_time"] = now.Add(-f.AuthTimeAgo).Unix()
	}
	if f.OmitEmailVerified {
		delete(c, "email_verified")
	}
	if f.HD != "" {
		c["hd"] = f.HD
	}
	if !f.NoGroupsInIDToken {
		f.putGroups(c, sub)
	}
	hd, _ := json.Marshal(map[string]any{"alg": "RS256", "typ": "JWT", "kid": "k1"})
	pl, _ := json.Marshal(c)
	in := b64(hd) + "." + b64(pl)
	h := sha256.Sum256([]byte(in))
	sig, err := rsa.SignPKCS1v15(rand.Reader, f.key, crypto.SHA256, h[:])
	if err != nil {
		panic(err)
	}
	return in + "." + b64(sig)
}

// Discord serves the OAuth2 token endpoint and the two API routes.
type Discord struct {
	*httptest.Server
	ClientID, Secret string
	GuildID          string
	mu               sync.Mutex
	codes            map[string]*fakeCode
	refresh          map[string]string   // refresh token -> user id
	Roles            map[string][]string // user id -> roles ("" = not in the guild)
	Members          map[string]bool
	Pending          map[string]bool // user id -> still in membership screening (pending: true)
	MemberStatus     int             // forced answer of the member route (0 = normal)
	TokenStatus      int             // forced answer of the refresh grant
	// OnMember runs at every member request, before it is answered (a test looks at what the commander stored while
	// the refresh is still running).
	OnMember func()
	Calls    []string
}

func NewDiscord(t *testing.T) *Discord {
	t.Helper()
	d := &Discord{ClientID: "1234567890", Secret: "discord-client-secret-value", GuildID: "800000000000001", codes: map[string]*fakeCode{}, refresh: map[string]string{},
		Roles: map[string][]string{}, Members: map[string]bool{}, Pending: map[string]bool{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/oauth2/token", d.token)
	mux.HandleFunc("/api/v10/users/@me", func(w http.ResponseWriter, r *http.Request) {
		sub, ok := d.bearer(r)
		if !ok {
			w.WriteHeader(401)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"id": sub, "username": "ann", "global_name": "Ann D"})
	})
	mux.HandleFunc("/api/v10/users/@me/guilds/{guild}/member", func(w http.ResponseWriter, r *http.Request) {
		sub, ok := d.bearer(r)
		d.mu.Lock()
		d.Calls = append(d.Calls, "member")
		forced, in, pending := d.MemberStatus, d.Members[sub], d.Pending[sub]
		roles, hook := d.Roles[sub], d.OnMember
		d.mu.Unlock()
		if hook != nil {
			hook()
		}
		switch {
		case !ok:
			w.WriteHeader(401)
		case forced != 0:
			w.WriteHeader(forced)
		case r.PathValue("guild") != d.GuildID || !in:
			w.WriteHeader(404)
			json.NewEncoder(w).Encode(map[string]any{"code": 10007, "message": "Unknown Member"})
		default:
			json.NewEncoder(w).Encode(map[string]any{"roles": roles, "nick": "x", "pending": pending})
		}
	})
	d.Server = httptest.NewServer(mux)
	t.Cleanup(d.Close)
	return d
}

// RefreshValid says whether the provider still accepts this refresh token (it was issued and not spent).
func (d *Discord) RefreshValid(tok string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, ok := d.refresh[tok]
	return ok
}

func (d *Discord) bearer(r *http.Request) (string, bool) {
	a := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer at-")
	if a == r.Header.Get("Authorization") || a == "" {
		return "", false
	}
	return a, true
}

func (d *Discord) Authorize(t *testing.T, authURL, user string) string {
	t.Helper()
	u, _ := url.Parse(authURL)
	q := u.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("state") == "" || q.Get("client_id") != d.ClientID {
		t.Fatalf("bad authorization request %v", q)
	}
	if got := strings.Fields(q.Get("scope")); strings.Join(got, " ") != "identify guilds.members.read" {
		t.Fatalf("scopes %v", got)
	}
	code := randToken(12)
	d.mu.Lock()
	d.codes[code] = &fakeCode{sub: user, challenge: q.Get("code_challenge"), redirect: q.Get("redirect_uri")}
	d.mu.Unlock()
	return code
}

func (d *Discord) token(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	r.ParseForm()
	d.Calls = append(d.Calls, r.Form.Get("grant_type"))
	if id, pw, ok := r.BasicAuth(); !ok || id != d.ClientID || pw != d.Secret {
		w.WriteHeader(401)
		return
	}
	fail := func(status int, code string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(map[string]any{"error": code})
	}
	var user string
	switch r.Form.Get("grant_type") {
	case "authorization_code":
		c := d.codes[r.Form.Get("code")]
		if c == nil || c.used || c.redirect != r.Form.Get("redirect_uri") {
			fail(400, "invalid_grant")
			return
		}
		c.used = true
		h := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
		if b64(h[:]) != c.challenge {
			fail(400, "invalid_grant")
			return
		}
		user = c.sub
	case "refresh_token":
		if d.TokenStatus != 0 {
			fail(d.TokenStatus, "server_error")
			return
		}
		u, ok := d.refresh[r.Form.Get("refresh_token")]
		if !ok {
			fail(400, "invalid_grant")
			return
		}
		delete(d.refresh, r.Form.Get("refresh_token"))
		user = u
	default:
		fail(400, "unsupported_grant_type")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	rt := "drt-" + randToken(10)
	d.refresh[rt] = user
	json.NewEncoder(w).Encode(map[string]any{"access_token": "at-" + user, "token_type": "Bearer", "expires_in": 604800, "refresh_token": rt, "scope": "identify guilds.members.read"})
}

func randToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}
