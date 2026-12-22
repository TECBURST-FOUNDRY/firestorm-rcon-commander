// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"net/http/httptest"
	"testing"
)

// Issue #91 (login 4): behind a proxy that is not trusted the cookie is still Secure for the https public URL's own
// host name; a LAN or loopback address of the same installation over plain http gets no Secure flag.
func TestSecureFollowsThePublicURLHost(t *testing.T) {
	t.Parallel()
	e := setup(t)
	e.idp.PublicURL = "https://panel.example.org"
	for host, want := range map[string]bool{
		"panel.example.org":      true,
		"PANEL.example.org":      true,
		"192.168.1.20:8780":      false,
		"127.0.0.1:8780":         false,
		"other.example.org":      false,
		"panel.example.org:8443": false, // the public URL names no port: another origin
	} {
		r := httptest.NewRequest("GET", "http://"+host+"/", nil)
		if got := e.srv.secure(r); got != want {
			t.Errorf("Host %s: secure=%v, want %v", host, got, want)
		}
	}
	e.idp.PublicURL = "http://localhost:8780" // an http public URL never sets the flag
	if e.srv.secure(httptest.NewRequest("GET", "http://localhost:8780/", nil)) {
		t.Error("Secure for an http public URL")
	}
}
