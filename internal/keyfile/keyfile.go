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
	"time"
)

// Size is the key length in bytes.
const Size = 32

// Guard, when set, is asked about every key Load returns: file name, the key and whether Load just made it. An error
// refuses the key (a key Load just made is removed again). The commander sets it on PostgreSQL, where the data
// directory is not part of the database: an empty one would otherwise silently make every sealed value unreadable.
// SQLite keeps no guard (the key file and the database live in the same directory); the key of the RCON passwords is
// looked for before it is loaded there (store.MissingKey).
var Guard func(file string, key []byte, created bool) error

// Load reads <dir>/<name>. Only when the file does not exist is a random key
// created (mode 0600, never over an existing file). A file that exists but is
// short or unreadable is an error: replacing it would make everything sealed
// with the old key unreadable, so the operator restores or removes it.
// When several processes create it at once, one key wins and all return it.
func Load(dir, name string) ([]byte, error) {
	path := filepath.Join(dir, name)
	b, err := read(path)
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
		removeLeftover(dir, path, name)
		return b[:Size], nil
	case !errors.Is(err, fs.ErrNotExist):
		return nil, fmt.Errorf("key file %s: %w", path, err)
	}
	b = make([]byte, Size)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	switch err := writeNew(dir, path, name, b); {
	case errors.Is(err, fs.ErrExist): // another process was faster: its key is the one
		if _, serr := os.Stat(path); serr != nil {
			return nil, fmt.Errorf("key file %s: %w", path, serr)
		}
		return Load(dir, name)
	case err != nil:
		return nil, err
	}
	if Guard != nil {
		if err := Guard(name, b, true); err != nil {
			_ = os.Remove(path) // a key the database does not know is not kept
			return nil, err
		}
	}
	return b, nil
}

// removeLeftover removes the temporary name of the key that a crash between link and remove left (writeNew). Only a
// second name of the very same file goes.
func removeLeftover(dir, path, name string) {
	key, err := os.Lstat(path)
	if err != nil {
		return
	}
	tmps, _ := filepath.Glob(filepath.Join(dir, name+".tmp*"))
	for _, tmp := range tmps {
		if fi, err := os.Lstat(tmp); err == nil && os.SameFile(fi, key) {
			_ = os.Remove(tmp)
		}
	}
}

// settle is how long read waits for a file that is too short: writeNew of another process may be at it.
const settle = 500 * time.Millisecond

func read(path string) ([]byte, error) {
	for end := time.Now().Add(settle); ; time.Sleep(10 * time.Millisecond) {
		b, err := os.ReadFile(path)
		if err != nil || len(b) >= Size || time.Now().After(end) {
			return b, err
		}
	}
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
// in the same folder, Sync, a hard link with the final name, Sync of the folder (not possible on Windows, where the
// file system logs the link). Unlike a rename, a link never replaces a file that appeared in the meantime: the error
// is fs.ErrExist then.
func writeNew(dir, path, name string, key []byte) error {
	f, err := os.CreateTemp(dir, name+".tmp*") // mode 0600
	if err != nil {
		return fmt.Errorf("key file %s: %w", path, err)
	}
	tmp := f.Name()
	fail := func(err error) error {
		_ = f.Close()
		_ = os.Remove(tmp)
		return fmt.Errorf("key file %s: %w", path, err)
	}
	if _, err := f.Write(key); err != nil {
		return fail(err)
	}
	if err := f.Sync(); err != nil {
		return fail(err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("key file %s: %w", path, err)
	}
	err = link(tmp, path)
	_ = os.Remove(tmp)
	if err != nil && !errors.Is(err, fs.ErrExist) { // no hard links here (FAT, some network shares)
		err = writeExclusive(path, key)
	}
	if err != nil {
		return fmt.Errorf("key file %s: %w", path, err)
	}
	_ = syncDir(dir) // some file systems (network shares) refuse it: the key is whole all the same, only the name may be late
	return nil
}

// link is os.Link (a variable for tests).
var link = os.Link

// writeExclusive makes the file itself, only when there is none. A power cut can leave a short file, which Load
// refuses.
func writeExclusive(path string, key []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(key)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(path) // ours: nobody else could make it meanwhile
	}
	return err
}
