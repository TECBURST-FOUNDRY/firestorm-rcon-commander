// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package store

import (
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// KeyMismatchError is a key file that does not fit the database: the values sealed with the key stay unreadable.
type KeyMismatchError struct {
	File string
	// Missing: the file is not there (MissingKey), or was not and the new key does not count (KeyGuard).
	Missing bool
	// Also are the other key files that are missing while the database holds values sealed with them.
	Also []string
	// Lost says what is lost when the program starts with a new key.
	Lost string
}

func (e *KeyMismatchError) Error() string {
	what := "does not belong to this database"
	if e.Missing {
		what = "is missing from the data directory"
	}
	also := ""
	if len(e.Also) > 0 {
		also = fmt.Sprintf(" Also missing, and needed for other sealed values: %s; restore them too.", strings.Join(e.Also, ", "))
	}
	return fmt.Sprintf("the key file %s %s: the database holds values sealed with another key. Restore %s from your backup into the data directory "+
		"(the data directory of the database you use; PostgreSQL does not keep it).%s To start anyway with a new key, run with -accept-new-keys: %s",
		e.File, what, e.File, also, e.Lost)
}

// ErrKeyUnchecked is returned when a key cannot be checked against the database.
var ErrKeyUnchecked = errors.New("a key file could not be checked against the database")

// keyCheckSetting is the settings key that holds the check value of a key file.
func keyCheckSetting(file string) string { return "key-check:" + file }

// KeyInfo describes one key file for the guard and the copy.
type KeyInfo struct {
	// Lost says what is lost when the program starts with a new key.
	Lost string
	// Sealed is a SELECT that returns 1 when the database holds values sealed with this key, else 0. "" when
	// nothing in the database is sealed with it (a new key then costs nothing the database could notice).
	Sealed string
}

// hasSealed reports whether the database holds values sealed with the key file.
func hasSealed(q interface {
	QueryRow(string, ...any) *sql.Row
}, k KeyInfo) (bool, error) {
	if k.Sealed == "" {
		return false, nil
	}
	var n int
	if err := q.QueryRow(k.Sealed).Scan(&n); err != nil {
		return false, err
	}
	return n != 0, nil
}

// MissingKey refuses (KeyMismatchError) a data directory without the key file while the database holds values sealed
// with it; the error also names the other files of keys that are missing in this way. It is asked before any key file
// is loaded, so no new key is made. It works on both databases.
func (s *Store) MissingKey(dir, file string, keys map[string]KeyInfo) error {
	missing := func(f string) (bool, error) {
		if _, err := os.Lstat(filepath.Join(dir, f)); !errors.Is(err, fs.ErrNotExist) {
			return false, nil // loading the file reports what is wrong with it
		}
		sealed, err := hasSealed(s.DB, keys[f])
		if err != nil {
			return false, fmt.Errorf("%w (%s): %w", ErrKeyUnchecked, f, err)
		}
		return sealed, nil
	}
	if gone, err := missing(file); err != nil || !gone {
		return err
	}
	e := &KeyMismatchError{File: file, Missing: true, Lost: keys[file].Lost}
	for f := range keys {
		gone, err := missing(f)
		if err != nil {
			return err
		}
		if gone && f != file {
			e.Also = append(e.Also, f)
		}
	}
	sort.Strings(e.Also)
	return e
}

// KeyGuard returns the check that runs whenever a key file is loaded (keyfile.Guard) on PostgreSQL. The first time a
// key is used its check value (KeyCheck) is stored; after that a key that does not fit is refused, so an empty or wrong
// data directory cannot silently make every sealed value unreadable. A key the program has just made for a database
// that holds values sealed with that file, but no check value (a database filled by something that did not store
// them), is refused too. acceptNew replaces the stored check (-accept-new-keys). A database that does not answer
// refuses too.
func (s *Store) KeyGuard(acceptNew bool, keys map[string]KeyInfo) func(file string, key []byte, created bool) error {
	return func(file string, key []byte, created bool) error {
		want := KeyCheck(key)
		have, found, err := s.SettingErr(keyCheckSetting(file))
		if err != nil {
			return fmt.Errorf("%w (%s): %w", ErrKeyUnchecked, file, err)
		}
		switch {
		case !found:
			if created && !acceptNew {
				sealed, err := hasSealed(s.DB, keys[file])
				if err != nil {
					return fmt.Errorf("%w (%s): %w", ErrKeyUnchecked, file, err)
				}
				if sealed { // a new key where sealed values exist: they would all become unreadable
					return &KeyMismatchError{File: file, Missing: true, Lost: keys[file].Lost}
				}
			}
			// the first use of this key; a parallel start would write the same value or one the other refuses
			if _, err := s.DB.Exec(`INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO NOTHING`, keyCheckSetting(file), want); err != nil {
				return fmt.Errorf("%w (%s): %w", ErrKeyUnchecked, file, err)
			}
			return nil
		case have == want:
			return nil
		case acceptNew:
			log.Printf("key file %s: a new key replaces the one the database remembers (-accept-new-keys); %s", file, keys[file].Lost)
			_, err := s.DB.Exec(`UPDATE settings SET value=? WHERE key=?`, want, keyCheckSetting(file))
			return err
		}
		return &KeyMismatchError{File: file, Missing: created, Lost: keys[file].Lost}
	}
}
