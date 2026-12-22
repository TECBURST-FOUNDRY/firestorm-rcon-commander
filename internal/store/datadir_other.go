// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

//go:build !unix && !windows

package store

import "io/fs"

// lockFile: no lock on this system (the program is not released for it); two commanders are not detected.
func lockFile(string) (func(), error) { return func() {}, nil }

func openToOthers(fs.FileInfo) bool { return false }
