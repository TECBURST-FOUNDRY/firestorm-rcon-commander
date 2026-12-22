// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/auth"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

var inviteLink = regexp.MustCompile(`/invite#([A-Za-z0-9_-]{43})`)

// install makes a data directory with the first admin (a generated password) and returns its password.
func install(t *testing.T) (dir, pw string) {
	t.Helper()
	dir = t.TempDir()
	st, err := storetest.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	au, _, err := auth.NewWithOptions(st, dir, auth.Options{Cost: 4})
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(au.InitialPath())
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	return dir, strings.TrimSpace(string(b))
}

// Item 5: -reset-password prints a one-time link (never a password), ends sessions and tokens, and the link sets a new password.
func TestResetPasswordPrintsALinkAndEndsSessionsAndTokens(t *testing.T) {
	dir, pw := install(t)
	st, _ := storetest.Open(dir)
	au, _, _ := auth.NewWithOptions(st, dir, auth.Options{Cost: 4})
	tok, _, err := au.Login("1.2.3.4", "admin", pw)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := au.UserByName("admin")
	made, _, err := au.CreateToken("ci", u.ID, u.Username, 0)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	var out bytes.Buffer
	if err := resetUserPassword(dir, storetest.DatabaseURL(dir), "https://panel.example.org", "admin", &out); err != nil {
		t.Fatal(err)
	}
	m := inviteLink.FindStringSubmatch(out.String())
	if m == nil || !strings.Contains(out.String(), "https://panel.example.org/invite#") {
		t.Fatalf("no link in: %s", out.String())
	}
	if strings.Contains(out.String(), pw) {
		t.Fatal("the old password was printed")
	}
	st, _ = storetest.Open(dir)
	defer st.Close()
	au, _, _ = auth.NewWithOptions(st, dir, auth.Options{Cost: 4})
	if au.Valid(tok) {
		t.Error("a session survived")
	}
	if tk, ok, _ := au.TokenByID(made.ID); !ok || tk.RevokedAt.IsZero() {
		t.Error("a token survived")
	}
	// the old password stopped with the command; the link sets the new one
	res, err := au.AcceptInvite(context.Background(), m[1], "a-brand-new-password-1", nil)
	if err != nil || res.Token == "" {
		t.Fatalf("the link: %+v %v", res, err)
	}
	if _, _, err := au.Login("1.2.3.4", "admin", pw); err == nil {
		t.Error("the old password still works")
	}
	if _, _, err := au.Login("1.2.3.4", "admin", "a-brand-new-password-1"); err != nil {
		t.Errorf("the new password: %v", err)
	}
	// the link is single use
	if _, err := au.AcceptInvite(context.Background(), m[1], "another-password-123", nil); err == nil {
		t.Error("the link worked twice")
	}
}

// Item 5: the way back for a sole owner whose password somebody else changed, and for the break-glass admin with local login off.
func TestResetPasswordForTheSoleOwnerAndTheBreakGlassAccount(t *testing.T) {
	dir, _ := install(t)
	st, _ := storetest.Open(dir)
	au, _, _ := auth.NewWithOptions(st, dir, auth.Options{Cost: 4})
	if err := au.SetLocalLoginOff(true); err != nil { // local login off: only the break-glass account can use a password
		t.Fatal(err)
	}
	st.Close()
	var out bytes.Buffer
	if err := resetUserPassword(dir, storetest.DatabaseURL(dir), "", "ADMIN", &out); err != nil {
		t.Fatalf("break-glass: %v", err)
	}
	if !inviteLink.MatchString(out.String()) {
		t.Fatalf("no link: %s", out.String())
	}
}

func TestResetPasswordRefusesWhatCannotUseIt(t *testing.T) {
	dir, _ := install(t)
	st, _ := storetest.Open(dir)
	au, _, _ := auth.NewWithOptions(st, dir, auth.Options{Cost: 4})
	pu, _, err := au.ProviderUser("keycloak", "sub-1", "Someone")
	if err != nil {
		t.Fatal(err)
	}
	lena, err := au.CreateUser("lena", "", "a-long-enough-pass")
	if err != nil {
		t.Fatal(err)
	}
	if err := au.SetDisabled(lena.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := au.CreateUser("ben", "", "a-long-enough-pass"); err != nil {
		t.Fatal(err)
	}
	st.Close()
	refused := func(name, who string) {
		t.Helper()
		var out bytes.Buffer
		if err := resetUserPassword(dir, storetest.DatabaseURL(dir), "", who, &out); err == nil || out.Len() != 0 {
			t.Errorf("%s: %v, output %q", name, err, out.String())
		}
	}
	refused("unknown", "nobody")
	refused("provider", pu.Username)
	refused("disabled", "lena")
	st, _ = storetest.Open(dir)
	au, _, _ = auth.NewWithOptions(st, dir, auth.Options{Cost: 4})
	if err := au.SetLocalLoginOff(true); err != nil {
		t.Fatal(err)
	}
	st.Close()
	refused("no password login", "ben") // not the break-glass account: it could not use a new password
}

func TestResetPasswordNeverStartsAnInstall(t *testing.T) {
	dir := t.TempDir()
	if err := resetUserPassword(dir, "", "", "admin", &bytes.Buffer{}); err == nil {
		t.Fatal("a directory without a database was accepted")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("files were made: %v", entries)
	}
	st, err := storetest.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	if err := resetUserPassword(dir, storetest.DatabaseURL(dir), "", "admin", &bytes.Buffer{}); err == nil {
		t.Fatal("a database without users was accepted")
	}
	if _, err := os.Stat(filepath.Join(dir, auth.InitialFile)); err == nil {
		t.Fatal("an initial admin password was written")
	}
}

// Round 2, point 4: the old password stops at once, not when the link is used; the account still counts as one that
// can log in, so the last-administrator checks keep counting it (the sole owner here).
func TestResetPasswordStopsTheOldPasswordAtOnce(t *testing.T) {
	dir, pw := install(t)
	var out bytes.Buffer
	if err := resetUserPassword(dir, storetest.DatabaseURL(dir), "", "admin", &out); err != nil {
		t.Fatal(err)
	}
	st, _ := storetest.Open(dir)
	defer st.Close()
	au, _, _ := auth.NewWithOptions(st, dir, auth.Options{Cost: 4})
	if _, _, err := au.Login("1.2.3.4", "admin", pw); err == nil {
		t.Fatal("the old password still works before the link is used")
	}
	u, _ := au.UserByName("admin")
	if !au.CanLogIn(u.ID) {
		t.Fatal("the account no longer counts as one that can log in")
	}
	rb, err := rbac.New(st)
	if err != nil {
		t.Fatal(err)
	}
	rb.ActiveErr = au.CanLogInErr
	if n, err := rb.SuperAdminsErr(); err != nil || n != 1 {
		t.Fatalf("the sole owner counts %d (%v)", n, err)
	}
	if !strings.Contains(out.String(), "old password") {
		t.Errorf("the output does not say the old password stopped: %s", out.String())
	}
	m := inviteLink.FindStringSubmatch(out.String())
	if _, err := au.AcceptInvite(context.Background(), m[1], "a-brand-new-password-1", nil); err != nil {
		t.Fatal(err)
	}
}

// Round 2, points 4 and 5: both reset commands write audit rows as the command line and remove the bindings of the
// tokens they end.
func TestResetCommandsAuditAndEndTheBindingsOfTheirTokens(t *testing.T) {
	dir, _ := install(t)
	st, _ := storetest.Open(dir)
	au, _, _ := auth.NewWithOptions(st, dir, auth.Options{Cost: 4})
	u, _ := au.UserByName("admin")
	bound := func(name string) string {
		tk, _, err := au.CreateToken(name, u.ID, u.Username, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.DB.Exec(`INSERT INTO bindings(role_id,subject,scope_kind,scope_values,created_at) VALUES('moderator',?,'all','[]','2026-01-01T00:00:00Z')`, "token:"+tk.ID); err != nil {
			t.Fatal(err)
		}
		return tk.ID
	}
	t1 := bound("one")
	st.Close()
	if err := resetUserPassword(dir, storetest.DatabaseURL(dir), "", "admin", io.Discard); err != nil {
		t.Fatal(err)
	}
	st, _ = storetest.Open(dir)
	au, _, _ = auth.NewWithOptions(st, dir, auth.Options{Cost: 4})
	t2 := bound("two")
	st.Close()
	if err := resetUserTwoFactor(dir, storetest.DatabaseURL(dir), "admin"); err != nil {
		t.Fatal(err)
	}
	st, _ = storetest.Open(dir)
	defer st.Close()
	for _, id := range []string{t1, t2} {
		var n int
		st.DB.QueryRow(`SELECT COUNT(*) FROM bindings WHERE subject=?`, "token:"+id).Scan(&n)
		if n != 0 {
			t.Errorf("token %s kept its binding", id)
		}
	}
	rows, _, err := audit.New(st).Search(audit.Query{Actor: auth.HostInviteBy, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	for _, r := range rows {
		seen[r.Action+" "+r.Target]++
	}
	for _, want := range []string{audit.InviteCreate + " admin", audit.TwoFactorReset + " admin", audit.TokenRevoke + " " + t1, audit.TokenRevoke + " " + t2} {
		if seen[want] != 1 {
			t.Errorf("audit rows of the command line: %v, missing %q", seen, want)
		}
	}
}

// Round 2, point 9: a recovery command never deletes the setup code (it belongs to the start of the commander).
func TestRecoveryCommandsKeepTheSetupCode(t *testing.T) {
	dir, _ := install(t)
	code := filepath.Join(dir, auth.SetupFile)
	if err := os.WriteFile(code, []byte("ABCDE-FGHJK-MNPQR-STUVW\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := resetUserPassword(dir, storetest.DatabaseURL(dir), "", "admin", io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := resetUserTwoFactor(dir, storetest.DatabaseURL(dir), "admin"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(code); err != nil {
		t.Fatalf("a recovery command removed the setup code: %v", err)
	}
}
