// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package keyfile

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestLoadCreatesAnAbsentKeyOnceAndReadsItBack(t *testing.T) {
	dir := t.TempDir()
	a, err := Load(dir, "k")
	if err != nil || len(a) != Size {
		t.Fatalf("create: %v %d", err, len(a))
	}
	if fi, _ := os.Stat(filepath.Join(dir, "k")); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
	b, err := Load(dir, "k")
	if err != nil || !bytes.Equal(a, b) {
		t.Fatalf("read back: %v", err)
	}
}

// A key file that exists but is short or unreadable is never replaced: every secret sealed with it would be lost.
func TestLoadNeverReplacesAnExistingShortOrUnreadableKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "k")
	os.WriteFile(path, []byte("short"), 0o600)
	if _, err := Load(dir, "k"); err == nil {
		t.Fatal("a truncated key was accepted or replaced")
	}
	if got, _ := os.ReadFile(path); string(got) != "short" {
		t.Fatalf("the file was rewritten: %q", got)
	}
	os.Remove(path)
	os.Mkdir(path, 0o700) // a directory in the way: unreadable
	if _, err := Load(dir, "k"); err == nil {
		t.Fatal("an unreadable key was replaced")
	}
}

// A key of only zeros is what a power cut leaves of an unsynced file: refused with a message that says what to do, and
// never replaced. A good key loads unchanged.
func TestLoadRefusesAKeyOfOnlyZeros(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "k")
	os.WriteFile(path, make([]byte, Size), 0o600)
	_, err := Load(dir, "k")
	if err == nil || !strings.Contains(err.Error(), "zeros") || !strings.Contains(err.Error(), "restore") {
		t.Fatalf("zeros: %v", err)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, make([]byte, Size)) {
		t.Fatal("the file was rewritten")
	}
	good := append([]byte{0, 0, 0, 1}, make([]byte, Size)...) // longer than a key, mostly zeros, not only zeros
	os.WriteFile(path, good, 0o600)
	k, err := Load(dir, "k")
	if err != nil || !bytes.Equal(k, good[:Size]) {
		t.Fatalf("a good key: %v", err)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, good) {
		t.Fatal("a good key was changed")
	}
}

// A created key leaves no temporary file behind, and a failed one leaves nothing either.
func TestLoadLeavesNoTemporaryFile(t *testing.T) {
	dir := t.TempDir()
	if _, err := Load(dir, "k"); err != nil {
		t.Fatal(err)
	}
	if es, _ := os.ReadDir(dir); len(es) != 1 {
		t.Fatalf("%d entries after a create", len(es))
	}
	fresh := t.TempDir()
	Guard = func(string, []byte, bool) error { return os.ErrInvalid }
	defer func() { Guard = nil }()
	if _, err := Load(fresh, "k"); err == nil {
		t.Fatal("the guard was not asked")
	}
	if es, _ := os.ReadDir(fresh); len(es) != 0 {
		t.Fatalf("%d entries after a refused key", len(es))
	}
}

// A crash between link and remove leaves a second name of the key: the next load removes it, and no other file.
func TestLoadRemovesTheLeftoverOfACrash(t *testing.T) {
	dir := t.TempDir()
	if _, err := Load(dir, "k"); err != nil {
		t.Fatal(err)
	}
	same, other := filepath.Join(dir, "k.tmp1"), filepath.Join(dir, "k.tmp2")
	if err := os.Link(filepath.Join(dir, "k"), same); err != nil {
		t.Skip("no hard links here")
	}
	os.WriteFile(other, []byte("something else"), 0o600)
	if _, err := Load(dir, "k"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(same); err == nil {
		t.Error("the leftover is still there")
	}
	for _, p := range []string{other, filepath.Join(dir, "k")} {
		if _, err := os.Stat(p); err != nil {
			t.Error(err)
		}
	}
}

// Many callers create the key at once: one key wins, everybody gets it, and it is the one on disk. Also where the file
// system has no hard links.
func TestConcurrentCreationGivesEverybodyTheKeyOnDisk(t *testing.T) {
	defer func(l func(string, string) error) { link = l }(link)
	for name, l := range map[string]func(string, string) error{"hard link": os.Link, "no hard links": func(string, string) error { return errors.ErrUnsupported }} {
		t.Run(name, func(t *testing.T) {
			link = l
			for range 50 {
				dir := t.TempDir()
				keys, errs := make([][]byte, 16), make([]error, 16)
				var wg sync.WaitGroup
				start := make(chan struct{})
				for i := range keys {
					wg.Go(func() { <-start; keys[i], errs[i] = Load(dir, "k") })
				}
				close(start)
				wg.Wait()
				disk, err := os.ReadFile(filepath.Join(dir, "k"))
				if err != nil {
					t.Fatal(err)
				}
				for i := range keys {
					if errs[i] != nil || !bytes.Equal(keys[i], disk) {
						t.Fatalf("caller %d: %v, a key that is not the one on disk", i, errs[i])
					}
				}
				if es, _ := os.ReadDir(dir); len(es) != 1 {
					t.Fatalf("%d entries", len(es))
				}
			}
		})
	}
}
