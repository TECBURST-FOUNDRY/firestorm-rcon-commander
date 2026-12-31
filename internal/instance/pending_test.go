// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package instance

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/bans"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/runtime"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

var olga = Queuer{ID: "u-olga", Name: "olga"}

// stateDriver is a fakeDriver whose service state a test sets.
type stateDriver struct {
	fakeDriver
	state atomic.Value
}

const deactivating = "deactivating"

func (d *stateDriver) Status(context.Context) (string, error) {
	if st := d.state.Load().(string); st != deactivating {
		return st, nil
	}
	return runtime.Inactive, runtime.ErrDeactivating
}

func newStateDriver() *stateDriver {
	d := &stateDriver{fakeDriver: fakeDriver{kind: "systemd"}}
	d.state.Store(runtime.Active)
	return d
}

// pendEnv is a server with a player on it, an update command and a service.
func pendEnv(t *testing.T, mod func(*Config, *Deps)) (*env, *stateDriver) {
	t.Helper()
	d := newStateDriver()
	e := setup(t, func(c *Config, deps *Deps) {
		deps.Driver, c.Runtime, c.Unit = d, "systemd", "game.service"
		c.UpdateCommand = "/opt/update.sh"
		deps.ServiceEvery, deps.StoppedGrace = 50*time.Millisecond, 100*time.Millisecond
		deps.RunCommand = func(context.Context, []string) (string, error) { return "", nil }
		if mod != nil {
			mod(c, deps)
		}
	})
	e.setPlayers(anna)
	eventually(t, "player", func() bool { return e.in.Summary().Players == 1 })
	return e, d
}

// restart is a restart of the commander: the instance ends, change is what happens meanwhile, a new one is loaded.
func (e *env) restart(t *testing.T, change func()) {
	t.Helper()
	e.in.Stop()
	if change != nil {
		change()
	}
	in, err := New(e.cfg, e.deps)
	if err != nil {
		t.Fatal(err)
	}
	q, err := LoadPending(e.st, e.cfg.ID)
	if err != nil {
		t.Fatal(err)
	}
	in.Restore(q, true)
	e.in = in
	ctx, cancel := context.WithCancel(context.Background())
	in.Start(ctx)
	t.Cleanup(func() { cancel(); in.Stop() })
}

func (e *env) stored(t *testing.T) bool {
	t.Helper()
	q, err := LoadPending(e.st, e.cfg.ID)
	if err != nil {
		t.Fatal(err)
	}
	return q != nil
}

func (e *env) audited(detail string) bool {
	rows, _, _ := e.deps.Audit.Search(audit.Query{Action: audit.Runtime, Limit: 100})
	for _, r := range rows {
		if r.ActorID == olga.ID && r.Actor == olga.Name && r.ServerID == "s1" && strings.Contains(r.Detail, detail) {
			return true
		}
	}
	return false
}

func settingsWrite(q string) bool {
	return strings.Contains(q, "settings") && (strings.Contains(q, "INSERT") || strings.Contains(q, "DELETE"))
}

func TestQueuedActionSurvivesARestart(t *testing.T) {
	for _, kind := range []string{"restart", "update"} {
		t.Run(kind, func(t *testing.T) {
			e, d := pendEnv(t, nil)
			if err := e.in.SetPendingBy(olga, kind); err != nil {
				t.Fatal(err)
			}
			since := e.in.Summary().Pending.Since
			var emptyAnswers atomic.Int32
			orig := e.srv.CurrentHandler()
			e.srv.SetHandler(func(cmd string) ([][]string, string) {
				rows, errText := orig(cmd)
				if strings.HasPrefix(cmd, "ClientVarList") && len(rows) == 1 {
					emptyAnswers.Add(1)
				}
				return rows, errText
			})
			e.restart(t, nil)
			if p := e.in.Summary().Pending; p == nil || p.Kind != kind || !p.Since.Equal(since) {
				t.Fatalf("after the restart: %+v, want %s since %v", p, kind, since)
			}
			eventually(t, "player seen", func() bool { return e.in.Summary().Players == 1 })
			time.Sleep(200 * time.Millisecond)
			if c := d.done(); len(c) != 0 {
				t.Fatalf("ran with a player on: %v", c)
			}
			e.setPlayers()
			eventually(t, "it ran", func() bool { return len(d.done()) > 0 })
			if n := emptyAnswers.Load(); n < 2 {
				t.Errorf("ran after %d empty polls", n)
			}
			if e.stored(t) || e.in.Summary().Pending != nil {
				t.Error("still queued after it started")
			}
			eventually(t, "audit row under the account that queued it", func() bool { return e.audited("started") })
		})
	}
}

// Bots do not keep a server from being empty (ServerInfo of the test server names two): the game leaves them out of
// ClientVarList, and a row with the number of a bot, as in its log ("GDI,b260,Name"), is no player either.
func TestServerWithOnlyBotsIsEmpty(t *testing.T) {
	e, d := pendEnv(t, nil)
	if err := e.in.SetPendingBy(olga, "restart"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "player seen", func() bool { s := e.in.Summary(); return s.Players == 1 && s.Bots == 2 })
	e.setPlayers([]string{"b260", "Havoc", "0", "0", "100", "3", "1", "3.0", "200", "", "None"}, []string{"b261", "Mobius", "1", "0", "0", "0", "0", "0.0", "0", "", "None"})
	eventually(t, "it ran with only bots on", func() bool { return len(d.done()) > 0 })
	if s := e.in.Summary(); s.Players != 0 {
		t.Errorf("%d players, want 0", s.Players)
	}
}

// A commander that is stopped in the middle of the action does not run it again.
func TestRunningActionIsNotRepeatedAfterARestart(t *testing.T) {
	var runs atomic.Int32
	e, _ := pendEnv(t, func(_ *Config, deps *Deps) {
		deps.RunCommand = func(ctx context.Context, _ []string) (string, error) {
			runs.Add(1)
			<-ctx.Done()
			return "", ctx.Err()
		}
	})
	if err := e.in.SetPendingBy(olga, "update"); err != nil {
		t.Fatal(err)
	}
	if !e.stored(t) {
		t.Fatal("not stored")
	}
	e.setPlayers()
	eventually(t, "update under way", func() bool { return runs.Load() == 1 })
	if e.stored(t) {
		t.Fatal("the row is still there while the action runs")
	}
	e.restart(t, nil)
	eventually(t, "online", func() bool { return e.in.Summary().State == "online" })
	time.Sleep(400 * time.Millisecond)
	if runs.Load() != 1 {
		t.Fatalf("the update ran %d times", runs.Load())
	}
}

func TestQueuedRowFollowsCancelReplaceAndStop(t *testing.T) {
	e, _ := pendEnv(t, nil)
	e.in.SetPendingBy(olga, "restart")
	if err := e.in.SetPendingBy(olga, "update"); err != nil {
		t.Fatal(err)
	}
	if q, _ := LoadPending(e.st, "s1"); q == nil || q.Kind != "update" || q.by != olga {
		t.Fatalf("replaced: %+v", q)
	}
	if ok, err := e.in.CancelPendingBy(olga); !ok || err != nil || e.stored(t) {
		t.Fatalf("after the cancel: %v %v, stored %v", ok, err, e.stored(t))
	}
	e.in.SetPendingBy(olga, "restart")
	if !e.stored(t) {
		t.Fatal("not stored")
	}
	if _, err := e.in.Runtime(context.Background(), "stop"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "row gone after the stop", func() bool { return !e.stored(t) })
}

// What happened while the commander was not running takes the reason away.
func TestRestoredActionIsDroppedWhenItsReasonIsGone(t *testing.T) {
	for name, tc := range map[string]struct {
		kind   string
		change func(e *env, d *stateDriver)
	}{
		"no service any more":    {"restart", func(e *env, d *stateDriver) { d.kind = "none"; e.cfg.Runtime = "none" }},
		"another service":        {"restart", func(e *env, _ *stateDriver) { e.cfg.Unit = "other.service" }},
		"update command removed": {"update", func(e *env, _ *stateDriver) { e.cfg.UpdateCommand = "" }},
		"update command changed": {"update", func(e *env, _ *stateDriver) { e.cfg.UpdateCommand = "/opt/other.sh" }},
		"stopped":                {"restart", func(_ *env, d *stateDriver) { d.state.Store(runtime.Inactive) }},
		"another address":        {"restart", func(e *env, _ *stateDriver) { e.cfg.Host = "localhost" }},
		"updated meanwhile": {"update", func(e *env, _ *stateDriver) {
			old := e.in.pendingRow(18000) // queued at an older build than the game has now
			if err := e.in.writePending(old); err != nil {
				panic(err)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			e, d := pendEnv(t, nil)
			if err := e.in.SetPendingBy(olga, tc.kind); err != nil {
				t.Fatal(err)
			}
			e.setPlayers(anna)
			e.restart(t, func() { tc.change(e, d) })
			eventually(t, "dropped", func() bool { return e.in.Summary().Pending == nil && !e.stored(t) })
			eventually(t, "audit row", func() bool { return e.audited("cancelled: ") })
			e.setPlayers()
			time.Sleep(300 * time.Millisecond)
			if c := d.done(); len(c) != 0 {
				t.Fatalf("ran: %v", c)
			}
		})
	}
}

// pendingRow is the waiting action as if it was queued at that build.
func (i *Instance) pendingRow(build int) *Queued {
	i.mu.Lock()
	defer i.mu.Unlock()
	c := *i.pending
	c.build = build
	return &c
}

// An update command changed while the commander runs has the same effect as one changed before a restart; the
// restart of the service does not depend on it.
func TestChangedUpdateCommandDropsOnlyTheUpdate(t *testing.T) {
	e, _ := pendEnv(t, nil)
	set := func(cmd string) { // Reconfigure would build a real driver
		e.in.mu.Lock()
		e.in.cfg.UpdateCommand = cmd
		e.in.mu.Unlock()
		e.in.Recheck()
	}
	e.in.SetPendingBy(olga, "restart")
	set("/opt/b.sh")
	if e.in.Summary().Pending == nil {
		t.Fatal("the restart was dropped")
	}
	e.in.SetPendingBy(olga, "update")
	set("/opt/c.sh")
	if e.in.Summary().Pending != nil {
		t.Fatal("the update waits for a command nobody queued")
	}
	eventually(t, "row gone", func() bool { return !e.stored(t) })
}

// The database is away: nothing claims to be queued or cancelled, and memory and row agree again afterwards.
func TestQueueAndCancelWithoutTheDatabase(t *testing.T) {
	e, _ := pendEnv(t, nil)
	storetest.FailAll(t, e.st)
	if err := e.in.SetPendingBy(olga, "restart"); !errors.Is(err, store.ErrUnavailable) {
		t.Fatalf("queue: %v", err)
	}
	if e.in.Summary().Pending != nil {
		t.Fatal("shown as queued although it is not stored")
	}
	storetest.Heal(e.st)
	if err := e.in.SetPendingBy(olga, "restart"); err != nil {
		t.Fatal(err)
	}
	storetest.FailAll(t, e.st)
	if _, err := e.in.CancelPendingBy(olga); !errors.Is(err, store.ErrUnavailable) {
		t.Fatalf("cancel: %v", err)
	}
	if e.in.Summary().Pending == nil {
		t.Fatal("shown as cancelled although the row may still be there")
	}
	// an admin's stop counts at once; its row goes when the database is back
	if _, err := e.in.Runtime(context.Background(), "stop"); err != nil {
		t.Fatal(err)
	}
	if e.in.Summary().Pending != nil {
		t.Fatal("still queued after the stop")
	}
	storetest.Heal(e.st)
	eventually(t, "row gone", func() bool { return !e.stored(t) })
}

// A due action waits for the database (a row that stays would run it again after a restart), then runs once.
func TestDueActionWaitsForTheDatabase(t *testing.T) {
	e, d := pendEnv(t, nil)
	if err := e.in.SetPendingBy(olga, "restart"); err != nil {
		t.Fatal(err)
	}
	storetest.Fail(t, e.st, settingsWrite)
	e.setPlayers()
	time.Sleep(400 * time.Millisecond)
	if c := d.done(); len(c) != 0 || e.in.Summary().Pending == nil {
		t.Fatalf("ran without the database: %v, pending %v", c, e.in.Summary().Pending)
	}
	storetest.Heal(e.st)
	eventually(t, "it ran", func() bool { return len(d.done()) == 1 })
	time.Sleep(300 * time.Millisecond)
	if c := d.done(); len(c) != 1 || e.stored(t) {
		t.Fatalf("ran %v, stored %v", c, e.stored(t))
	}
}

// While the database hangs, the polls go on and enforce bans; and a player who joined meanwhile keeps the action
// waiting, also over a restart.
func TestHangingDatabaseHoldsTheActionNotTheBans(t *testing.T) {
	e, d := pendEnv(t, nil)
	if err := e.in.SetPendingBy(olga, "restart"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.bans.Create(bans.Input{Name: "Bad", Identity: bans.Identity{IP: "10.0.0.66"}, MatchIP: true, Reach: bans.ReachAll, Reason: "x"}); err != nil {
		t.Fatal(err)
	}
	hung := make(chan struct{}, 100)
	release := storetest.Hang(t, e.st, func(q string) bool {
		if settingsWrite(q) {
			select {
			case hung <- struct{}{}:
			default:
			}
			return true
		}
		return false
	})
	e.setPlayers()
	select {
	case <-hung:
	case <-time.After(3 * time.Second):
		t.Fatal("the start never came to the database")
	}
	e.setPlayers([]string{"9", "Bad", "0", "50", "0", "0", "0", "0", "0", "10.0.0.66", "None"})
	eventually(t, "banned player kicked while the database hangs", func() bool { return len(e.kicks()) > 0 })
	release()
	time.Sleep(300 * time.Millisecond)
	if c := d.done(); len(c) != 0 || e.in.Summary().Pending == nil {
		t.Fatalf("ran with a player on: %v, pending %v", c, e.in.Summary().Pending)
	}
	eventually(t, "still stored", func() bool { return e.stored(t) })
}

// A player who joins between the delete of the row and the start: the action goes on waiting and is stored again.
func TestPlayerWhoJoinsDuringTheStartStopsIt(t *testing.T) {
	asked := make(chan struct{}, 10)
	goOn := make(chan struct{})
	e, d := pendEnv(t, func(_ *Config, deps *Deps) {
		deps.MayRun = func(string, string, string) (bool, error) {
			asked <- struct{}{}
			<-goOn
			return true, nil
		}
	})
	var once sync.Once
	letGo := func() { once.Do(func() { close(goOn) }) }
	t.Cleanup(letGo) // before the Stop of pendEnv, which waits for the answer
	if err := e.in.SetPendingBy(olga, "restart"); err != nil {
		t.Fatal(err)
	}
	e.setPlayers()
	select {
	case <-asked:
	case <-time.After(3 * time.Second):
		t.Fatal("the rights were never asked")
	}
	e.setPlayers(anna)
	eventually(t, "player seen", func() bool { return e.in.Summary().Players == 1 })
	letGo()
	time.Sleep(200 * time.Millisecond)
	if c := d.done(); len(c) != 0 || e.in.Summary().Pending == nil || !e.stored(t) {
		t.Fatalf("ran %v, pending %v, stored %v", c, e.in.Summary().Pending, e.stored(t))
	}
}

func TestRightsOfTheAccountAreCheckedAtTheStart(t *testing.T) {
	var answer atomic.Value
	answer.Store("unknown")
	e, d := pendEnv(t, func(_ *Config, deps *Deps) {
		deps.MayRun = func(server, kind, actor string) (bool, error) {
			if server != "s1" || kind != "restart" || actor != olga.ID {
				return false, nil
			}
			if answer.Load() == "unknown" {
				return false, store.ErrUnavailable
			}
			return answer.Load() == "yes", nil
		}
	})
	e.in.SetPendingBy(olga, "restart")
	e.restart(t, nil)
	e.setPlayers()
	time.Sleep(400 * time.Millisecond)
	if len(d.done()) != 0 || e.in.Summary().Pending == nil || !e.stored(t) {
		t.Fatal("an unknown answer was read as yes or as no")
	}
	answer.Store("yes")
	eventually(t, "it ran", func() bool { return len(d.done()) == 1 })
	e.setPlayers(anna)
	eventually(t, "player", func() bool { return e.in.Summary().Players == 1 && !e.in.isBusy() })
	answer.Store("no")
	if err := e.in.SetPendingBy(olga, "restart"); err != nil {
		t.Fatal(err)
	}
	e.setPlayers()
	eventually(t, "dropped", func() bool { return e.in.Summary().Pending == nil && !e.stored(t) })
	eventually(t, "audit row", func() bool { return e.audited("may not do this any more") })
	if c := d.done(); len(c) != 1 {
		t.Fatalf("ran without the right: %v", c)
	}
}

func (i *Instance) isBusy() bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.busy
}

// The automatic update is queued again by its flag: it is not stored and does not need the database.
func TestAutomaticUpdateIsNotStored(t *testing.T) {
	e, d := pendEnv(t, func(c *Config, deps *Deps) {
		c.AutoUpdateWhenEmpty = true
		deps.LatestBuild = func() int { return rcontestBuild + 1 }
	})
	eventually(t, "queued", func() bool { return e.in.Summary().Pending != nil })
	if e.stored(t) {
		t.Fatal("stored")
	}
	storetest.FailAll(t, e.st)
	e.setPlayers()
	eventually(t, "it ran", func() bool { return len(d.done()) > 0 })
}

// A row that comes after the removal of the server is not written.
func TestNoRowForARemovedServer(t *testing.T) {
	e, _ := pendEnv(t, nil)
	if _, err := e.st.DB.Exec(`DELETE FROM servers WHERE id='s1'`); err != nil {
		t.Fatal(err)
	}
	if err := e.in.SetPendingBy(olga, "restart"); err == nil || e.stored(t) {
		t.Fatalf("err %v, stored %v", err, e.stored(t))
	}
}

const rcontestBuild = 18775 // the banner of rcontest

// A host that boots starts the commander before the game: the action waits for the grace, and longer while the service
// is only on its way down.
func TestServiceThatIsNotRunningYetKeepsTheAction(t *testing.T) {
	e, d := pendEnv(t, func(_ *Config, deps *Deps) { deps.StoppedGrace = 400 * time.Millisecond })
	if err := e.in.SetPendingBy(olga, "update"); err != nil {
		t.Fatal(err)
	}
	e.restart(t, func() { d.state.Store(runtime.Inactive) })
	time.Sleep(150 * time.Millisecond)
	if e.in.Summary().Pending == nil {
		t.Fatal("dropped although the game may still start")
	}
	d.state.Store(deactivating)
	time.Sleep(500 * time.Millisecond) // past the grace
	if e.in.Summary().Pending == nil {
		t.Fatal("a service on its way down was read as stopped")
	}
	d.state.Store(runtime.Active)
	time.Sleep(150 * time.Millisecond)
	d.state.Store(runtime.Inactive) // it was seen running: from now on only an admin's stop counts
	time.Sleep(150 * time.Millisecond)
	if e.in.Summary().Pending == nil {
		t.Fatal("dropped although the service ran after the start")
	}
}

func TestServiceThatStaysStoppedDropsTheActionWithTheTrueReason(t *testing.T) {
	e, d := pendEnv(t, func(_ *Config, deps *Deps) { deps.StoppedGrace = 200 * time.Millisecond })
	e.in.SetPendingBy(olga, "restart")
	e.restart(t, func() { d.state.Store(runtime.Inactive) })
	eventually(t, "dropped", func() bool { return e.in.Summary().Pending == nil && !e.stored(t) })
	eventually(t, "audit row", func() bool { return e.audited("cancelled: the service was not running when the commander started") })
}

func TestAdminStopWithinTheGraceDropsAtOnce(t *testing.T) {
	e, d := pendEnv(t, func(_ *Config, deps *Deps) { deps.StoppedGrace = time.Hour })
	e.in.SetPendingBy(olga, "restart")
	e.restart(t, func() { d.state.Store(runtime.Inactive) })
	if _, err := e.in.Runtime(context.Background(), "stop"); err != nil {
		t.Fatal(err)
	}
	if e.in.Summary().Pending != nil {
		t.Fatal("still queued after the stop")
	}
}

// A cancel that comes while the start is still being checked wins.
func TestCancelDuringTheStartWins(t *testing.T) {
	asked, goOn := make(chan struct{}, 10), make(chan struct{})
	e, d := pendEnv(t, func(_ *Config, deps *Deps) {
		deps.MayRun = func(string, string, string) (bool, error) {
			asked <- struct{}{}
			<-goOn
			return true, nil
		}
	})
	var once sync.Once
	letGo := func() { once.Do(func() { close(goOn) }) }
	t.Cleanup(letGo)
	if err := e.in.SetPendingBy(olga, "restart"); err != nil {
		t.Fatal(err)
	}
	e.setPlayers()
	select {
	case <-asked:
	case <-time.After(3 * time.Second):
		t.Fatal("the start was never checked")
	}
	done := make(chan error, 1)
	go func() { _, err := e.in.CancelPendingBy(olga); done <- err }()
	eventually(t, "the cancel waits", func() bool {
		e.in.mu.Lock()
		defer e.in.mu.Unlock()
		return e.in.pending != nil && e.in.pending.cancelling
	})
	letGo()
	if err := <-done; err != nil {
		t.Fatalf("cancel: %v", err)
	}
	time.Sleep(200 * time.Millisecond)
	if c := d.done(); len(c) != 0 || e.in.Summary().Pending != nil || e.stored(t) {
		t.Fatalf("ran %v, pending %v, stored %v", c, e.in.Summary().Pending, e.stored(t))
	}
}

// A cancel after the action began is refused and says nothing of a cancel.
func TestCancelAfterTheStartIsRefused(t *testing.T) {
	d := &blockDriver{release: make(chan struct{})}
	e := busyEnv(t, d)
	var once sync.Once
	letGo := func() { once.Do(func() { close(d.release) }) }
	t.Cleanup(letGo)
	if err := e.in.SetPendingBy(olga, "restart"); err != nil {
		t.Fatal(err)
	}
	e.setPlayers()
	eventually(t, "restart under way", func() bool { return len(d.calls()) == 1 })
	if _, err := e.in.CancelPendingBy(olga); !errors.Is(err, ErrBusy) {
		t.Fatalf("cancel of a running action: %v", err)
	}
	if strings.Contains(sharedLog(e), "cancelled") {
		t.Fatal("the log claims a cancel")
	}
	letGo()
	eventually(t, "done", func() bool { return !e.in.isBusy() })
	if ok, err := e.in.CancelPendingBy(olga); ok || err != nil {
		t.Fatalf("nothing waits and nothing runs: %v %v", ok, err)
	}
}

// An update queued while the game was offline takes the first build it shows.
func TestUpdateQueuedWithoutABuildTakesTheFirstOne(t *testing.T) {
	e, _ := pendEnv(t, nil)
	set := func(build int) {
		e.in.mu.Lock()
		e.in.banner.Build = build
		e.in.mu.Unlock()
	}
	set(0)
	if err := e.in.SetPendingBy(olga, "update"); err != nil {
		t.Fatal(err)
	}
	set(rcontestBuild)
	eventually(t, "build stored", func() bool {
		q, err := LoadPending(e.st, "s1")
		return err == nil && q != nil && q.build == rcontestBuild
	})
	set(rcontestBuild + 1)
	eventually(t, "dropped after the update", func() bool { return e.in.Summary().Pending == nil })
}

func TestOnlyARowThatMakesNoSenseIsRemoved(t *testing.T) {
	e, _ := pendEnv(t, nil)
	rows := func() (n int) {
		e.st.DB.QueryRow(`SELECT COUNT(*) FROM settings WHERE key=?`, PendingKey("s1")).Scan(&n)
		return n
	}
	if err := e.st.SetSetting(PendingKey("s1"), "{broken"); err != nil {
		t.Fatal(err)
	}
	storetest.FailNth(t, e.st, 1, func(q string) bool { return strings.HasPrefix(q, "SELECT value FROM settings") })
	if _, err := LoadPending(e.st, "s1"); err == nil || rows() != 1 {
		t.Fatalf("database away: %v, %d rows", err, rows())
	}
	if q, err := LoadPending(e.st, "s1"); q != nil || err != nil || rows() != 0 {
		t.Fatalf("unreadable: %+v %v, %d rows", q, err, rows())
	}
}

// A cancel that did not go through (the database was away) does not keep the action from starting.
func TestActionStartsAfterAFailedCancel(t *testing.T) {
	e, d := pendEnv(t, nil)
	if err := e.in.SetPendingBy(olga, "restart"); err != nil {
		t.Fatal(err)
	}
	storetest.Fail(t, e.st, settingsWrite)
	if _, err := e.in.CancelPendingBy(olga); err == nil {
		t.Fatal("cancelled without the database")
	}
	storetest.Heal(e.st)
	e.setPlayers()
	eventually(t, "it ran", func() bool { return len(d.done()) == 1 })
}

// A cancel that waits while the action is handed over to a new instance is refused, and the action starts there.
func TestActionStartsAfterACancelDuringTheHandOver(t *testing.T) {
	e, d := pendEnv(t, nil)
	if err := e.in.SetPendingBy(olga, "restart"); err != nil {
		t.Fatal(err)
	}
	e.in.mu.Lock()
	e.in.pending.cancelling = true // the cancel waits for pendMu, the handover has it
	e.in.mu.Unlock()
	q := e.in.HandOver()
	if _, err := e.in.CancelPendingBy(olga); !errors.Is(err, ErrBusy) {
		t.Fatalf("cancel after the handover: %v", err)
	}
	e.in.Stop()
	in, err := New(e.cfg, e.deps)
	if err != nil {
		t.Fatal(err)
	}
	in.Restore(q, false)
	ctx, cancel := context.WithCancel(context.Background())
	in.Start(ctx)
	t.Cleanup(func() { cancel(); in.Stop() })
	e.setPlayers()
	eventually(t, "it ran in the new instance", func() bool { return len(d.done()) == 1 })
}
