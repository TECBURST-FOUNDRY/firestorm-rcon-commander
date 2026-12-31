// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package fleet

import (
	"context"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/instance"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rcon/rcontest"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/runtime"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// fakeService is a service that takes every action.
type fakeService struct{}

func (fakeService) Kind() string                               { return runtime.KindSystemd }
func (fakeService) Status(context.Context) (string, error)     { return runtime.Active, nil }
func (fakeService) Do(context.Context, string) (string, error) { return "", nil }

// queuedFleet is a fleet over st as a start of the commander makes it.
func queuedFleet(t *testing.T, st *store.Store, dir string) *Fleet {
	t.Helper()
	f := New(st, testBox(t, dir), instance.Deps{Driver: fakeService{}, NoJitter: true, PlayerEvery: 50 * time.Millisecond, GameEvery: time.Second, InfoEvery: time.Second, ServiceEvery: 50 * time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); f.Shutdown() })
	if err := f.Load(ctx); err != nil {
		t.Fatal(err)
	}
	return f
}

func rowsOf(t *testing.T, st *store.Store) (n int) {
	t.Helper()
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM settings WHERE key LIKE 'pending-action:%'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestQueuedActionIsLoadedKeptAndRemovedWithTheServer(t *testing.T) {
	dir := t.TempDir()
	st, err := storetest.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	srv := rcontest.New(t, "pw")
	f := queuedFleet(t, st, dir)
	if _, err := f.Add(Input{Name: "A", Host: "127.0.0.1", RconPort: srv.Port(), Password: "pw", Runtime: "systemd", Unit: "a.service"}); err != nil {
		t.Fatal(err)
	}
	in, _ := f.Get("a")
	if err := in.SetPendingBy(instance.Queuer{ID: "u1", Name: "olga"}, "restart"); err != nil {
		t.Fatal(err)
	}
	since := in.Summary().Pending.Since
	f.Shutdown()

	f = queuedFleet(t, st, dir)
	if l := f.List(); len(l) != 1 || l[0].Pending == nil || !l[0].Pending.Since.Equal(since) {
		t.Fatalf("after the restart: %+v", l)
	}
	// a new password makes a new instance: what waits goes with it, and the old one takes nothing more
	old, _ := f.Get("a")
	pw := "pw2"
	sum, err := f.Update("a", Patch{Password: &pw})
	if err != nil || sum.Pending == nil {
		t.Fatalf("after a new password: %+v %v", sum.Pending, err)
	}
	if err := old.SetPendingBy(instance.Queuer{}, "restart"); err == nil {
		t.Fatal("the replaced instance still queues")
	}
	if rowsOf(t, st) != 1 {
		t.Fatal("the row is gone")
	}
	// another address is another server: it cannot prove that the first one is empty
	other := "localhost"
	if _, err := f.Update("a", Patch{Host: &other, Password: &pw}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for f.List()[0].Pending != nil || rowsOf(t, st) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("still queued for the old address")
		}
		time.Sleep(10 * time.Millisecond)
	}
	in, _ = f.Get("a")
	if err := in.SetPendingBy(instance.Queuer{ID: "u1", Name: "olga"}, "restart"); err != nil || rowsOf(t, st) != 1 {
		t.Fatalf("queued again: %v", err)
	}
	if err := f.Remove("a"); err != nil {
		t.Fatal(err)
	}
	if rowsOf(t, st) != 0 {
		t.Fatal("the row outlived its server")
	}
}

// A row that cannot be read is not "nothing waits".
func TestLoadFailsWhenTheQueuedActionCannotBeRead(t *testing.T) {
	f, st, dir := newFleet(t)
	if _, err := f.Add(input("A", 1)); err != nil {
		t.Fatal(err)
	}
	f.Shutdown()
	storetest.FailTable(t, st, "settings")
	f2 := New(st, testBox(t, dir), instance.Deps{NoJitter: true})
	ctx, cancel := context.WithCancel(context.Background())
	defer func() { cancel(); f2.Shutdown() }()
	if err := f2.Load(ctx); err == nil {
		t.Fatal("loaded without knowing what waits")
	}
}
