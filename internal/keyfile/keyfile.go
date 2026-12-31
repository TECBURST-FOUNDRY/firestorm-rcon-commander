// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Package keyfile loads or creates a random 32-byte key file (mode 0600) in the
// data directory; the identifier key and the keys of the sealed secrets use it.
package keyfile

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// Size is the key length in bytes.
const Size = 32

// Guard, when set, is asked about every key Load returns: file name, the key and whether Load just made it. An error
// refuses the key (a key Load just made is removed again). The commander sets it on PostgreSQL, where the data
// directory is not part of the database: an empty one would otherwise silently make every sealed value unreadable.
// SQLite keeps no guard (the key file and the database live in the same directory).
var Guard func(file string, key []byte, created bool) error

// Load reads <dir>/<name>. Only when the file does not exist is a random key
// created (mode 0600, never over an existing file). A file that exists but is
// short or unreadable is an error: replacing it would make everything sealed
// with the old key unreadable, so the operator restores or removes it.
func Load(dir, name string) ([]byte, error) {
	path := filepath.Join(dir, name)
	b, err := os.ReadFile(path)
	switch {
	case err == nil:
		if len(b) < Size {
			return nil, fmt.Errorf("key file %s is %d bytes, want %d: restore it from a backup (or remove it to start with a new key; what it protected is then lost)", path, len(b), Size)
		}
		if allZero(b[:Size]) { // what a power cut leaves of a file that was never synced
			return nil, fmt.Errorf("key file %s holds only zeros (a write that was interrupted): restore it from a backup, or remove it to start with a new key (what it protected is then lost)", path)
		}
		if Guard != nil {
			if err := Guard(name, b[:Size], false); err != nil {
				return nil, err
			}
		}
		return b[:Size], nil
	case !errors.Is(err, fs.ErrNotExist):
		return nil, fmt.Errorf("key file %s: %w", path, err)
	}
	b = make([]byte, Size)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	if err := writeNew(dir, path, name, b); err != nil {
		return nil, err
	}
	if Guard != nil {
		if err := Guard(name, b, true); err != nil {
			os.Remove(path) // a key the database does not know is not kept
			return nil, err
		}
	}
	return b, nil
}

func allZero(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
}

// writeNew puts key at path (mode 0600) so that a power cut leaves either no file or the whole one: a temporary file
// in the same folder, Sync, rename, Sync of the folder (not possible on Windows, where the rename itself is logged).
// It never replaces a file that appeared in the meantime.
func writeNew(dir, path, name string, key []byte) error {
	f, err := os.CreateTemp(dir, name+".tmp*") // mode 0600
	if err != nil {
		return fmt.Errorf("key file %s: %w", path, err)
	}
	tmp := f.Name()
	fail := func(err error) error {
		f.Close()
		os.Remove(tmp)
		return fmt.Errorf("key file %s: %w", path, err)
	}
	if _, err := f.Write(key); err != nil {
		return fail(err)
	}
	if err := f.Sync(); err != nil {
		return fail(err)
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("key file %s: %w", path, err)
	}
	if _, err := os.Lstat(path); err == nil {
		os.Remove(tmp)
		return fmt.Errorf("key file %s: %w", path, fs.ErrExist)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("key file %s: %w", path, err)
	}
	_ = syncDir(dir) // some file systems (network shares) refuse it: the key is whole all the same, only the rename may be late
	return nil
}
