// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

//go:build !windows

package config

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Windows has no syscall.Kill: the signal test runs where the signal exists.
func TestManagerReloadsOnSIGHUP(t *testing.T) {
	e := newEnv(t)
	path := filepath.Join(e.dir, "commander.yaml")
	t0 := time.Now().Add(-time.Hour)
	writeFile(t, path, strings.Replace(roleFile, "%s", "First", 1), t0)
	m := e.manager(path)
	m.PollEvery = time.Hour // only the signal can trigger the reload
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.Start(ctx)
	if !e.hasRole("First") {
		t.Fatal("not applied at start")
	}
	writeFile(t, path, strings.Replace(roleFile, "%s", "Second", 1), t0) // same mtime: only SIGHUP re-reads
	if err := syscall.Kill(os.Getpid(), syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "reload on SIGHUP", func() bool { return e.hasRole("Second") && m.Status().Trigger == "SIGHUP" })
	if m.Status().Trigger != "SIGHUP" {
		t.Fatalf("trigger %q", m.Status().Trigger)
	}
}
