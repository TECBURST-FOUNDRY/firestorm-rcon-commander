// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package instance

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// ctxDriver is a service driver whose calls fail once their context has ended, like systemctl under a deadline.
type ctxDriver struct {
	mu  sync.Mutex
	did []string
}

func (d *ctxDriver) Kind() string                           { return "systemd" }
func (d *ctxDriver) Status(context.Context) (string, error) { return "active", nil }
func (d *ctxDriver) Do(ctx context.Context, a string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	d.mu.Lock()
	d.did = append(d.did, a)
	d.mu.Unlock()
	return "", nil
}
func (d *ctxDriver) done() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.did...)
}

// An update that runs into its time limit used to start the game with the expired context: it stayed down.
func TestGameStartsAfterTheUpdateRanOutOfTime(t *testing.T) {
	old := updateTimeout
	updateTimeout = 150 * time.Millisecond
	t.Cleanup(func() { updateTimeout = old })
	d := &ctxDriver{}
	e := setup(t, func(c *Config, deps *Deps) {
		deps.Driver = d
		c.UpdateCommand = "/opt/update.sh"
		deps.RunCommand = func(ctx context.Context, _ []string) (string, error) { <-ctx.Done(); return "", ctx.Err() }
	})
	eventually(t, "online", func() bool { return e.in.Summary().State == "online" })
	e.setPlayers()
	e.in.SetPending("update")
	eventually(t, "the game is started again", func() bool {
		got := d.done()
		return len(got) == 2 && got[0] == "stop" && got[1] == "start"
	})
}

// While an update or restart runs, start, stop and restart are refused, and the summary says so.
func TestRuntimeIsRefusedWhileAnUpdateRuns(t *testing.T) {
	d := &ctxDriver{}
	started, release := make(chan struct{}), make(chan struct{})
	e := setup(t, func(c *Config, deps *Deps) {
		deps.Driver = d
		c.UpdateCommand = "/opt/update.sh"
		deps.RunCommand = func(ctx context.Context, _ []string) (string, error) {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
			}
			return "", nil
		}
	})
	eventually(t, "online", func() bool { return e.in.Summary().State == "online" })
	e.setPlayers()
	e.in.SetPending("update")
	<-started
	for _, a := range []string{"start", "stop", "restart"} {
		if _, err := e.in.Runtime(context.Background(), a); !errors.Is(err, ErrBusy) {
			t.Errorf("%s during the update: %v", a, err)
		}
	}
	if got := e.in.Summary().Service; got != "updating" {
		t.Errorf("service while updating: %q", got)
	}
	if got := d.done(); len(got) != 1 || got[0] != "stop" { // the update's own stop only
		t.Errorf("service calls: %v", got)
	}
	close(release)
	eventually(t, "the update is over", func() bool { return e.in.Summary().Service != "updating" })
	if _, err := e.in.Runtime(context.Background(), "restart"); err != nil {
		t.Errorf("restart after the update: %v", err)
	}
}

// The update command runs in its own process group: when it is cancelled its children go too, and the read of its
// output does not wait for a child that keeps the pipe open.
func TestUpdateCommandIsKilledWithItsChildren(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("needs /bin/sh")
	}
	pidFile := filepath.Join(t.TempDir(), "pid")
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := runArgv(ctx, []string{"/bin/sh", "-c", "sleep 20 & echo $! > " + pidFile + "; wait"})
	if err == nil {
		t.Fatal("no error for a cancelled command")
	}
	if d := time.Since(start); d > 8*time.Second {
		t.Fatalf("runArgv returned after %v", d)
	}
	b, _ := os.ReadFile(pidFile)
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	if pid == 0 {
		t.Fatal("no child pid")
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat("/proc/" + strconv.Itoa(pid)); err != nil {
			return
		}
		if b, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat"); strings.Contains(string(b), ") Z ") {
			return // gone, only not yet reaped
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("the child %d of the update command is still running", pid)
}

// stopDriver: "stop" takes effect at once (systemd's job runs on its own) but systemctl only returns when the job ends;
// the caller's context ending kills systemctl, which then reports an error although the game is going down.
type stopDriver struct {
	mu      sync.Mutex
	did     []string
	inStop  chan struct{}
	running bool
}

func (d *stopDriver) Kind() string                           { return "systemd" }
func (d *stopDriver) Status(context.Context) (string, error) { return "active", nil }
func (d *stopDriver) Do(ctx context.Context, a string) (string, error) {
	d.mu.Lock()
	d.did = append(d.did, a)
	switch a {
	case "stop":
		d.running = false
	case "start":
		d.running = true
	}
	d.mu.Unlock()
	if a == "stop" {
		close(d.inStop)
		<-ctx.Done() // a slow Wine shutdown; the panel is stopped meanwhile
		return "", ctx.Err()
	}
	return "", nil
}

func TestGameStartsAfterTheStopForTheUpdateFailed(t *testing.T) {
	d := &stopDriver{inStop: make(chan struct{}), running: true}
	e := setup(t, func(c *Config, deps *Deps) {
		deps.Driver = d
		c.UpdateCommand = "/opt/update.sh"
		deps.RunCommand = func(ctx context.Context, _ []string) (string, error) { return "", nil }
	})
	eventually(t, "online", func() bool { return e.in.Summary().State == "online" })
	e.setPlayers()
	e.in.SetPending("update")
	select {
	case <-d.inStop:
	case <-time.After(3 * time.Second):
		t.Fatal("no stop")
	}
	e.in.Stop() // server removed / reconfigured / panel shut down while the game is being stopped
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.running {
		t.Fatalf("game left down: driver calls %s", strings.Join(d.did, ","))
	}
}
