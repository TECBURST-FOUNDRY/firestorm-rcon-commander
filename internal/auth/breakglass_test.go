// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package auth

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
	"golang.org/x/crypto/bcrypt"
)

// M10: the break-glass exemption of the local-login switch belongs to the original admin's account, not to a name.
func TestBreakGlassIsTheOriginalAdminsAccountNotAName(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	var adminID string
	for _, u := range mustList(t, s) {
		if u.Username == AdminUsername {
			adminID = u.ID
		}
	}
	if adminID == "" || !s.IsBreakGlass(adminID) {
		t.Fatal("the original admin is not the break-glass account")
	}
	other, _ := s.CreateUser("other", "", goodPW)
	if s.IsBreakGlass(other.ID) {
		t.Fatal("another account is break-glass")
	}
	// the admin is deleted: the name is not up for grabs, not even in another case, by any route
	if err := s.DeleteUser(adminID); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"admin", "Admin", "ADMIN"} {
		if _, err := s.CreateInvitedUser(name, ""); err == nil {
			t.Errorf("invited account %q created", name)
		}
		if _, err := s.CreateUser(name, "", goodPW); err == nil {
			t.Errorf("account %q created", name)
		}
	}
	s.SetLocalLoginOff(true)
	if _, _, err := s.Login("c", "other", goodPW); err == nil {
		t.Fatal("a normal account logs in with local login off")
	}
}

func TestBreakGlassIsBackfilledForExistingInstalls(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	st, err := storetest.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s, _, err := NewWithOptions(st, dir, Options{Cost: bcrypt.MinCost})
	if err != nil {
		t.Fatal(err)
	}
	var adminID string
	for _, u := range mustList(t, s) {
		if u.Username == AdminUsername {
			adminID = u.ID
		}
	}
	st.DB.Exec(`DELETE FROM settings WHERE key IN (?,?)`, keyBreakGlass, keyBreakGlassDone) // an install from before the id was kept
	s2, _, err := NewWithOptions(st, dir, Options{Cost: bcrypt.MinCost})
	if err != nil {
		t.Fatal(err)
	}
	if !s2.IsBreakGlass(adminID) {
		t.Fatal("the admin of an existing install lost the exemption")
	}
}

// m3: the backfill picks the oldest local account, and only a Super admin; a later account of the name "Admin" (made
// after the original was deleted, which the old code allowed) is no break-glass account.
func TestBackfillDoesNotTrustTheName(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	st, err := storetest.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s, _, err := NewWithOptions(st, dir, Options{Cost: bcrypt.MinCost})
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.CreateUser("owner", "", goodPW)
	if err != nil {
		t.Fatal(err)
	}
	var orig string
	st.DB.QueryRow(`SELECT id FROM users WHERE username='admin'`).Scan(&orig)
	// accounts of one second are in insertion order on SQLite and in id order on PostgreSQL: the ages are set apart
	st.DB.Exec(`UPDATE users SET created_at='2025-01-01T00:00:00Z' WHERE id=?`, other.ID)
	st.DB.Exec(`INSERT INTO bindings(role_id,subject,scope_kind,scope_values,created_at) VALUES('super_admin',?,'all','[]','2026-01-01T00:00:00Z')`, "user:"+other.ID)
	s.DeleteUser(orig)
	imp, err := s.createLocal("Admin", "", goodPW) // what CreateUser allowed before the change
	if err != nil {
		t.Fatal(err)
	}
	st.DB.Exec(`DELETE FROM settings WHERE key IN (?,?)`, keyBreakGlass, keyBreakGlassDone) // pre-upgrade state
	s2, _, err := NewWithOptions(st, dir, Options{Cost: bcrypt.MinCost})
	if err != nil {
		t.Fatal(err)
	}
	if s2.IsBreakGlass(imp.ID) {
		t.Fatal("an account made later, only called Admin, is the break-glass account")
	}
	if !s2.IsBreakGlass(other.ID) {
		t.Fatal("the oldest local account, a Super admin, should be the break-glass account")
	}
}

// m3: if the oldest local account is no Super admin there is none, and it stays so (decided once).
func TestBackfillSetsNoneWhenTheOldestIsNoSuperAdmin(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	st, err := storetest.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s, _, err := NewWithOptions(st, dir, Options{Cost: bcrypt.MinCost})
	if err != nil {
		t.Fatal(err)
	}
	var orig string
	st.DB.QueryRow(`SELECT id FROM users WHERE username='admin'`).Scan(&orig)
	st.DB.Exec(`DELETE FROM bindings WHERE subject=?`, "user:"+orig)
	st.DB.Exec(`UPDATE users SET created_at='2025-01-01T00:00:00Z' WHERE id=?`, orig) // older than the next account, whatever the ids
	late, _ := s.CreateUser("late", "", goodPW)
	st.DB.Exec(`INSERT INTO bindings(role_id,subject,scope_kind,scope_values,created_at) VALUES('super_admin',?,'all','[]','2026-01-01T00:00:00Z')`, "user:"+late.ID)
	st.DB.Exec(`DELETE FROM settings WHERE key IN (?,?)`, keyBreakGlass, keyBreakGlassDone)
	for i := 0; i < 2; i++ { // the second start must not pick someone either
		s2, _, err := NewWithOptions(st, dir, Options{Cost: bcrypt.MinCost})
		if err != nil {
			t.Fatal(err)
		}
		if s2.IsBreakGlass(orig) || s2.IsBreakGlass(late.ID) {
			t.Fatalf("start %d: a break-glass account was picked", i)
		}
	}
}

func mustList(t *testing.T, s *Service) []UserInfo {
	t.Helper()
	l, err := s.ListUsers()
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// Issue #91 (login 5): the account of the first-run setup is the break-glass account whatever its name, so
// settings.localLogin: false in the file before any account existed does not lock the first administrator out.
func TestSetupAccountIsBreakGlassWhateverItsName(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s, _ := openSetup(t, dir)
	b, _ := os.ReadFile(s.SetupPath())
	res, err := s.CompleteSetup(strings.TrimSpace(string(b)), "boss", "", goodPW)
	if err != nil {
		t.Fatal(err)
	}
	if !s.IsBreakGlass(res.User.ID) {
		t.Fatal("the first administrator is not the break-glass account")
	}
	if err := s.SetLocalLoginOff(true); err != nil {
		t.Fatal(err)
	}
	if !s.CanLogIn(res.User.ID) {
		t.Fatal("the first administrator cannot log in with local login off")
	}
}

// Review of #91: the break-glass id and the "done" mark are written in the setup transaction. A write that fails
// leaves no account behind (the setup can be run again), never an account without the mark and with "done" set.
func TestSetupWritesTheBreakGlassMarkWithTheAccount(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s, st := openSetup(t, dir)
	b, _ := os.ReadFile(s.SetupPath())
	code := strings.TrimSpace(string(b))
	storetest.FailNth(t, st, 1, func(q string) bool { return strings.Contains(q, "INSERT INTO settings") })
	if _, err := s.CompleteSetup(code, "boss", "", goodPW); err == nil {
		t.Fatal("the setup went through although the break-glass mark could not be written")
	}
	storetest.Heal(st)
	if _, ok := s.UserByName("boss"); ok {
		t.Fatal("an account was left behind by a failed setup")
	}
	res, err := s.CompleteSetup(code, "boss", "", goodPW)
	if err != nil {
		t.Fatalf("the setup cannot be run again: %v", err)
	}
	if !s.IsBreakGlass(res.User.ID) {
		t.Fatal("the setup account is not break-glass")
	}
}

// Switching password login off ends the sessions that were opened with a password, except that of the break-glass
// account: else whoever should be out stays in until the session expires.
func TestLocalLoginOffEndsTheSessionsOfLocalAccounts(t *testing.T) {
	t.Parallel()
	s, pw, _ := setup(t)
	if _, err := s.CreateUser("other", "", goodPW); err != nil {
		t.Fatal(err)
	}
	admin, _, err := s.Login("c", "admin", pw)
	if err != nil {
		t.Fatal(err)
	}
	other, _, err := s.Login("c", "other", goodPW)
	if err != nil {
		t.Fatal(err)
	}
	ctx, release, ok := s.Watch(context.Background(), other)
	if !ok {
		t.Fatal("no live session")
	}
	defer release()
	if err := s.SetLocalLoginOff(true); err != nil {
		t.Fatal(err)
	}
	if s.Valid(other) || ctx.Err() == nil {
		t.Fatal("a local account keeps its session or stream with local login off")
	}
	if !s.Valid(admin) {
		t.Fatal("the break-glass account lost its session")
	}
}
