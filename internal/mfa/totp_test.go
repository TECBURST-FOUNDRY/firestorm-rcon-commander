// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package mfa

import (
	"strings"
	"testing"
	"time"
)

// RFC 6238 appendix B, SHA-1, the 8-digit values cut to the last 6 digits.
func TestRFC6238Vectors(t *testing.T) {
	secret := []byte("12345678901234567890")
	for unix, want := range map[int64]string{59: "287082", 1111111109: "081804", 1111111111: "050471", 1234567890: "005924", 2000000000: "279037", 20000000000: "353130"} {
		if got := Code(secret, time.Unix(unix, 0)); got != want {
			t.Errorf("T=%d: %s, want %s", unix, got, want)
		}
	}
}

func TestMatchWindowAndReplay(t *testing.T) {
	secret := []byte("12345678901234567890")
	now := time.Unix(1111111111, 0)
	cur := Step(now)
	for off, ok := range map[int64]bool{-2: false, -1: true, 0: true, 1: true, 2: false} {
		code := Code(secret, time.Unix((cur+off)*Period, 0))
		step, got := Match(secret, code, now, 0)
		if got != ok || (ok && step != cur+off) {
			t.Errorf("offset %d: ok=%v step=%d", off, got, step)
		}
	}
	code := Code(secret, now)
	if _, ok := Match(secret, code, now, cur); ok {
		t.Error("a step that was used is accepted again")
	}
	if _, ok := Match(secret, Code(secret, time.Unix((cur-1)*Period, 0)), now, cur); ok {
		t.Error("an older step after a newer one is accepted")
	}
	for _, bad := range []string{"", "12345", "1234567", "abcdef", " 123456", Code(secret, now)[:5] + "x"} {
		if _, ok := Match(secret, bad, now, 0); ok {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestURIAndSecretAreRandomAndFormatted(t *testing.T) {
	a, b := NewSecret(), NewSecret()
	if len(a) != 20 || string(a) == string(b) {
		t.Fatal("secret")
	}
	u := URI("RCON Commander", "ann a", a)
	for _, want := range []string{"otpauth://totp/RCON%20Commander:ann%20a?", "algorithm=SHA1", "digits=6", "period=30", "issuer=RCON+Commander", "secret=" + Base32(a)} {
		if !strings.Contains(u, want) {
			t.Errorf("%s lacks %s", u, want)
		}
	}
}

func TestRecoveryCodes(t *testing.T) {
	cs := NewRecoveryCodes()
	seen := map[string]bool{}
	if len(cs) != 10 {
		t.Fatal(len(cs))
	}
	for _, c := range cs {
		if len(c) != 14 || seen[c] {
			t.Fatalf("code %q", c)
		}
		seen[c] = true
		if NormalizeRecovery(strings.ToUpper(strings.ReplaceAll(c, "-", " "))) != c {
			t.Errorf("%q does not normalise", c)
		}
	}
	k := []byte("k")
	if HashCode(k, cs[0]) == HashCode(k, cs[1]) || HashCode(k, cs[0]) == HashCode([]byte("j"), cs[0]) {
		t.Error("hash")
	}
}

func TestQRIsAPNGDataURL(t *testing.T) {
	u, err := QRDataURL("otpauth://totp/x?secret=ABC")
	if err != nil || !strings.HasPrefix(u, "data:image/png;base64,") || len(u) < 200 {
		t.Fatalf("%v %.40s", err, u)
	}
}
