// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package idp

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/idp/idptest"
)

type countingTransport struct{ n atomic.Int32 }

func (c *countingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	c.n.Add(1)
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("ok")), Header: http.Header{}, Request: r}, nil
}

// M5: endpoints must be https (or loopback, for development), whoever supplied them.
func TestProviderCallsNeedHTTPSOrLoopback(t *testing.T) {
	t.Parallel()
	ct := &countingTransport{}
	s := &Service{HTTP: &http.Client{Transport: ct}}
	for _, u := range []string{"http://example.org/token", "http://10.0.0.5/token", "ftp://example.org/x", "http://localhost.evil.example/x"} {
		if _, err := s.httpClient(devAnchor).Get(u); err == nil {
			t.Errorf("%s was fetched", u)
		}
	}
	if ct.n.Load() != 0 {
		t.Fatalf("the transport saw %d requests", ct.n.Load())
	}
	for _, u := range []string{"https://example.org/token", "http://127.0.0.1:9/x", "http://localhost/x", "http://[::1]/x"} {
		if _, err := s.httpClient(devAnchor).Get(u); err != nil {
			t.Errorf("%s refused: %v", u, err)
		}
	}
}

// devAnchor is a provider on http loopback (development): only then may its calls use http on loopback.
const devAnchor = "http://127.0.0.1:9"

// m1: a provider that is not on http loopback never gets http on loopback, directly or after a redirect.
func TestLoopbackHTTPOnlyForALoopbackProvider(t *testing.T) {
	t.Parallel()
	ct := &countingTransport{}
	s := &Service{HTTP: &http.Client{Transport: ct}}
	for _, u := range []string{"http://127.0.0.1:9/x", "http://localhost/x", "http://[::1]/x"} {
		if _, err := s.httpClient("https://idp.example.org").Get(u); err == nil {
			t.Errorf("%s was fetched for a remote provider", u)
		}
	}
	if ct.n.Load() != 0 {
		t.Fatalf("the transport saw %d requests", ct.n.Load())
	}
	hit := false
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit = true }))
	defer local.Close()
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, local.URL+"/internal-admin", http.StatusFound)
	}))
	defer remote.Close()
	rs := &Service{HTTP: remote.Client()}
	if _, err := rs.httpClient(remote.URL).Get(remote.URL); err == nil || hit {
		t.Fatalf("https provider redirected to http loopback: followed=%v err=%v", hit, err)
	}
}

// m1: a POST (the token exchange) is never redirected, not even over https, and nothing is re-sent.
func TestPOSTIsNeverRedirected(t *testing.T) {
	t.Parallel()
	var got string
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = string(b)
	}))
	defer target.Close()
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/admin/action", http.StatusTemporaryRedirect)
	}))
	defer remote.Close()
	s := &Service{HTTP: remote.Client()}
	resp, err := s.httpClient(remote.URL).Post(remote.URL+"/token", "application/x-www-form-urlencoded", strings.NewReader("code=c&client_secret=s3cret"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got != "" || resp.StatusCode != http.StatusTemporaryRedirect {
		t.Fatalf("the POST was followed: body %q, status %d", got, resp.StatusCode)
	}
	// a GET to the same place is still followed over https (discovery documents are served from redirects too)
	g, err := s.httpClient(remote.URL).Get(remote.URL)
	if err != nil {
		t.Fatal(err)
	}
	g.Body.Close()
}

func TestRedirectsToPlainHTTPAreRefused(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://example.org/internal", http.StatusFound)
	}))
	defer srv.Close()
	if _, err := (&Service{}).httpClient(devAnchor).Get(srv.URL); err == nil {
		t.Fatal("a redirect to plain http was followed")
	}
}

func TestProviderResponsesAreSizeLimited(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		chunk := make([]byte, 64<<10)
		for i := 0; i < 64; i++ { // 4 MiB
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
	}))
	defer srv.Close()
	resp, err := (&Service{}).httpClient(devAnchor).Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if _, err := io.ReadAll(resp.Body); err == nil {
		t.Fatal("a 4 MiB answer was read in full")
	}
	small := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("fine")) }))
	defer small.Close()
	r2, err := (&Service{}).httpClient(devAnchor).Get(small.URL)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := io.ReadAll(r2.Body); err != nil || string(b) != "fine" {
		t.Fatalf("%q %v", b, err)
	}
}

// M6: with several audiences the authorized party must be this client.
func TestIDTokenWithSeveralAudiencesNeedsOurAzp(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		extra, azp string
		ok         bool
	}{
		"one audience":               {"", "", true},
		"several, azp is us":         {"other", "cid", true},
		"several, azp is another":    {"other", "other", false},
		"several, azp missing":       {"other", "", false},
		"one audience, azp is other": {"", "other", true}, // go-oidc's rule for a single audience stands
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			f := idptest.NewOIDC(t)
			e.addOIDC(f)
			f.ExtraAudience, f.AZP = tc.extra, tc.azp
			_, err := e.loginOIDC(f, "s")
			if tc.ok != (err == nil) || (!tc.ok && !errors.Is(err, ErrToken)) {
				t.Fatalf("err %v", err)
			}
		})
	}
}

// M8: one client cannot push the pending logins of others out.
func TestPendingFlowsAreBoundedPerClient(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	f := idptest.NewOIDC(t)
	e.addOIDC(f)
	_, other, err := e.svc.Start("keycloak", "", "client-b")
	if err != nil {
		t.Fatal(err)
	}
	var first Flow
	for i := 0; i < maxFlows+10; i++ {
		_, fl, err := e.svc.Start("keycloak", "", "client-a")
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = fl
		}
		e.advance(time.Millisecond)
	}
	if _, err := e.svc.Take(other.ID, other.State); err != nil {
		t.Fatalf("another client's flow was evicted: %v", err)
	}
	if _, err := e.svc.Take(first.ID, first.State); !errors.Is(err, ErrFlow) {
		t.Fatalf("the noisy client's oldest flow survived: %v", err)
	}
	e.svc.fmu.Lock()
	n := len(e.svc.flows)
	e.svc.fmu.Unlock()
	if n > maxFlowsPerClient {
		t.Fatalf("%d live flows for one client", n)
	}
}

// M12: the e-mail domain list needs a verified address where the provider says so, and Google's hd for Workspace domains.
func TestEmailDomainRules(t *testing.T) {
	t.Parallel()
	yes, no := true, false
	const google = "https://accounts.google.com"
	cases := []struct {
		name     string
		id       Identity
		issuer   string
		ok       bool
		domains  []string
		verified *bool
		hd       string
	}{
		{"verified in list", Identity{Email: "a@example.org"}, "https://id.example", true, []string{"example.org"}, &yes, ""},
		{"unverified", Identity{Email: "a@example.org"}, "https://id.example", false, []string{"example.org"}, &no, ""},
		{"not sent (Entra)", Identity{Email: "a@example.org"}, "https://login.microsoftonline.com/t/v2.0", true, []string{"example.org"}, nil, ""},
		{"other domain", Identity{Email: "a@evil.org"}, "https://id.example", false, []string{"example.org"}, &yes, ""},
		{"two ats", Identity{Email: "a@b@example.org"}, "https://id.example", false, []string{"example.org"}, &yes, ""},
		{"google consumer account with a company address", Identity{Email: "a@example.org"}, google, false, []string{"example.org"}, &yes, ""},
		{"google workspace", Identity{Email: "a@example.org"}, google, true, []string{"example.org"}, &yes, "example.org"},
		{"google other workspace", Identity{Email: "a@example.org"}, google, false, []string{"example.org"}, &yes, "evil.org"},
		{"google hd case", Identity{Email: "a@example.org"}, google, true, []string{"example.org"}, &yes, "Example.ORG"},
	}
	for _, c := range cases {
		id := c.id
		id.EmailVerified, id.EmailVerifiedSent, id.HostedDomain = c.verified != nil && *c.verified, c.verified != nil, c.hd
		if got := emailAllowed(id, c.domains, c.issuer); got != c.ok {
			t.Errorf("%s: %v", c.name, got)
		}
	}
	// end to end with a provider that sends no email_verified
	e := newEnv(t)
	f := idptest.NewOIDC(t)
	e.addOIDC(f)
	e.svc.Update("keycloak", Input{EmailDomains: &[]string{"example.org"}})
	f.OmitEmailVerified = true
	if _, err := e.loginOIDC(f, "s"); err != nil {
		t.Fatalf("no email_verified: %v", err)
	}
}

// Issue #91 (login 6): email_verified as the text "false" (or any other present value that is not true) is
// "not verified", never "not sent".
func TestClaimBoolReadsTextAndRefusesOtherValues(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		claims      map[string]any
		value, sent bool
	}{
		{map[string]any{"email_verified": true}, true, true},
		{map[string]any{"email_verified": false}, false, true},
		{map[string]any{"email_verified": "true"}, true, true},
		{map[string]any{"email_verified": "false"}, false, true},
		{map[string]any{"email_verified": "yes"}, false, true},
		{map[string]any{"email_verified": float64(1)}, false, true},
		{map[string]any{"email_verified": nil}, false, true},
		{map[string]any{}, false, false},
	} {
		v, sent := claimBool(c.claims, "email_verified")
		if v != c.value || sent != c.sent {
			t.Errorf("%v: value %v sent %v, want %v %v", c.claims, v, sent, c.value, c.sent)
		}
	}
	v, sent := claimBool(map[string]any{"email_verified": "false"}, "email_verified")
	id := Identity{Email: "eve@corp.example", EmailVerified: v, EmailVerifiedSent: sent}
	if emailAllowed(id, []string{"corp.example"}, "https://sso.example.org") {
		t.Error(`email_verified "false" passed the domain list`)
	}
}

// A table full of live flows refuses a client under its share and never deletes another client's flow.
func TestFullFlowTableRefusesNewClientAndKeepsOthers(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	f := idptest.NewOIDC(t)
	e.addOIDC(f)
	_, victim, err := e.svc.Start("keycloak", "", "victim")
	if err != nil {
		t.Fatal(err)
	}
	e.svc.fmu.Lock()
	for i := 0; len(e.svc.flows) < maxFlows; i++ {
		id := fmt.Sprintf("fill-%d", i)
		e.svc.flows[id] = Flow{ID: id, Client: fmt.Sprintf("c%d", i/maxFlowsPerClient), Created: e.now}
	}
	e.svc.fmu.Unlock()
	if _, _, err := e.svc.Start("keycloak", "", "newcomer"); !errors.Is(err, ErrBusy) {
		t.Fatalf("a client with no flow got room in a full table: %v", err)
	}
	if _, err := e.svc.Take(victim.ID, victim.State); err != nil {
		t.Fatalf("another client's flow was deleted: %v", err)
	}
}

// IPv6 clients count by /56 as well: many /64s of one person share one quota.
func TestFlowsAreCountedPerIPv6Prefix56(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	f := idptest.NewOIDC(t)
	e.addOIDC(f)
	_, other, err := e.svc.Start("keycloak", "", "2001:db8:0:100::/64") // another /56
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3*maxFlowsPerClient; i++ {
		if _, _, err := e.svc.Start("keycloak", "", fmt.Sprintf("2001:db8:0:%x::/64", i)); err != nil {
			t.Fatal(err)
		}
		e.advance(time.Millisecond)
	}
	e.svc.fmu.Lock()
	n := 0
	for _, fl := range e.svc.flows {
		if flowGroup(fl.Client) == "2001:db8::/56" {
			n++
		}
	}
	e.svc.fmu.Unlock()
	if n > maxFlowsPerClient {
		t.Fatalf("%d live flows for one /56", n)
	}
	if _, err := e.svc.Take(other.ID, other.State); err != nil {
		t.Fatalf("a flow of another /56 was evicted: %v", err)
	}
}
