// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package instance

import (
	"bytes"
	"context"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// syncBuf is a log sink the test can read while the instance writes.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// programLogInto sends the program log (the standard logger) to a buffer for the test.
func programLogInto(t *testing.T) *syncBuf {
	t.Helper()
	b := &syncBuf{}
	old := log.Writer()
	log.SetOutput(b)
	t.Cleanup(func() { log.SetOutput(old) })
	return b
}

// sharedLog is what everybody who may read the server's log sees.
func sharedLog(e *env) string {
	back, _, cancel := e.in.SubscribeLog(0)
	defer cancel()
	var sb strings.Builder
	for _, l := range back {
		sb.WriteString(l.Text + "\n")
	}
	return sb.String()
}

// The shared log says only that the update failed, with the exit code; the hidden path and the output go to the
// program log.
func TestFailedUpdateKeepsPathAndOutputOutOfTheSharedLog(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("needs /bin/sh")
	}
	prog := programLogInto(t)
	script := filepath.Join(t.TempDir(), "hidden-update-path.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho SECRET-OUTPUT-LINE\nexit 3\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	d := &ctxDriver{}
	e := setup(t, func(c *Config, deps *Deps) { deps.Driver = d; c.UpdateCommand = script })
	eventually(t, "online", func() bool { return e.in.Summary().State == "online" })
	e.setPlayers()
	e.in.SetPending("update")
	eventually(t, "the game is started again", func() bool { return len(d.done()) == 2 })
	shared := sharedLog(e)
	if !strings.Contains(shared, "update command failed (exit code 3)") {
		t.Errorf("shared log lacks the outcome:\n%s", shared)
	}
	for _, leak := range []string{"SECRET-OUTPUT-LINE", "hidden-update-path", script} {
		if strings.Contains(shared, leak) {
			t.Errorf("shared log leaks %q:\n%s", leak, shared)
		}
	}
	if p := prog.String(); !strings.Contains(p, "SECRET-OUTPUT-LINE") || !strings.Contains(p, "hidden-update-path") {
		t.Errorf("program log lacks the detail:\n%s", p)
	}
}

// A failed stop is no reason to leave the game down, and the shared log does not carry the driver's output.
func TestFailedStopIsStartedAgainAndKeepsDetailInTheProgramLog(t *testing.T) {
	prog := programLogInto(t)
	d := &stopDriver{inStop: make(chan struct{}), running: true}
	e := setup(t, func(c *Config, deps *Deps) {
		deps.Driver = d
		c.UpdateCommand = "/opt/update.sh"
		deps.RunCommand = func(ctx context.Context, _ []string) (string, error) {
			t.Error("the update ran after a failed stop")
			return "", nil
		}
	})
	old := updateTimeout
	updateTimeout = 100 * time.Millisecond // the stop is cut short
	t.Cleanup(func() { updateTimeout = old })
	eventually(t, "online", func() bool { return e.in.Summary().State == "online" })
	e.setPlayers()
	e.in.SetPending("update")
	eventually(t, "the game runs again", func() bool {
		d.mu.Lock()
		defer d.mu.Unlock()
		return len(d.did) >= 2 && d.running
	})
	eventually(t, "the failure is logged", func() bool { return strings.Contains(sharedLog(e), "stop failed") })
	if strings.Contains(sharedLog(e), "context") || !strings.Contains(prog.String(), "stop failed:") {
		t.Errorf("shared:\n%s\nprogram:\n%s", sharedLog(e), prog.String())
	}
}

// "Offline" says why: the shared log names the category, the path of the password file stays in the program log.
func TestOfflineSaysWhyWithoutTheHiddenPath(t *testing.T) {
	prog := programLogInto(t)
	missing := filepath.Join(t.TempDir(), "hidden-dir", "rcon.pw")
	e := setup(t, func(c *Config, deps *Deps) { c.Password, c.PasswordFile = "", missing })
	eventually(t, "the cause is logged", func() bool { return strings.Contains(sharedLog(e), "offline: the RCON password could not be read") })
	if got := e.in.Problem(); got != "password_unreadable" {
		t.Errorf("problem %q", got)
	}
	if s := sharedLog(e); strings.Contains(s, "hidden-dir") || strings.Contains(s, missing) {
		t.Errorf("shared log leaks the path:\n%s", s)
	}
	// the program log is written after the shared one
	eventually(t, "the program log has the detail", func() bool { return strings.Contains(prog.String(), missing) })
}
