// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package instance

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/gamelog"
)

var anna = []string{"5", "Anna", "0", "50", "100", "3", "1", "3.0", "200", "10.0.0.5", "None"}

// C1: a stale one-row reply to the player poll (here: the answer of an
// abandoned console command) must not empty the player list and must not run
// a restart while a player is on.
func TestStaleReplyDoesNotRestartFullServer(t *testing.T) {
	fd := &fakeDriver{kind: "systemd"}
	e := setup(t, func(c *Config, d *Deps) { d.Driver = fd })
	e.setPlayers(anna)
	eventually(t, "player", func() bool { return e.in.Summary().Players == 1 })
	orig := e.srv.CurrentHandler()
	e.srv.SetHandler(func(cmd string) ([][]string, string) {
		if strings.HasPrefix(cmd, "ClientList") {
			time.Sleep(300 * time.Millisecond)
			return [][]string{{"Name", "Test Server", "Level", "cq-field"}}, ""
		}
		return orig(cmd)
	})
	if err := e.in.SetPending("restart"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	e.in.Console(ctx, "ClientList") // the browser tab closes while the server is slow
	cancel()
	time.Sleep(1500 * time.Millisecond)
	if len(fd.done()) != 0 {
		t.Fatalf("restart ran with a player online: %v", fd.done())
	}
	eventually(t, "player list recovered", func() bool { return e.in.Summary().Players == 1 })
}

// An answer without an ID column is not a player list, even when it comes
// from the right command.
func TestNonPlayerListAnswerIsIgnored(t *testing.T) {
	fd := &fakeDriver{kind: "systemd"}
	e := setup(t, func(c *Config, d *Deps) { d.Driver = fd })
	e.setPlayers(anna)
	eventually(t, "player", func() bool { return e.in.Summary().Players == 1 })
	var bogus atomic.Bool
	orig := e.srv.CurrentHandler()
	e.srv.SetHandler(func(cmd string) ([][]string, string) {
		if strings.HasPrefix(cmd, "ClientVarList") && bogus.Load() {
			return [][]string{{"Name", "Test Server"}}, ""
		}
		return orig(cmd)
	})
	e.in.SetPending("restart")
	bogus.Store(true)
	time.Sleep(400 * time.Millisecond)
	if len(fd.done()) != 0 || e.in.Summary().Players != 1 {
		t.Fatalf("restart %v, players %d", fd.done(), e.in.Summary().Players)
	}
}

func TestPendingNeedsTwoEmptyPolls(t *testing.T) {
	fd := &fakeDriver{kind: "systemd"}
	var emptyAnswers atomic.Int32
	e := setup(t, func(c *Config, d *Deps) { d.Driver = fd })
	e.setPlayers(anna)
	eventually(t, "player", func() bool { return e.in.Summary().Players == 1 })
	if err := e.in.SetPending("restart"); err != nil {
		t.Fatal(err)
	}
	orig := e.srv.CurrentHandler()
	e.srv.SetHandler(func(cmd string) ([][]string, string) {
		rows, errText := orig(cmd)
		if strings.HasPrefix(cmd, "ClientVarList") && len(rows) == 1 {
			emptyAnswers.Add(1)
		}
		return rows, errText
	})
	e.setPlayers() // the last player leaves
	eventually(t, "restart", func() bool { return len(fd.done()) == 1 })
	if n := emptyAnswers.Load(); n < 2 {
		t.Fatalf("restart after %d empty polls, want at least 2", n)
	}
}

// I4: an automatic update is tried once per target build.
func TestAutoUpdateDoesNotLoop(t *testing.T) {
	fd := &fakeDriver{kind: "systemd"}
	var runs atomic.Int32
	var latest atomic.Int32
	latest.Store(18999)
	e := setup(t, func(c *Config, d *Deps) {
		d.Driver = fd
		c.UpdateCommand = "/opt/update.sh"
		c.AutoUpdateWhenEmpty = true
		d.LatestBuild = func() int { return int(latest.Load()) }
		d.RunCommand = func(context.Context, []string) (string, error) {
			runs.Add(1)
			return "boom", errors.New("exit 1")
		}
	})
	e.setPlayers()
	eventually(t, "first attempt", func() bool { return runs.Load() == 1 })
	time.Sleep(600 * time.Millisecond)
	if runs.Load() != 1 {
		t.Fatalf("update ran %d times for the same build", runs.Load())
	}
	latest.Store(19000) // a newer build: one more attempt
	e.in.Recheck()
	eventually(t, "second attempt", func() bool { return runs.Load() == 2 })
}

func TestAutoUpdateCancelStays(t *testing.T) {
	fd := &fakeDriver{kind: "systemd"}
	var runs atomic.Int32
	e := setup(t, func(c *Config, d *Deps) {
		d.Driver = fd
		c.UpdateCommand = "/opt/update.sh"
		c.AutoUpdateWhenEmpty = true
		d.LatestBuild = func() int { return 18999 }
		d.RunCommand = func(context.Context, []string) (string, error) { runs.Add(1); return "", nil }
	})
	e.setPlayers(anna)
	eventually(t, "queued", func() bool { return e.in.Summary().Pending != nil })
	e.in.CancelPending()
	time.Sleep(500 * time.Millisecond)
	if e.in.Summary().Pending != nil {
		t.Fatal("cancelled automatic update was queued again")
	}
	e.setPlayers()
	time.Sleep(500 * time.Millisecond)
	if runs.Load() != 0 {
		t.Fatal("cancelled update ran")
	}
}

// M3: stopping an instance ends a running update and publishes nothing more.
func TestStopCancelsRunningUpdate(t *testing.T) {
	fd := &fakeDriver{kind: "systemd"}
	started := make(chan struct{})
	var cancelled atomic.Bool
	var changes atomic.Int32
	e := setup(t, func(c *Config, d *Deps) {
		d.Driver = fd
		c.UpdateCommand = "/opt/update.sh"
		d.OnChange = func(Summary) { changes.Add(1) }
		d.RunCommand = func(ctx context.Context, _ []string) (string, error) {
			close(started)
			<-ctx.Done()
			cancelled.Store(true)
			return "", ctx.Err()
		}
	})
	eventually(t, "online", func() bool { return e.in.Summary().State == "online" })
	e.setPlayers()
	e.in.SetPending("update")
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("update never started")
	}
	done := make(chan struct{})
	go func() { e.in.Stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Stop did not end the update")
	}
	if !cancelled.Load() {
		t.Fatal("update command not cancelled")
	}
	if got := fd.done(); len(got) == 0 || got[len(got)-1] != "start" {
		t.Fatalf("game left stopped: %v", got)
	}
	n := changes.Load()
	e.in.notify()
	e.in.Recheck()
	if changes.Load() != n {
		t.Fatal("summary published after Stop")
	}
}

func TestNoSpawnAfterStop(t *testing.T) {
	e := setup(t, nil)
	eventually(t, "online", func() bool { return e.in.Summary().State == "online" })
	e.in.Stop()
	ran := false
	e.in.spawn(func(context.Context) { ran = true })
	time.Sleep(20 * time.Millisecond)
	if ran {
		t.Fatal("goroutine started after Stop")
	}
}

// settled waits until the first poll after the connect has run.
func (e *env) settled(t *testing.T) {
	t.Helper()
	eventually(t, "first poll", func() bool {
		e.in.mu.Lock()
		defer e.in.mu.Unlock()
		return e.in.emptyPolls > 0 && !e.in.syncSessions
	})
}

// I6: identifiers come back only for the same person.
func TestRestoreOnlyForSamePerson(t *testing.T) {
	for _, tc := range []struct {
		old, now string
		want     bool
	}{{"Anna", "Anna", true}, {"Old Person", "Anna", false}} {
		e := setup(t, func(c *Config, d *Deps) { d.PlayerEvery = time.Hour })
		e.settled(t)
		e.hist.Track("s1", gamelog.Event{Kind: gamelog.KindEnter, PlayerID: "5", Name: tc.old, Team: "GDI", IP: "10.0.0.5", HWID: "HW-OLD"}, time.Now())
		e.setPlayers(anna)
		e.in.pollPlayers(context.Background())
		e.identitiesRead(t)
		p, _ := e.in.Player("5")
		if got := p.HWID == "HW-OLD"; got != tc.want {
			t.Fatalf("%q -> %q: restored=%v hwid=%q", tc.old, tc.now, got, p.HWID)
		}
	}
}

func TestFirstPollClosesSessionsOfAbsentPlayers(t *testing.T) {
	e := setup(t, func(c *Config, d *Deps) { d.PlayerEvery = time.Hour })
	e.settled(t)
	e.hist.Track("s1", gamelog.Event{Kind: gamelog.KindEnter, PlayerID: "9", Name: "Gone", IP: "8.8.8.8"}, time.Now())
	e.hist.Track("s1", gamelog.Event{Kind: gamelog.KindEnter, PlayerID: "5", Name: "Anna", IP: "10.0.0.5"}, time.Now())
	e.setPlayers(anna)
	e.in.mu.Lock()
	e.in.syncSessions = true // as after a reconnect
	e.in.mu.Unlock()
	e.in.pollPlayers(context.Background())
	e.hist.Wait() // CloseAbsent goes through the queue of player events
	if s, _ := e.hist.Latest("s1", "9"); s.LeftAt == nil {
		t.Fatal("session of a player that is not on the server stayed open")
	}
	if s, _ := e.hist.Latest("s1", "5"); s.LeftAt != nil {
		t.Fatal("session of a present player was closed")
	}
}

// M4: mutes are forgotten when the connection is lost.
func TestMutesClearedOnReconnect(t *testing.T) {
	e := setup(t, nil)
	e.setPlayers(anna)
	eventually(t, "player", func() bool { return e.in.Summary().Players == 1 })
	e.srv.Emit("RCON", "Command;", "Conn3", "executed:", "TextMute pid5")
	eventually(t, "muted", func() bool { p, _ := e.in.Player("5"); return p.Muted })
	e.srv.DropAll()
	eventually(t, "mutes forgotten", func() bool { return len(e.in.mutes.IDs()) == 0 })
	eventually(t, "back online", func() bool { p, ok := e.in.Player("5"); return ok && !p.Muted })
}

// M6
func TestRconAddr(t *testing.T) {
	for _, tc := range []struct {
		host string
		want string
	}{{"127.0.0.1", "127.0.0.1:7777"}, {"::1", "[::1]:7777"}, {"[::1]", "[::1]:7777"}, {"game.example", "game.example:7777"}} {
		if got := rconAddr(tc.host, 7777); got != tc.want {
			t.Errorf("%q: %q, want %q", tc.host, got, tc.want)
		}
	}
}

// I5
func TestReadPasswordFileLimits(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		os.WriteFile(p, []byte(content), 0o600)
		return p
	}
	if pw, err := ReadPasswordFile(write("ok", "secret\n")); err != nil || pw != "secret" {
		t.Fatalf("%q %v", pw, err)
	}
	if _, err := ReadPasswordFile(write("big", strings.Repeat("a", 300))); err == nil {
		t.Fatal("large file accepted")
	}
	if _, err := ReadPasswordFile(write("multi", "line1\nline2\n")); err == nil {
		t.Fatal("multi-line file accepted")
	}
	if _, err := ReadPasswordFile(write("empty", "\n")); err == nil {
		t.Fatal("empty file accepted")
	}
}

// M2
func TestUpdateWithoutCommand(t *testing.T) {
	fd := &fakeDriver{kind: "systemd"}
	e := setup(t, func(c *Config, d *Deps) { d.Driver = fd })
	if err := e.in.SetPending("update"); !errors.Is(err, ErrNoUpdateCommand) {
		t.Fatalf("got %v", err)
	}
}

// M7: the case of a host name is no new connection (DNS names are case-insensitive).
func TestSameConnectionIgnoresHostCase(t *testing.T) {
	a := Config{Host: "Game.Example.com", RconPort: 7777, Password: "p"}
	b := a
	b.Host = "game.example.COM"
	if !a.SameConnection(b) {
		t.Fatal("host case")
	}
	b.RconPort = 7778
	if a.SameConnection(b) {
		t.Fatal("port differs")
	}
}
