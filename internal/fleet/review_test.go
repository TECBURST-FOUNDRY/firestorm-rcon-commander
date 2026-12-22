// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package fleet

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rcon/rcontest"
)

// I5: the stored password is never sent to an address typed later.
func TestHostChangeNeedsPassword(t *testing.T) {
	f, _, _ := newFleet(t)
	srv := rcontest.New(t, "pw")
	f.Add(input("A", srv.Port()))
	host, port := "attacker.example", srv.Port()+1
	for name, p := range map[string]Patch{"host": {Host: &host}, "port": {RconPort: &port}} {
		if _, err := f.Update("a", p); !errors.Is(err, ErrPasswordRequired) {
			t.Fatalf("%s change without password: %v", name, err)
		}
	}
	empty := ""
	if _, err := f.Update("a", Patch{Host: &host, Password: &empty}); !errors.Is(err, ErrPasswordRequired) {
		t.Fatalf("empty password accepted: %v", err)
	}
	if in, _ := f.Get("a"); in.Config().Host != "127.0.0.1" {
		t.Fatal("rejected patch changed the host")
	}
	pw := "new"
	if _, err := f.Update("a", Patch{Host: &host, Password: &pw}); err != nil {
		t.Fatalf("host change with password: %v", err)
	}
	// same host in other case is not a move
	up := "ATTACKER.example"
	if _, err := f.Update("a", Patch{Host: &up}); err != nil {
		t.Fatalf("case-only change: %v", err)
	}
}

func TestPasswordFilePolicy(t *testing.T) {
	f, _, _ := newFleet(t)
	dir := t.TempDir()
	f.Policy.PasswordDir = dir
	srv := rcontest.New(t, "pw")
	good := filepath.Join(dir, "pw")
	os.WriteFile(good, []byte("pw\n"), 0o600)
	outside := filepath.Join(t.TempDir(), "pw")
	os.WriteFile(outside, []byte("pw\n"), 0o600)
	big := filepath.Join(dir, "big")
	os.WriteFile(big, []byte(strings.Repeat("x", 400)), 0o600)
	link := filepath.Join(dir, "link")
	os.Symlink(outside, link)

	in := func(path string) Input {
		i := input("S", srv.Port())
		i.Password, i.PasswordFile = "", path
		return i
	}
	var ie *InvalidError
	for name, path := range map[string]string{"outside": outside, "large": big, "symlink out": link, "relative": "pw", "dir itself": dir} {
		if _, err := f.Add(in(path)); !errors.As(err, &ie) || ie.Field != "passwordFile" {
			t.Errorf("%s accepted: %v", name, err)
		}
	}
	if _, err := f.Add(in(good)); err != nil {
		t.Fatalf("file inside the directory: %v", err)
	}
	// no directory configured: the API takes no passwordFile at all
	f2, _, _ := newFleet(t)
	if _, err := f2.Add(in(good)); !errors.As(err, &ie) {
		t.Fatalf("accepted without -password-dir: %v", err)
	}
	// the operator's own seed is exempt
	if _, err := f2.Seed(in(outside)); err != nil {
		t.Fatalf("seed: %v", err)
	}
	// a seeded file stays usable for patches that do not move the server,
	// but moving the server needs a password again
	name := "T"
	if _, err := f2.Update("s", Patch{Name: &name}); err != nil {
		t.Fatalf("unrelated patch: %v", err)
	}
	host := "other.example"
	if _, err := f2.Update("s", Patch{Host: &host}); !errors.Is(err, ErrPasswordRequired) {
		t.Fatalf("seeded password file followed a host change: %v", err)
	}
	same := outside
	if _, err := f2.Update("s", Patch{Host: &host, PasswordFile: &same}); !errors.As(err, &ie) {
		t.Fatalf("outside file sent to a new host: %v", err)
	}
}

// M8
func TestUpdateCommandDirPolicy(t *testing.T) {
	f, _, _ := newFleet(t)
	dir := t.TempDir()
	f.Policy.UpdateCommandDir = dir
	srv := rcontest.New(t, "pw")
	script := filepath.Join(dir, "update.sh")
	os.WriteFile(script, []byte("#!/bin/sh\n"), 0o700)
	in := input("U", srv.Port())
	in.UpdateCommand = "/bin/sh -c evil"
	var ie *InvalidError
	if _, err := f.Add(in); !errors.As(err, &ie) || ie.Field != "updateCommand" {
		t.Fatalf("program outside the directory accepted: %v", err)
	}
	in.UpdateCommand = script + " --fast"
	if _, err := f.Add(in); err != nil {
		t.Fatalf("program inside: %v", err)
	}
	bad := "/usr/bin/env x"
	if _, err := f.Update("u", Patch{UpdateCommand: &bad}); !errors.As(err, &ie) {
		t.Fatalf("patched to outside: %v", err)
	}
}

// M4: an id that something stored still names is never given to a new server.
func TestIdsNamedByStoredDataAreNotReused(t *testing.T) {
	f, st, _ := newFleet(t)
	srv := rcontest.New(t, "pw")
	for _, q := range []string{
		`INSERT INTO player_sessions(server_id,player_id,name,joined_at) VALUES('alpha','1','x','2026-01-01T00:00:00Z')`,
		`INSERT INTO bans(reason,created_at,server_id) VALUES('r','2026-01-01T00:00:00Z','beta')`,
		`INSERT INTO bans(reason,created_at,sources) VALUES('r','2026-01-01T00:00:00Z','["gamma"]')`,
		`INSERT INTO bindings(role_id,subject,scope_kind,scope_values,created_at) VALUES('viewer','user:x','servers','["delta"]','2026-01-01T00:00:00Z')`,
		`INSERT INTO retired_servers(id,retired_at) VALUES('epsilon','2026-01-01T00:00:00Z')`,
	} {
		if _, err := st.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"Alpha", "Beta", "Gamma", "Delta", "Epsilon"} {
		sum, err := f.Add(input(name, srv.Port()))
		if err != nil || sum.ID != Slug(name)+"-2" {
			t.Errorf("%s: id %q, %v", name, sum.ID, err)
		}
	}
	free, err := f.Add(input("Zeta", srv.Port()))
	if err != nil || free.ID != "zeta" {
		t.Errorf("an unused id is taken as is: %q %v", free.ID, err)
	}
}

// I5: tags are stored sorted and deduplicated and compared as sets.
func TestTagsAreASet(t *testing.T) {
	f, _, _ := newFleet(t)
	srv := rcontest.New(t, "pw")
	in := input("Tagged", srv.Port())
	in.Tags = []string{"b", "a", "b"}
	sum, err := f.Add(in)
	if err != nil || len(sum.Tags) != 2 || sum.Tags[0] != "a" || sum.Tags[1] != "b" {
		t.Fatalf("%+v %v", sum, err)
	}
	called := 0
	f.OnTagsChange = func() { called++ }
	order := []string{"b", "a"}
	if _, err := f.Update(sum.ID, Patch{Tags: &order}); err != nil || called != 0 {
		t.Fatalf("a reorder is no change: %d %v", called, err)
	}
	more := []string{"a", "b", "c"}
	if _, err := f.Update(sum.ID, Patch{Tags: &more}); err != nil || called != 1 {
		t.Fatalf("a new tag is a change: %d %v", called, err)
	}
	if !sameTags([]string{"x", "y"}, []string{"y", "x"}) || sameTags([]string{"x"}, []string{"x", "y"}) {
		t.Fatal("sameTags compares sets")
	}
}

// m7: a failing lookup of a used id must not read as "unused": the id could be given out twice.
func TestAddFailsWhenTheIdCheckFails(t *testing.T) {
	f, st, _ := newFleet(t)
	srv := rcontest.New(t, "pw")
	if _, err := st.DB.Exec(`DROP TABLE retired_servers`); err != nil {
		t.Fatal(err)
	}
	if sum, err := f.Add(input("Omega", srv.Port())); err == nil {
		t.Fatalf("added %q although the ids in use could not be read", sum.ID)
	}
	if n := f.Count(); n != 0 {
		t.Fatalf("%d servers", n)
	}
}
