// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

//go:build unix

package store

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func logTo(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &buf
}

func mode(t *testing.T, path string) os.FileMode {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

func TestDatabaseFilesAreOwnerOnlyFromTheStart(t *testing.T) {
	// a folder the operator made himself: open to others, as mkdir leaves it
	dir := filepath.Join(t.TempDir(), "data")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	old := syscall.Umask(0o022)
	defer syscall.Umask(old)
	logs := logTo(t)
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetSetting("k", "v"); err != nil { // writes the -wal file
		t.Fatal(err)
	}
	for _, name := range []string{"panel.db", "panel.db-wal", "panel.db-shm"} {
		if m := mode(t, filepath.Join(dir, name)); m&0o077 != 0 {
			t.Errorf("%s is %o, others can read it", name, m)
		}
	}
	if !strings.Contains(logs.String(), "open to other") {
		t.Errorf("no warning for a data folder open to others; log: %q", logs.String())
	}
	if n := strings.Count(logs.String(), "open to other"); n != 1 {
		t.Errorf("%d warnings, want one", n)
	}
}

func TestExistingDatabaseIsCorrectedAtStart(t *testing.T) {
	dir := t.TempDir()
	os.Chmod(dir, 0o700)
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	st.SetSetting("k", "v")
	st.Close()
	for _, name := range []string{"panel.db", "panel.db-wal", "panel.db-shm"} { // an install from before this check
		p := filepath.Join(dir, name)
		if _, err := os.Stat(p); err == nil {
			os.Chmod(p, 0o644)
		}
	}
	os.Chmod(filepath.Join(dir, "panel.db"), 0o644)
	logs := logTo(t)
	st, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if m := mode(t, filepath.Join(dir, "panel.db")); m != 0o600 {
		t.Errorf("panel.db is %o after start, want 600", m)
	}
	if strings.Contains(logs.String(), "open to other") {
		t.Errorf("a private folder got a warning: %q", logs.String())
	}
}
