// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

//go:build unix

package store

import (
	"errors"
	"io/fs"
	"log"
	"os"
	"syscall"
)

// lockFile takes an exclusive lock on the file (flock): it is dropped when the process ends. The returned function
// releases it.
func lockFile(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errLockHeld
		}
		if noLocks(err) { // some network and FUSE file systems: better without this check than not at all
			log.Printf("store: this file system has no file locks (%v): make sure that only one commander uses the data folder", err)
			return func() {}, nil
		}
		return nil, err
	}
	return func() { _ = f.Close() }, nil
}

func noLocks(err error) bool {
	return errors.Is(err, syscall.ENOLCK) || errors.Is(err, syscall.ENOSYS) || errors.Is(err, syscall.EOPNOTSUPP)
}

// openToOthers reports whether every account can reach into the folder. The group alone does not count: Kubernetes
// gives the volume to the pod's group (fsGroup), and the files inside are 0600 anyway.
func openToOthers(fi fs.FileInfo) bool { return fi.Mode().Perm()&0o007 != 0 }
