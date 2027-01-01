// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package auth

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

func TestSameNameFoldsAsciiOnly(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"admin", "Admin", true}, {"ADMIN", "admin", true},
		{"ad\u2063min", "admin", false}, {"ａｄｍｉｎ", "admin", false}, {"ÄRZT", "ärzt", false}, {"ärzt", "ärzt", true},
	} {
		if got := sameName(c.a, c.b); got != c.want {
			t.Errorf("sameName(%q, %q) = %v", c.a, c.b, got)
		}
	}
}

// Review 1 of the PostgreSQL PR, B3: PostgreSQL's nocase collation equates invisible and full-width characters; a
// login by such a spelling must be "no such user" (and be throttled as that name), the same on both databases.
func TestLookalikeNamesAreNotTheAccount(t *testing.T) {
	t.Parallel()
	s, pw, _ := setup(t)
	for _, name := range []string{"ad\u2063min", "ａｄｍｉｎ", "admin\u200b"} {
		if _, err := login(s, "10.0.0.1", name, pw, ""); !errors.Is(err, ErrInvalid) {
			t.Errorf("login as %q with the right password: %v", name, err)
		}
		if _, ok, err := s.UserByNameErr(name); ok || err != nil {
			t.Errorf("UserByNameErr(%q) found an account: %v %v", name, ok, err)
		}
	}
	if _, err := login(s, "10.0.0.1", "ADMIN", pw, ""); err != nil {
		t.Fatalf("the real name in another case: %v", err)
	}
}

// M9: the first start writes the account, the break-glass setting and the binding in one transaction: a failure
// leaves no admin without rights, the next start is a first start again.
func TestFirstStartIsOneTransaction(t *testing.T) {
	dir := t.TempDir()
	st, err := storetest.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	pwFile := filepath.Join(dir, "pw")
	os.WriteFile(pwFile, []byte("a-long-enough-password\n"), 0o600)
	storetest.FailNth(t, st, 1, func(q string) bool { return strings.Contains(q, "INSERT INTO bindings") })
	if _, _, err := NewWithOptions(st, dir, Options{Cost: 4, InitialPasswordFile: pwFile}); err == nil {
		t.Fatal("the failed binding write was not reported")
	}
	var n int
	st.DB.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d account(s) without their binding were left", n)
	}
	storetest.Heal(st)
	if _, first, err := NewWithOptions(st, dir, Options{Cost: 4, InitialPasswordFile: pwFile}); err != nil || !first {
		t.Fatalf("the next start: first=%v %v", first, err)
	}
	st.DB.QueryRow(`SELECT COUNT(*) FROM bindings WHERE role_id='super_admin'`).Scan(&n)
	if n != 1 {
		t.Fatalf("%d Super admin bindings", n)
	}
}
