// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

//go:build !windows

package config

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Windows has no syscall.Mkfifo: the FIFO test runs where FIFOs exist.
// m2: a FIFO named as a secret file does not hang the apply (the open does not block, the descriptor says it is
// not a regular file).
func TestSecretFileFIFODoesNotHang(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	fifo := filepath.Join(dir, "secrets", "kc.secret")
	os.MkdirAll(filepath.Dir(fifo), 0o700)
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skip("no FIFOs here:", err)
	}
	for _, restrict := range []string{"", filepath.Dir(fifo)} {
		done := make(chan string, 1)
		go func() { _, why := readSecretFile(fifo, restrict); done <- why }()
		select {
		case why := <-done:
			if !strings.Contains(why, "not a regular file") {
				t.Fatalf("restrict=%q: %q", restrict, why)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("restrict=%q: the read hangs on a FIFO", restrict)
		}
	}
}
