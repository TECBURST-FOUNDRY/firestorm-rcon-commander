// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package auth

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"

	"golang.org/x/crypto/bcrypt"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

const goodPW = "a-long-enough-pass"

func openSetup(t *testing.T, dir string) (*Service, *store.Store) {
	t.Helper()
	st, err := storetest.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s, _, err := NewWithOptions(st, dir, Options{Setup: true, Cost: bcrypt.MinCost})
	if err != nil {
		t.Fatal(err)
	}
	s.Cost = bcrypt.MinCost
	return s, st
}

func TestListUsersStatuses(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	inv, err := s.CreateInvitedUser("newbie", "New Bie")
	if err != nil {
		t.Fatal(err)
	}
	act, _ := s.CreateUser("active", "", goodPW)
	off, _ := s.CreateUser("off", "", goodPW)
	s.SetDisabled(off.ID, true)
	s.Login("c", "active", goodPW)
	got := map[string]UserInfo{}
	list, err := s.ListUsers()
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range list {
		got[u.Username] = u
	}
	if got["newbie"].Status != "invited" || got["active"].Status != "active" || got["off"].Status != "disabled" || got["admin"].Status != "active" {
		t.Fatalf("statuses: %+v", got)
	}
	if got["active"].LastLoginAt.IsZero() || !got["newbie"].LastLoginAt.IsZero() || got["newbie"].DisplayName != "New Bie" {
		t.Fatalf("last login / name: %+v", got)
	}
	_ = act
	if _, _, err := s.Login("c", "newbie", ""); err != ErrInvalid {
		t.Fatalf("an invited user without a password logged in: %v", err)
	}
	if _, _, err := s.Login("c", "newbie", "x"); err != ErrInvalid {
		t.Fatal(err)
	}
	if _, err := s.CreateInvitedUser("NEWBIE", ""); !errors.Is(err, ErrUserTaken) {
		t.Fatalf("duplicate name (case-insensitive): %v", err)
	}
	if _, err := s.CreateInvitedUser("a b", ""); !errors.Is(err, ErrUsername) {
		t.Fatalf("space in name: %v", err)
	}
	_ = inv
}

func TestInviteHappyPathSingleUse(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	u, _ := s.CreateInvitedUser("mod1", "Mod One")
	tok, inv, err := s.CreateInvite(u.ID, inviter)
	if err != nil {
		t.Fatal(err)
	}
	if len(tok) < 40 || !inv.ExpiresAt.Equal(inv.CreatedAt.Add(InviteTTL)) {
		t.Fatalf("token %d chars, expiry %v from %v", len(tok), inv.ExpiresAt, inv.CreatedAt)
	}
	// the token is stored hashed
	var n int
	s.db.DB.QueryRow(`SELECT COUNT(*) FROM invites WHERE token_hash=?`, tok).Scan(&n)
	if n != 0 {
		t.Fatal("token stored in clear")
	}
	got, _, err := s.LookupInvite(tok, nil)
	if err != nil || got.Username != "mod1" {
		t.Fatalf("lookup: %v %+v", err, got)
	}
	if _, err := s.AcceptInvite(context.Background(), tok, "short", nil); !errors.Is(err, ErrWeak) {
		t.Fatalf("weak password: %v", err)
	}
	if _, _, err := s.LookupInvite(tok, nil); err != nil {
		t.Fatal("a weak password must not use the invite up")
	}
	res, err := s.AcceptInvite(context.Background(), tok, goodPW, nil)
	if err != nil || res.Token == "" || res.User.Username != "mod1" || res.Device == "" {
		t.Fatalf("accept: %v %+v", err, res)
	}
	if !s.Valid(res.Token) {
		t.Fatal("session not live")
	}
	if _, err := s.AcceptInvite(context.Background(), tok, goodPW+"2", nil); !errors.Is(err, ErrInviteInvalid) {
		t.Fatalf("replay: %v", err)
	}
	if _, _, err := s.LookupInvite(tok, nil); !errors.Is(err, ErrInviteInvalid) {
		t.Fatal("lookup after use")
	}
	if _, _, err := s.Login("c", "mod1", goodPW); err != nil {
		t.Fatalf("login with the chosen password: %v", err)
	}
}

func TestInviteFailuresLookAlike(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	u, _ := s.CreateInvitedUser("u1", "")
	tok, _, _ := s.CreateInvite(u.ID, inviter)
	// expired
	now := time.Now()
	s.Now = func() time.Time { return now.Add(InviteTTL + time.Minute) }
	if _, _, err := s.LookupInvite(tok, nil); !errors.Is(err, ErrInviteInvalid) {
		t.Fatalf("expired: %v", err)
	}
	if _, err := s.AcceptInvite(context.Background(), tok, goodPW, nil); !errors.Is(err, ErrInviteInvalid) {
		t.Fatalf("expired accept: %v", err)
	}
	s.Now = time.Now
	// revoked by a newer invite
	t2, _, _ := s.CreateInvite(u.ID, inviter)
	if _, _, err := s.LookupInvite(tok, nil); !errors.Is(err, ErrInviteInvalid) {
		t.Fatal("old invite still valid after a new one")
	}
	// revoked explicitly
	if err := s.RevokeInvites(u.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.LookupInvite(t2, nil); !errors.Is(err, ErrInviteInvalid) {
		t.Fatal("revoked invite valid")
	}
	// disabled user
	t3, _, _ := s.CreateInvite(u.ID, inviter)
	s.SetDisabled(u.ID, true)
	if _, err := s.AcceptInvite(context.Background(), t3, goodPW, nil); !errors.Is(err, ErrInviteInvalid) {
		t.Fatalf("disabled: %v", err)
	}
	for _, bad := range []string{"", "x", strings.Repeat("A", 43), strings.Repeat("é", 50), tok + "x"} {
		if _, _, err := s.LookupInvite(bad, nil); !errors.Is(err, ErrInviteInvalid) {
			t.Fatalf("%q: %v", bad, err)
		}
	}
}

func TestInviteResetEndsSessionsAndKeepsPasswordUntilUsed(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	u, _ := s.CreateUser("old", "", goodPW)
	sess, _, _ := s.Login("c", "old", goodPW)
	tok, _, err := s.CreateInvite(u.ID, inviter)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Valid(sess) {
		t.Fatal("creating the link must not end the session")
	}
	if _, _, err := s.Login("c", "old", goodPW); err != nil {
		t.Fatalf("old password stops working before the link is used: %v", err)
	}
	if _, err := s.AcceptInvite(context.Background(), tok, "brand-new-password", nil); err != nil {
		t.Fatal(err)
	}
	if s.Valid(sess) {
		t.Fatal("old session survived the reset")
	}
	if _, _, err := s.Login("c", "old", goodPW); err != ErrInvalid {
		t.Fatalf("old password still works: %v", err)
	}
}

func TestInviteParallelAcceptOneWins(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	u, _ := s.CreateInvitedUser("race", "")
	tok, _, _ := s.CreateInvite(u.ID, inviter)
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok := 0
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.AcceptInvite(context.Background(), tok, goodPW, nil); err == nil {
				mu.Lock()
				ok++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if ok != 1 {
		t.Fatalf("%d accepts succeeded", ok)
	}
}

func TestRenameAndDelete(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	u, _ := s.CreateUser("del", "", goodPW)
	tok, _, _ := s.Login("c", "del", goodPW)
	itok, _, _ := s.CreateInvite(u.ID, inviter)
	if err := s.Rename(u.ID, "Display Name"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.UserByID(u.ID); got.DisplayName != "Display Name" {
		t.Fatal(got)
	}
	if err := s.Rename(u.ID, strings.Repeat("x", 200)); !errors.Is(err, ErrUsername) {
		t.Fatalf("long display name: %v", err)
	}
	if err := s.DeleteUser(u.ID); err != nil {
		t.Fatal(err)
	}
	if s.Valid(tok) {
		t.Fatal("session of a deleted user")
	}
	if _, _, err := s.LookupInvite(itok, nil); !errors.Is(err, ErrInviteInvalid) {
		t.Fatal("invite of a deleted user")
	}
	if err := s.DeleteUser(u.ID); !errors.Is(err, ErrUsername) {
		t.Fatalf("second delete: %v", err)
	}
}

func TestSetupCodeFlow(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s, _ := openSetup(t, dir)
	path := s.SetupPath()
	if path != filepath.Join(dir, "setup-code") || !s.SetupOpen() {
		t.Fatalf("path %s open %v", path, s.SetupOpen())
	}
	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("setup code file: %v %v", err, fi)
	}
	if _, err := os.Stat(s.InitialPath()); !os.IsNotExist(err) {
		t.Fatal("a generated password file was written in setup mode")
	}
	b, _ := os.ReadFile(path)
	code := strings.TrimSpace(string(b))
	if len(strings.ReplaceAll(code, "-", "")) < 20 {
		t.Fatalf("code too short: %d", len(code))
	}
	if _, err := s.CompleteSetup("WRONG-CODE", "boss", "", goodPW); !errors.Is(err, ErrSetupCode) {
		t.Fatalf("wrong code: %v", err)
	}
	if _, err := s.CompleteSetup(code, "boss", "", "short"); !errors.Is(err, ErrWeak) {
		t.Fatalf("weak: %v", err)
	}
	if !s.SetupOpen() {
		t.Fatal("a refused setup closed it")
	}
	// a restart before setup keeps the same code
	s2, _ := openSetup(t, dir)
	if b2, _ := os.ReadFile(path); strings.TrimSpace(string(b2)) != code || !s2.SetupOpen() {
		t.Fatal("code changed on restart")
	}
	// lower case and missing dashes are fine
	res, err := s.CompleteSetup(strings.ToLower(strings.ReplaceAll(code, "-", "")), "boss", "The Boss", goodPW)
	if err != nil || res.Token == "" || res.User.Username != "boss" {
		t.Fatalf("setup: %v %+v", err, res)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("setup code file not deleted")
	}
	if s.SetupOpen() {
		t.Fatal("setup open after use")
	}
	var role string
	if err := s.db.DB.QueryRow(`SELECT role_id FROM bindings WHERE subject=? AND scope_kind='all'`, "user:"+res.User.ID).Scan(&role); err != nil || role != "super_admin" {
		t.Fatalf("binding: %v %q", err, role)
	}
	if _, err := s.CompleteSetup(code, "second", "", goodPW); !errors.Is(err, ErrSetupClosed) {
		t.Fatalf("second setup: %v", err)
	}
}

func TestSetupNeverWithUsersOrPasswordFile(t *testing.T) {
	t.Parallel()
	// users exist: no code, stale file removed
	dir := t.TempDir()
	st, _ := storetest.Open(dir)
	t.Cleanup(func() { st.Close() })
	os.WriteFile(filepath.Join(dir, "setup-code"), []byte("OLD-CODE\n"), 0o600)
	if _, _, err := NewWithOptions(st, dir, Options{InitialPasswordFile: writeSecret(t, seedPW), Cost: bcrypt.MinCost}); err != nil {
		t.Fatal(err)
	}
	s, _, err := NewWithOptions(st, dir, Options{Setup: true, Cost: bcrypt.MinCost})
	if err != nil || s.SetupOpen() {
		t.Fatalf("existing install: %v open=%v", err, s.SetupOpen())
	}
	if _, err := os.Stat(filepath.Join(dir, "setup-code")); !os.IsNotExist(err) {
		t.Fatal("stale setup code kept on an install with users")
	}
	// a password file wins on a fresh install
	dir2 := t.TempDir()
	st2, _ := storetest.Open(dir2)
	t.Cleanup(func() { st2.Close() })
	s2, created, err := NewWithOptions(st2, dir2, Options{Setup: true, InitialPasswordFile: writeSecret(t, seedPW), Cost: bcrypt.MinCost})
	if err != nil || !created || s2.SetupOpen() {
		t.Fatalf("password file: %v %v %v", err, created, s2.SetupOpen())
	}
	if _, err := os.Stat(filepath.Join(dir2, "setup-code")); !os.IsNotExist(err) {
		t.Fatal("setup code written next to a password file")
	}
}

func TestSetupParallelCreatesOneUser(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s, _ := openSetup(t, dir)
	b, _ := os.ReadFile(s.SetupPath())
	code := strings.TrimSpace(string(b))
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok := 0
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if _, err := s.CompleteSetup(code, "boss"+string(rune('a'+i)), "", goodPW); err == nil {
				mu.Lock()
				ok++
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()
	var n int
	s.db.DB.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n)
	if ok != 1 || n != 1 {
		t.Fatalf("%d succeeded, %d users", ok, n)
	}
}

// inviter is the account behind the invites made in these tests.
var inviter = User{ID: "u_inviter", Username: "admin"}
