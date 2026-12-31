// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package keyfile

// syncDir does nothing on Windows: a folder cannot be opened for Sync there, and the file system logs the new name.
func syncDir(string) error { return nil }
