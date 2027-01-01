// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package store

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
)

// ErrDataDirInUse is returned when another commander holds the data folder.
var ErrDataDirInUse = errors.New("the commander is already running with this data folder")

// ErrNewerDatabase is returned when the database was made by a newer program than this one.
var ErrNewerDatabase = errors.New("the database is newer than this program")

// lockFileName is the file in the data folder that the running commander holds locked. It stays after the
// commander ends (an empty file); the lock does not: the system drops it when the process dies, however it died.
const lockFileName = "panel.lock"

// OpenLocked is Open for the commander itself: it first takes the lock of the data folder, so that a second
// commander on the same SQLite database is refused with ErrDataDirInUse. Two of them would each cache the rights
// and settings they read, and a right removed in one would still work in the other. The lock is held until Close.
// The recovery commands use Open: they run when no commander is up.
func OpenLocked(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	unlock, err := lockFile(filepath.Join(dir, lockFileName))
	if err != nil {
		if errors.Is(err, errLockHeld) {
			return nil, fmt.Errorf("%w (%s). Close the other window first, or start this one with its own -data folder", ErrDataDirInUse, dir)
		}
		return nil, fmt.Errorf("lock the data folder: %w", err)
	}
	s, err := Open(dir)
	if err != nil {
		unlock()
		return nil, err
	}
	s.unlock = unlock
	return s, nil
}

// errLockHeld is what lockFile returns when another holder has the lock.
var errLockHeld = errors.New("lock held")

// errNewer is the refusal to run on a database newer than the program: both versions are named.
func errNewer(stored, known int) error {
	return fmt.Errorf("%w: it has schema version %d and this program only knows version %d; start the newer program, or restore a backup made before the upgrade", ErrNewerDatabase, stored, known)
}

// privateFiles brings the database and its side files to mode 0600 before SQLite opens them (SQLite gives the
// -wal and -shm files the mode of the database file), and warns, once, when the data folder is open to others.
// A database file that does not exist yet is created empty with 0600: SQLite takes an empty file as a new database.
func privateFiles(path string) {
	if fi, err := os.Stat(filepath.Dir(path)); err == nil && openToOthers(fi) {
		log.Printf("store: the data folder %s is open to other accounts on this computer (mode %o); the database inside is private, but run: chmod 700 %s", filepath.Dir(path), fi.Mode().Perm(), filepath.Dir(path)) //nolint:gosec // G706: the folder the operator named
	}
	if f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600); err == nil {
		_ = f.Close() // nothing was written
	}
	for _, p := range []string{path, path + "-wal", path + "-shm", path + "-journal"} {
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() && fi.Mode().Perm() != 0o600 {
			if err := os.Chmod(p, 0o600); err != nil {
				log.Printf("store: cannot make %s private: %v", p, err) //nolint:gosec // G706: the folder the operator named
			}
		}
	}
}
