// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package privacy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestKeyStableAndKeyedPerKind(t *testing.T) {
	k := NewKeyerFromSecret("a")
	if k.Key(KindHWID, "ABC-1") != k.Key(KindHWID, " abc-1 ") {
		t.Fatal("keys ignore case and spaces")
	}
	if k.Key(KindHWID, "x") == k.Key(KindUUID, "x") {
		t.Fatal("kinds differ")
	}
	if k.Key(KindIP, "") != "" {
		t.Fatal("empty stays empty")
	}
	if NewKeyerFromSecret("b").Key(KindIP, "1.2.3.4") == k.Key(KindIP, "1.2.3.4") {
		t.Fatal("different secrets, different keys")
	}
	if strings.Contains(k.Key(KindIP, "203.0.113.24"), "203") {
		t.Fatal("key must not contain the value")
	}
}

func TestKeyFileMode600AndReused(t *testing.T) {
	dir := t.TempDir()
	k1, err := NewKeyer(dir)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(filepath.Join(dir, KeyFile))
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode())
	}
	k2, _ := NewKeyer(dir)
	if k1.Key(KindIP, "1.2.3.4") != k2.Key(KindIP, "1.2.3.4") {
		t.Fatal("key file must be reused")
	}
}

func TestRedactLineRealShapes(t *testing.T) {
	k := NewKeyerFromSecret("t")
	secrets := []string{"203.0.113.24", "203.0.113.25", "192.168.1.1", "c6d3cd1e1-3eb9-9471-fa82-69aa7638e1cc",
		"cfa71afe6-4379-b16ca-51ff-16c7c05dc5e", "0x0110000100ABCDEF", "2001:db8::1"}
	lines := []string{
		"PLAYER | Enter; | GDI,257,PlayerOne | from | 203.0.113.24 | hwid |  | nosteam | UUID | ",
		"PLAYER | Enter; | Nod,301,SteamGuy | from | 203.0.113.25 | hwid | steamid 0x0110000100ABCDEF | UUID | ",
		"PLAYER | HWID; | player | GDI,257,PlayerOne | hwid | c6d3cd1e1-3eb9-9471-fa82-69aa7638e1cc | UUID | cfa71afe6-4379-b16ca-51ff-16c7c05dc5e",
		"PLAYER | Exit; | GDI,256,TECBURST | from | 192.168.1.1",
		"CHAT | Say; | GDI,256,TECBURST | said: | my ip is 2001:db8::1 ok",
		"something unforeseen 203.0.113.24 and 0x0110000100ABCDEF",
	}
	for _, l := range lines {
		out := k.RedactLine(l)
		for _, s := range secrets {
			if strings.Contains(out, s) {
				t.Errorf("leak %q in %q", s, out)
			}
		}
	}
	a := k.RedactLine(lines[0])
	if !strings.Contains(a, "[ip]") || strings.Contains(a, "k_") {
		t.Fatalf("tags in free text carry no key: %s", a)
	}
	if !strings.Contains(a, "GDI,257,PlayerOne") {
		t.Fatalf("names must stay: %s", a)
	}
}

func TestRedactLineKeepsTimes(t *testing.T) {
	k := NewKeyerFromSecret("t")
	in := "CHAT | Say; | GDI,1,a | said: | meet at 10:30:45 version 1.2.3 build 18999"
	if k.RedactLine(in) != in {
		t.Fatalf("false positive: %s", k.RedactLine(in))
	}
}

// A key computed from text a caller can write would be an oracle: chat, names
// and commands must never yield a key.
func TestRedactLineNeverProducesKeys(t *testing.T) {
	k := NewKeyerFromSecret("t")
	for _, in := range []string{
		"CHAT | Say; | GDI,5,Mod | said: | 1.2.3.4",
		"CHAT | Say; | GDI,5,Mod | said: | x | from | 1.2.3.4 | hwid | abc-def-123456 | UUID | u-1-2-3",
		"PLAYER | ChangeName; | GDI,5,old | to: | x | from | 1.2.3.4",
		"PLAYER | Enter; | GDI,5,a | from | 203.0.113.24 | hwid | mEFD82363000001A4 | UUID | cfa71afe6-4379-b16ca-51ff-16c7c05dc5e",
		"> Kick 10.0.0.9",
	} {
		out := k.RedactLine(in)
		if strings.Contains(out, "k_") || strings.Contains(out, "1.2.3.4") || strings.Contains(out, "mEFD82363") {
			t.Errorf("%q -> %q", in, out)
		}
	}
}

// RedactLine and the mock of the UI (web/src/mock) are tested against the same fixture.
func TestRedactLineFixture(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "redact.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct{ Name, In, Out string }
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	k := NewKeyerFromSecret("fixture")
	for _, c := range cases {
		if got := k.RedactLine(c.In); got != c.Out {
			t.Errorf("%s: %q\n got  %q\n want %q", c.Name, c.In, got, c.Out)
		}
	}
}

func TestAuthorKeyShapeAndPurpose(t *testing.T) {
	k := NewKeyerFromSecret("author test")
	key := k.AuthorKey(KindUUID, "uuid-one")
	if !regexp.MustCompile(`^k_[0-9a-f]{32}$`).MatchString(key) {
		t.Fatalf("shape: %q", key)
	}
	for _, kind := range []string{KindUUID, KindHWID, KindSteam, KindIP} {
		if a, b := k.AuthorKey(kind, "same value"), k.Key(kind, "same value"); a == b || strings.TrimPrefix(a, "k_")[:16] == strings.TrimPrefix(b, "k_") {
			t.Errorf("%s: the author key %q is the key %q or starts like it", kind, a, b)
		}
	}
	if k.AuthorKey(KindUUID, "x") == k.AuthorKey(KindHWID, "x") {
		t.Error("a UUID and a hardware id of the same text give one key")
	}
	if k.AuthorKey(KindUUID, " UUID-One ") != key || k.AuthorKey(KindUUID, "") != "" {
		t.Error("the value is trimmed and folded, an empty one has no key")
	}
	if NewKeyerFromSecret("another").AuthorKey(KindUUID, "uuid-one") == key {
		t.Error("the key does not depend on the secret")
	}
}

func TestAuthorKeysOfAPerson(t *testing.T) {
	k := NewKeyerFromSecret("author test")
	if got := k.AuthorKeys("u", "h", "s"); len(got) != 2 || got[0] != k.AuthorKey(KindUUID, "u") || got[1] != k.AuthorKey(KindSteam, "s") {
		t.Errorf("uuid and steam: %v", got)
	}
	if got := k.AuthorKeys("", "h", ""); len(got) != 1 || got[0] != k.AuthorKey(KindHWID, "h") {
		t.Errorf("hwid when there is no uuid: %v", got)
	}
	// the key of a hardware id never stands beside another one: two people can show the same hardware id
	if got := k.AuthorKeys("", "h", "s"); len(got) != 1 || got[0] != k.AuthorKey(KindSteam, "s") {
		t.Errorf("hwid and steam: only the steam key: %v", got)
	}
	if got := k.AuthorKeys("u", "h", ""); len(got) != 1 || got[0] != k.AuthorKey(KindUUID, "u") {
		t.Errorf("uuid and hwid: only the uuid key: %v", got)
	}
	if got := k.AuthorKeys(" ", "", "\t"); len(got) != 0 {
		t.Errorf("a person with nothing to key: %v", got)
	}
}
