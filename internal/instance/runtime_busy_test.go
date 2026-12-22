// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package instance

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// blockDriver holds its first call until release is closed (the game takes a while to shut down); panicFirst makes
// that call panic afterwards.
type blockDriver struct {
	mu         sync.Mutex
	did        []string
	release    chan struct{}
	first      bool
	panicFirst bool
}

func (d *blockDriver) Kind() string                           { return "systemd" }
func (d *blockDriver) Status(context.Context) (string, error) { return "active", nil }
func (d *blockDriver) Do(ctx context.Context, a string) (string, error) {
	d.mu.Lock()
	first := !d.first
	d.first = true
	d.did = append(d.did, a)
	d.mu.Unlock()
	if first {
		<-d.release
		if d.panicFirst {
			panic("driver")
		}
	}
	return "", nil
}

func (d *blockDriver) calls() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.did...)
}

func busyEnv(t *testing.T, d *blockDriver) *env {
	e := setup(t, func(c *Config, deps *Deps) {
		deps.Driver = d
		c.UpdateCommand = "/opt/update.sh"
		deps.RunCommand = func(ctx context.Context, _ []string) (string, error) { return "", nil }
	})
	e.setPlayers([]string{"5", "Anna", "0", "50", "100", "3", "1", "3.0", "200", "10.0.0.5", "None"})
	eventually(t, "online", func() bool { return e.in.Summary().State == "online" && e.in.Summary().Players == 1 })
	return e
}

// An admin stops the game while an update waits for the server to be empty: the update neither runs during the stop
// nor starts the game afterwards, and a second action meanwhile gets ErrBusy.
func TestAdminStopIsNotCutIntoByAPendingUpdate(t *testing.T) {
	d := &blockDriver{release: make(chan struct{})}
	e := busyEnv(t, d)
	if err := e.in.SetPending("update"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := e.in.Runtime(context.Background(), "stop"); done <- err }()
	eventually(t, "stop under way", func() bool { return len(d.calls()) == 1 })
	if _, err := e.in.Runtime(context.Background(), "start"); !errors.Is(err, ErrBusy) {
		t.Errorf("second action during a stop: %v, want ErrBusy", err)
	}
	e.setPlayers() // Anna leaves as the server shuts down; RCON still answers
	time.Sleep(500 * time.Millisecond)
	if c := d.calls(); len(c) != 1 {
		t.Errorf("the pending update cut into the stop: %v", c)
	}
	close(d.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	time.Sleep(400 * time.Millisecond)
	if c := d.calls(); len(c) != 1 {
		t.Errorf("the pending update ran after the admin stopped the server: %v", c)
	}
	if e.in.Summary().Pending != nil {
		t.Errorf("the update is still queued after the stop")
	}
}

// A pending update that is still wanted runs after an admin action that does not stop the game.
func TestPendingUpdateRunsAfterAnAdminAction(t *testing.T) {
	d := &blockDriver{release: make(chan struct{})}
	e := busyEnv(t, d)
	if err := e.in.SetPending("update"); err != nil {
		t.Fatal(err)
	}
	go e.in.Runtime(context.Background(), "start")
	eventually(t, "start under way", func() bool { return len(d.calls()) == 1 })
	e.setPlayers()
	time.Sleep(300 * time.Millisecond)
	if c := d.calls(); len(c) != 1 {
		t.Fatalf("the update ran during the admin's action: %v", c)
	}
	close(d.release)
	eventually(t, "the update ran", func() bool { return len(d.calls()) >= 3 }) // start, stop, start
}

// A driver that panics does not leave the instance busy for good.
func TestRuntimeReleasesBusyOnPanic(t *testing.T) {
	d := &blockDriver{release: make(chan struct{}), panicFirst: true}
	e := busyEnv(t, d)
	close(d.release)
	func() {
		defer func() { recover() }()
		e.in.Runtime(context.Background(), "restart")
	}()
	e.in.mu.Lock()
	busy := e.in.busy
	e.in.mu.Unlock()
	if busy {
		t.Fatal("busy stayed set after the driver panicked")
	}
	if _, err := e.in.Runtime(context.Background(), "restart"); errors.Is(err, ErrBusy) {
		t.Fatal("the next action got ErrBusy")
	}
}
