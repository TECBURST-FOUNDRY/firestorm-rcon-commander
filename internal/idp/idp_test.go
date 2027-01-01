// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package idp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
	"golang.org/x/crypto/bcrypt"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/auth"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/idp/idptest"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

const panelURL = "http://localhost:8790"

type env struct {
	t    *testing.T
	dir  string
	db   *store.Store
	au   *auth.Service
	svc  *Service
	now  time.Time
	mu   sync.Mutex
	lost []string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	dir := t.TempDir()
	db, err := storetest.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	au, _, err := auth.NewWithOptions(db, dir, auth.Options{Setup: true, Cost: bcrypt.MinCost})
	if err != nil {
		t.Fatal(err)
	}
	box, err := NewBox(dir)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := New(db, box, panelURL)
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, dir: dir, db: db, au: au, svc: svc, now: time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)}
	svc.Now = func() time.Time { e.mu.Lock(); defer e.mu.Unlock(); return e.now }
	svc.OnLost = func(id, reason string) { e.mu.Lock(); e.lost = append(e.lost, id+": "+reason); e.mu.Unlock() }
	au.ProviderUsable = svc.Usable
	return e
}

func (e *env) advance(d time.Duration) { e.mu.Lock(); e.now = e.now.Add(d); e.mu.Unlock() }
func (e *env) lostLog() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.lost...)
}

func p(s string) *string { return &s }
func b(v bool) *bool     { return &v }

func (e *env) addOIDC(f *idptest.OIDC) Provider {
	e.t.Helper()
	pr, err := e.svc.Create(Input{ID: "keycloak", Kind: KindOIDC, Name: p("Keycloak"), Issuer: p(f.URL), ClientID: p(f.ClientID), ClientSecret: f.Secret})
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.svc.Update(pr.ID, Input{Enabled: b(true)}); err != nil {
		e.t.Fatal(err)
	}
	return pr
}

func (e *env) addDiscord(d *idptest.Discord) Provider {
	e.t.Helper()
	pr, err := e.svc.Create(Input{Kind: KindDiscord, Name: p("Discord"), ClientID: p(d.ClientID), GuildID: p(d.GuildID), ClientSecret: d.Secret})
	if err != nil {
		e.t.Fatal(err)
	}
	e.svc.DiscordAuthURL, e.svc.DiscordTokenURL, e.svc.DiscordAPIURL = d.URL+"/oauth2/authorize", d.URL+"/api/oauth2/token", d.URL+"/api/v10"
	if _, err := e.svc.Update(pr.ID, Input{Enabled: b(true)}); err != nil {
		e.t.Fatal(err)
	}
	return pr
}

// login runs the whole flow against the fake and returns the identity.
func (e *env) loginOIDC(f *idptest.OIDC, sub string) (Identity, error) {
	e.t.Helper()
	u, fl, err := e.svc.Start("keycloak", "", "")
	if err != nil {
		e.t.Fatal(err)
	}
	code := f.Authorize(e.t, u, sub)
	fl2, err := e.svc.Take(fl.ID, fl.State)
	if err != nil {
		e.t.Fatal(err)
	}
	return e.svc.Complete(context.Background(), fl2, code, "")
}

func (e *env) loginDiscord(d *idptest.Discord, user string) (Identity, error) {
	e.t.Helper()
	u, fl, err := e.svc.Start(DiscordID, "", "")
	if err != nil {
		e.t.Fatal(err)
	}
	code := d.Authorize(e.t, u, user)
	fl2, err := e.svc.Take(fl.ID, fl.State)
	if err != nil {
		e.t.Fatal(err)
	}
	return e.svc.Complete(context.Background(), fl2, code, "")
}

// link makes the account and stores the identity as the callback does.
func (e *env) link(providerID string, id Identity) auth.User {
	e.t.Helper()
	u, _, err := e.au.ProviderUser(providerID, id.Subject, DisplayName(id.Name))
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.svc.SaveLogin(u.ID, providerID, id.Groups, id.Refresh); err != nil {
		e.t.Fatal(err)
	}
	return u
}

func TestBoxBindsCiphertextToItsRow(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	bx, err := NewBox(dir)
	if err != nil {
		t.Fatal(err)
	}
	c, err := bx.Seal("s3cret", secretAAD("a"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(c, "s3cret") {
		t.Fatal("ciphertext holds the plaintext")
	}
	if got, err := bx.Open(c, secretAAD("a")); err != nil || got != "s3cret" {
		t.Fatalf("open: %q %v", got, err)
	}
	if _, err := bx.Open(c, secretAAD("b")); !errors.Is(err, ErrBox) {
		t.Fatal("a ciphertext moved to another row opened")
	}
	if _, err := bx.Open(c, refreshAAD("a")); err == nil {
		t.Fatal("a secret opened as a refresh token")
	}
	fi, err := os.Stat(filepath.Join(dir, KeyFile))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("key file: %v %v", fi, err)
	}
	bx2, _ := NewBox(dir)
	if got, err := bx2.Open(c, secretAAD("a")); err != nil || got != "s3cret" {
		t.Fatal("the key is not kept across restarts")
	}
}

func TestPublicURLRules(t *testing.T) {
	t.Parallel()
	for _, ok := range []string{"https://panel.example.org", "https://panel.example.org/", "http://localhost:8790", "http://127.0.0.1:5173", "https://p.example.org:8443"} {
		if _, err := ParsePublicURL(ok); err != nil {
			t.Errorf("%s refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"http://panel.example.org", "ftp://x", "https://u:p@x.org", "https://x.org/sub", "https://x.org?a=1", "https://x.org#f", "panel.example.org", "http://localhost.evil.org", "https://"} {
		if _, err := ParsePublicURL(bad); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	if got, _ := ParsePublicURL("https://p.example.org/"); got != "https://p.example.org" {
		t.Fatal(got)
	}
}

func TestProviderSecretIsEncryptedAndNeverReturned(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	f := idptest.NewOIDC(t)
	pr := e.addOIDC(f)
	raw, _ := json.Marshal(pr)
	if bytes.Contains(raw, []byte(f.Secret)) || !pr.SecretSet {
		t.Fatalf("provider leaks or lacks the flag: %s", raw)
	}
	var sealed, cfg string
	e.db.DB.QueryRow(`SELECT secret_enc,config FROM providers WHERE id='keycloak'`).Scan(&sealed, &cfg)
	if sealed == "" || strings.Contains(sealed, f.Secret) || strings.Contains(cfg, f.Secret) {
		t.Fatal("secret stored in the clear")
	}
	if got, err := e.svc.secret("keycloak"); err != nil || got != f.Secret {
		t.Fatalf("secret: %v", err)
	}
	// an empty secret on update keeps it; a new one replaces it
	if _, err := e.svc.Update("keycloak", Input{Name: p("KC")}); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.svc.secret("keycloak"); got != f.Secret {
		t.Fatal("update dropped the secret")
	}
	e.svc.Update("keycloak", Input{ClientSecret: "other"})
	if got, _ := e.svc.secret("keycloak"); got != "other" {
		t.Fatal("secret not replaced")
	}
	// a secret copied into another row does not open there
	e.db.DB.Exec(`INSERT INTO providers(id,kind,name,config,secret_enc,created_at,updated_at) SELECT 'copy',kind,'copy',config,secret_enc,created_at,updated_at FROM providers WHERE id='keycloak'`)
	e.svc.load()
	if _, err := e.svc.secret("copy"); err == nil {
		t.Fatal("the secret opened in another row")
	}
}

func TestProviderValidationIssuerLockAndRetiredIDs(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	f := idptest.NewOIDC(t)
	good := Input{ID: "kc", Kind: KindOIDC, Name: p("KC"), Issuer: p(f.URL), ClientID: p("c"), ClientSecret: "s"}
	for name, mod := range map[string]func(*Input){
		"id local":     func(i *Input) { i.ID = "local" },
		"id upper":     func(i *Input) { i.ID = "KC" },
		"no secret":    func(i *Input) { i.ClientSecret = "" },
		"http issuer":  func(i *Input) { i.Issuer = p("http://idp.example.org") },
		"issuer creds": func(i *Input) { i.Issuer = p("https://u:p@idp.example.org") },
		"no client":    func(i *Input) { i.ClientID = p("") },
		"name ctl":     func(i *Input) { i.Name = p("a\x00b") },
		"scope junk":   func(i *Input) { i.Scopes = &[]string{"open id"} },
		"domain junk":  func(i *Input) { i.EmailDomains = &[]string{"a b"} },
	} {
		in := good
		mod(&in)
		if _, err := e.svc.Create(in); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	pr, err := e.svc.Create(good)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(pr.Config.Scopes, " ") != "openid profile email" || pr.Config.GroupClaim != "groups" || pr.Enabled {
		t.Fatalf("defaults: %+v", pr)
	}
	if _, err := e.svc.Create(good); !errors.Is(err, ErrIDTaken) {
		t.Fatal("duplicate id", err)
	}
	// the issuer is fixed once an account is linked
	e.au.ProviderUser("kc", "sub-1", "A")
	if _, err := e.svc.Update("kc", Input{Issuer: p("https://other.example.org")}); !errors.Is(err, ErrIssuerLocked) {
		t.Fatalf("issuer change with linked accounts: %v", err)
	}
	if _, err := e.svc.Update("kc", Input{Name: p("Renamed")}); err != nil {
		t.Fatal(err)
	}
	// enabling needs the public URL
	e.svc.PublicURL = ""
	if _, err := e.svc.Update("kc", Input{Enabled: b(true)}); !errors.Is(err, ErrNoPublicURL) {
		t.Fatal(err)
	}
	e.svc.PublicURL = panelURL
	if err := e.svc.Delete("kc"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Create(good); !errors.Is(err, ErrIDTaken) {
		t.Fatal("a deleted provider id was reused")
	}
	// one Discord provider
	if _, err := e.svc.Create(Input{Kind: KindDiscord, Name: p("D"), ClientID: p("1234567890"), GuildID: p("800000000000001"), ClientSecret: "s"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Create(Input{Kind: KindDiscord, Name: p("D2"), ClientID: p("1234567890"), GuildID: p("800000000000001"), ClientSecret: "s"}); !errors.Is(err, ErrIDTaken) {
		t.Fatal("two Discord providers")
	}
}

func TestOIDCLoginReadsIdentityAndGroups(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	f := idptest.NewOIDC(t)
	f.Groups["sub-1"] = []string{"mods", "admins", "bad\x00name", ""}
	e.addOIDC(f)
	id, err := e.loginOIDC(f, "sub-1")
	if err != nil {
		t.Fatal(err)
	}
	if id.Subject != "sub-1" || id.Refresh == "" || id.Email != "ann@example.org" {
		t.Fatalf("%+v", id)
	}
	if strings.Join(id.Groups, ",") != "group:keycloak:mods,group:keycloak:admins" {
		t.Fatalf("groups %v", id.Groups)
	}
	if got := DisplayName(id.Name); strings.ContainsAny(got, "\x00") {
		t.Fatal(got)
	}
}

func TestOIDCNestedGroupClaim(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	f := idptest.NewOIDC(t)
	f.GroupClaim, f.Nested = "realm_access.roles", true
	f.Groups["s"] = []string{"r1"}
	e.addOIDC(f)
	e.svc.Update("keycloak", Input{GroupClaim: p("realm_access.roles")})
	id, err := e.loginOIDC(f, "s")
	if err != nil || strings.Join(id.Groups, ",") != "group:keycloak:r1" {
		t.Fatalf("%v %v", id.Groups, err)
	}
}

func TestOIDCStateAndReplay(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	f := idptest.NewOIDC(t)
	e.addOIDC(f)
	u, fl, _ := e.svc.Start("keycloak", "", "")
	code := f.Authorize(t, u, "s")
	// a state the browser did not start with
	if _, err := e.svc.Take(fl.ID, "forged-state"); !errors.Is(err, ErrFlow) {
		t.Fatal("state mismatch accepted:", err)
	}
	// the flow is gone after the first try, even a wrong one: no second guess
	if _, err := e.svc.Take(fl.ID, fl.State); !errors.Is(err, ErrFlow) {
		t.Fatal("the flow survived a wrong state")
	}
	if _, err := e.svc.Take("no-such-cookie", fl.State); !errors.Is(err, ErrFlow) {
		t.Fatal("unknown cookie accepted")
	}
	_ = code
	// a replayed callback
	u, fl, _ = e.svc.Start("keycloak", "", "")
	code = f.Authorize(t, u, "s")
	f1, err := e.svc.Take(fl.ID, fl.State)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Complete(context.Background(), f1, code, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Take(fl.ID, fl.State); !errors.Is(err, ErrFlow) {
		t.Fatal("callback replay accepted")
	}
	// a replayed code (flow stolen from memory is not the point: the provider refuses the second use)
	if _, err := e.svc.Complete(context.Background(), f1, code, ""); !errors.Is(err, ErrExchange) {
		t.Fatalf("replayed code: %v", err)
	}
	// an expired flow
	_, fl, _ = e.svc.Start("keycloak", "", "")
	e.advance(FlowTTL + time.Second)
	if _, err := e.svc.Take(fl.ID, fl.State); !errors.Is(err, ErrFlow) {
		t.Fatal("expired flow accepted")
	}
}

func TestOIDCPKCEMismatch(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	f := idptest.NewOIDC(t)
	e.addOIDC(f)
	u, fl, _ := e.svc.Start("keycloak", "", "")
	code := f.Authorize(t, u, "s")
	fl2, _ := e.svc.Take(fl.ID, fl.State)
	fl2.Verifier = differentFirstByte(fl2.Verifier) // another verifier than the challenge was made from
	if _, err := e.svc.Complete(context.Background(), fl2, code, ""); !errors.Is(err, ErrExchange) {
		t.Fatalf("PKCE mismatch: %v", err)
	}
}

func TestOIDCTokenChecks(t *testing.T) {
	t.Parallel()
	cases := map[string]func(*idptest.OIDC){
		"nonce":    func(f *idptest.OIDC) { f.Nonce = "someone-elses-nonce" },
		"issuer":   func(f *idptest.OIDC) { f.Issuer = "https://evil.example.org" },
		"audience": func(f *idptest.OIDC) { f.Audience = "another-client" },
		"expired":  func(f *idptest.OIDC) { f.ExpiresIn = -time.Hour },
		"no token": func(f *idptest.OIDC) { f.NoIDToken = true },
	}
	for name, mod := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			f := idptest.NewOIDC(t)
			e.addOIDC(f)
			mod(f)
			if id, err := e.loginOIDC(f, "s"); !errors.Is(err, ErrToken) || id.Subject != "" {
				t.Fatalf("%s accepted: %+v %v", name, id, err)
			}
		})
	}
}

func TestOIDCEmailDomains(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	f := idptest.NewOIDC(t)
	e.addOIDC(f)
	e.svc.Update("keycloak", Input{EmailDomains: &[]string{"example.org"}})
	if _, err := e.loginOIDC(f, "s"); err != nil {
		t.Fatalf("allowed domain: %v", err)
	}
	f.Email = "ann@evil.org"
	if id, err := e.loginOIDC(f, "s"); !errors.Is(err, ErrDomain) || id.Email == "" {
		t.Fatalf("other domain: %v", err)
	}
	f.Email, f.EmailOK = "ann@example.org", false // an unverified address proves nothing
	if _, err := e.loginOIDC(f, "s"); !errors.Is(err, ErrDomain) {
		t.Fatalf("unverified address: %v", err)
	}
}

func TestDiscordLoginRolesAndNotInGuild(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	d := idptest.NewDiscord(t)
	e.addDiscord(d)
	d.Members["111111111111"] = true
	d.Roles["111111111111"] = []string{"900000000000001", "900000000000002", "not-a-snowflake"}
	id, err := e.loginDiscord(d, "111111111111")
	if err != nil {
		t.Fatal(err)
	}
	want := "discord:800000000000001:800000000000001,discord:800000000000001:900000000000001,discord:800000000000001:900000000000002"
	if id.Subject != "111111111111" || strings.Join(id.Groups, ",") != want || id.Refresh == "" {
		t.Fatalf("%+v", id)
	}
	// not in the guild: 404 from the member endpoint, no identity to log in with
	id, err = e.loginDiscord(d, "222222222222")
	if !errors.Is(err, ErrNotInGuild) {
		t.Fatalf("outsider: %v", err)
	}
	if len(id.Groups) != 0 || id.Refresh != "" {
		t.Fatalf("outsider got %+v", id)
	}
	// the provider failing is not "not in guild"
	d.MemberStatus = 500
	if _, err := e.loginDiscord(d, "111111111111"); !errors.Is(err, ErrProvider) {
		t.Fatalf("500: %v", err)
	}
}

func TestDiscordReplayedCodeAndPKCE(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	d := idptest.NewDiscord(t)
	e.addDiscord(d)
	d.Members["1111111"] = true
	u, fl, _ := e.svc.Start(DiscordID, "", "")
	code := d.Authorize(t, u, "1111111")
	f1, _ := e.svc.Take(fl.ID, fl.State)
	bad := f1
	bad.Verifier = differentFirstByte(f1.Verifier) // always unequal to the real one
	if _, err := e.svc.Complete(context.Background(), bad, code, ""); !errors.Is(err, ErrExchange) {
		t.Fatalf("PKCE: %v", err)
	}
	u, fl, _ = e.svc.Start(DiscordID, "", "")
	code = d.Authorize(t, u, "1111111")
	f1, _ = e.svc.Take(fl.ID, fl.State)
	if _, err := e.svc.Complete(context.Background(), f1, code, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Complete(context.Background(), f1, code, ""); !errors.Is(err, ErrExchange) {
		t.Fatalf("replayed code: %v", err)
	}
}

func TestStartRefusedWithoutPublicURLOrWhenDisabled(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	f := idptest.NewOIDC(t)
	e.addOIDC(f)
	e.svc.PublicURL = ""
	if _, _, err := e.svc.Start("keycloak", "", ""); !errors.Is(err, ErrNoPublicURL) {
		t.Fatal(err)
	}
	e.svc.PublicURL = panelURL
	e.svc.Update("keycloak", Input{Enabled: b(false)})
	if _, _, err := e.svc.Start("keycloak", "", ""); !errors.Is(err, ErrDisabled) {
		t.Fatal(err)
	}
	if _, _, err := e.svc.Start("nope", "", ""); !errors.Is(err, ErrDisabled) {
		t.Fatal(err)
	}
	// a test login of a disabled provider is allowed (configure, then enable)
	if _, _, err := e.svc.Start("keycloak", "u_admin", ""); err != nil {
		t.Fatalf("test login of a disabled provider: %v", err)
	}
}

func TestRedirectURIIsExactAndFixed(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	f := idptest.NewOIDC(t)
	e.addOIDC(f)
	u, _, _ := e.svc.Start("keycloak", "", "")
	pu, _ := url.Parse(u)
	if got := pu.Query().Get("redirect_uri"); got != panelURL+"/api/auth/callback/keycloak" {
		t.Fatal(got)
	}
}

func TestGroupsAreTimeBoundedAndRefreshed(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	f := idptest.NewOIDC(t)
	f.Groups["s"] = []string{"mods"}
	e.addOIDC(f)
	id, err := e.loginOIDC(f, "s")
	if err != nil {
		t.Fatal(err)
	}
	u := e.link("keycloak", id)
	if got := e.svc.Groups(u.ID); len(got) != 1 {
		t.Fatalf("groups after login %v", got)
	}
	if h := e.svc.Holders("group:keycloak:mods"); len(h) != 1 || h[0] != u.ID {
		t.Fatal(h)
	}
	// nothing is due yet
	e.advance(30 * time.Minute)
	e.svc.Sweep(context.Background())
	if len(f.Calls) != 1 { // only the login's code grant
		t.Fatalf("refreshed too early: %v", f.Calls)
	}
	// the provider removed the group: the next hourly refresh ends it
	f.Groups["s"] = []string{}
	e.advance(31 * time.Minute)
	e.svc.Sweep(context.Background())
	if got := e.svc.Groups(u.ID); len(got) != 0 {
		t.Fatalf("group survived the refresh: %v", got)
	}
	if l := e.lostLog(); len(l) != 1 || !strings.Contains(l[0], u.ID) {
		t.Fatalf("no session end reported: %v", l)
	}
}

func TestRefreshExtendsAndRotatesTheRefreshToken(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	f := idptest.NewOIDC(t)
	f.Groups["s"] = []string{"mods"}
	e.addOIDC(f)
	id, _ := e.loginOIDC(f, "s")
	u := e.link("keycloak", id)
	for i := 0; i < 3; i++ { // each refresh uses the token the last one returned
		e.advance(61 * time.Minute)
		e.svc.Sweep(context.Background())
		if got := e.svc.Groups(u.ID); len(got) != 1 {
			t.Fatalf("round %d: groups %v (calls %v)", i, got, f.Calls)
		}
	}
	if len(e.lostLog()) != 0 {
		t.Fatalf("nothing changed but %v", e.lostLog())
	}
}

func TestProviderErrorKeepsGroupsForTheGraceThenEndsThem(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	f := idptest.NewOIDC(t)
	f.Groups["s"] = []string{"mods"}
	e.addOIDC(f)
	id, _ := e.loginOIDC(f, "s")
	u := e.link("keycloak", id)
	f.RefreshFail = 503
	e.advance(61 * time.Minute)
	e.svc.Sweep(context.Background())
	if got := e.svc.Groups(u.ID); len(got) != 1 {
		t.Fatal("an outage dropped the groups at once")
	}
	// a failed attempt is retried only after RetryEvery
	n := len(f.Calls)
	e.svc.Sweep(context.Background())
	if len(f.Calls) != n {
		t.Fatal("retry without waiting")
	}
	e.advance(RetryEvery + time.Second)
	e.svc.Sweep(context.Background())
	if len(f.Calls) <= n {
		t.Fatalf("no retry after the wait: %v", f.Calls)
	}
	// the grace is bounded: login time + refresh interval + grace
	e.advance(RefreshEvery + Grace)
	if got := e.svc.Groups(u.ID); len(got) != 0 {
		t.Fatal("groups outlived the grace without a refresh, even before the sweeper ran")
	}
	e.svc.Sweep(context.Background())
	if l := e.lostLog(); len(l) != 1 || !strings.Contains(l[0], "expired") {
		t.Fatalf("expiry not reported: %v", l)
	}
	// a provider error never added anything
	f.RefreshFail = 0
}

func TestDefinitiveRefusalEndsGroupsAtOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	f := idptest.NewOIDC(t)
	f.Groups["s"] = []string{"mods"}
	e.addOIDC(f)
	id, _ := e.loginOIDC(f, "s")
	u := e.link("keycloak", id)
	f.RefreshFail, f.RefreshError = 400, "invalid_grant"
	e.advance(61 * time.Minute)
	e.svc.Sweep(context.Background())
	if got := e.svc.Groups(u.ID); len(got) != 0 {
		t.Fatal("invalid_grant kept the groups")
	}
	if len(e.lostLog()) != 1 {
		t.Fatal("not reported")
	}
	// and the dead token is forgotten: no more attempts
	n := len(f.Calls)
	e.advance(2 * time.Hour)
	e.svc.Sweep(context.Background())
	if len(f.Calls) != n {
		t.Fatal("kept refreshing with a refused token")
	}
}

func TestNoRefreshTokenMeansOneHour(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	f := idptest.NewOIDC(t)
	f.NoRefresh = true
	f.Groups["s"] = []string{"mods"}
	e.addOIDC(f)
	id, _ := e.loginOIDC(f, "s")
	u := e.link("keycloak", id)
	e.advance(59 * time.Minute)
	if len(e.svc.Groups(u.ID)) != 1 {
		t.Fatal("ended early")
	}
	e.advance(2 * time.Minute)
	if len(e.svc.Groups(u.ID)) != 0 {
		t.Fatal("groups without a refresh token outlived the hour")
	}
	e.svc.Sweep(context.Background())
	if len(e.lostLog()) != 1 {
		t.Fatal("expiry not reported")
	}
}

func TestDiscordRefreshLosesRoleAndLeavingTheGuild(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	d := idptest.NewDiscord(t)
	e.addDiscord(d)
	d.Members["111111111111"] = true
	d.Roles["111111111111"] = []string{"900000000000001"}
	id, err := e.loginDiscord(d, "111111111111")
	if err != nil {
		t.Fatal(err)
	}
	u := e.link(DiscordID, id)
	if len(e.svc.Groups(u.ID)) != 2 {
		t.Fatal(e.svc.Groups(u.ID))
	}
	// role removed: the next refresh reports it, the rotated token keeps working
	d.Roles["111111111111"] = []string{}
	e.advance(61 * time.Minute)
	e.svc.Sweep(context.Background())
	if got := e.svc.Groups(u.ID); len(got) != 1 || got[0] != "discord:800000000000001:800000000000001" {
		t.Fatalf("after role removal %v", got)
	}
	// left the guild: the member endpoint says 404
	d.Members["111111111111"] = false
	e.advance(61 * time.Minute)
	e.svc.Sweep(context.Background())
	if got := e.svc.Groups(u.ID); len(got) != 0 {
		t.Fatalf("left the guild but still %v", got)
	}
	if len(e.lostLog()) != 2 {
		t.Fatalf("session ends: %v", e.lostLog())
	}
}

func TestDisabledProviderMeansNoGroups(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	f := idptest.NewOIDC(t)
	f.Groups["s"] = []string{"mods"}
	e.addOIDC(f)
	id, _ := e.loginOIDC(f, "s")
	u := e.link("keycloak", id)
	e.svc.Update("keycloak", Input{Enabled: b(false)})
	if len(e.svc.Groups(u.ID)) != 0 || len(e.svc.Holders("group:keycloak:mods")) != 0 {
		t.Fatal("groups of a disabled provider count")
	}
	e.svc.Update("keycloak", Input{Enabled: b(true)})
	e.svc.PublicURL = ""
	if len(e.svc.Groups(u.ID)) != 0 {
		t.Fatal("groups count without a public URL")
	}
}

func TestSecretsAndTokensNeverReachTheLog(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	e := newEnv(t)
	f := idptest.NewOIDC(t)
	f.Groups["s"] = []string{"mods"}
	e.addOIDC(f)
	d := idptest.NewDiscord(t)
	e.addDiscord(d)
	d.Members["111111111111"] = true
	// good and bad runs of both providers, refresh failures included
	u1, fl, _ := e.svc.Start("keycloak", "", "")
	code := f.Authorize(t, u1, "s")
	f1, _ := e.svc.Take(fl.ID, fl.State)
	id, err := e.svc.Complete(context.Background(), f1, code, "")
	if err != nil {
		t.Fatal(err)
	}
	e.svc.Complete(context.Background(), f1, code, "") // replay
	usr := e.link("keycloak", id)
	f.RefreshFail, f.RefreshError = 400, "invalid_grant"
	e.advance(61 * time.Minute)
	e.svc.Sweep(context.Background())
	f.RefreshFail = 500
	e.loginDiscord(d, "222222222222")
	did, _ := e.loginDiscord(d, "111111111111")
	e.link(DiscordID, did)
	d.TokenStatus = 500
	e.advance(61 * time.Minute)
	e.svc.Sweep(context.Background())
	_ = usr
	out := buf.String()
	for _, secret := range []string{f.Secret, d.Secret, code, id.Refresh, did.Refresh, "at-s", "at-1111"} {
		if secret != "" && strings.Contains(out, secret) {
			t.Fatalf("log contains %q:\n%s", secret, out)
		}
	}
	// the database holds neither secrets nor refresh tokens in the clear
	var all string
	rows, _ := e.db.DB.Query(`SELECT secret_enc FROM providers UNION ALL SELECT refresh_enc FROM identities`)
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		all += s
	}
	if err := rows.Err(); err != nil || all == "" {
		t.Fatalf("nothing read from the database: %v", err)
	}
	rows.Close()
	for _, secret := range []string{f.Secret, d.Secret, id.Refresh, did.Refresh} {
		if strings.Contains(all, secret) {
			t.Fatal("a secret is stored in the clear")
		}
	}
}

// differentFirstByte returns v with its first byte replaced by one it is not (the verifier is random).
func differentFirstByte(v string) string {
	c := "A"
	if strings.HasPrefix(v, "A") {
		c = "B"
	}
	return c + v[1:]
}

// A provider that is switched off while somebody is at its login page lets nobody in any more.
func TestLoginUnderWayEndsWhenTheProviderIsDisabled(t *testing.T) {
	e := newEnv(t)
	f := idptest.NewOIDC(t)
	e.addOIDC(f)
	u, fl, err := e.svc.Start("keycloak", "", "")
	if err != nil {
		t.Fatal(err)
	}
	code := f.Authorize(t, u, "alice")
	if _, err := e.svc.Update("keycloak", Input{Enabled: b(false)}); err != nil {
		t.Fatal(err)
	}
	if id, err := e.svc.Complete(t.Context(), fl, code, ""); !errors.Is(err, ErrDisabled) || id.Subject != "" {
		t.Fatalf("a disabled provider identified %+v: %v", id, err)
	}
}
