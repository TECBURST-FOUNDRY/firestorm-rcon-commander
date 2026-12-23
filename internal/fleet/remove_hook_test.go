// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package fleet

import (
	"context"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/instance"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rcon/rcontest"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// OnRemove is told the id of a removed server once it is gone from the database and its instance has stopped, and not
// when the removal failed.
func TestRemoveTellsTheHookAfterTheServerIsGone(t *testing.T) {
	st, err := storetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	f := New(st, instance.Deps{NoJitter: true, PlayerEvery: time.Second, GameEvery: time.Second, InfoEvery: time.Second, ServiceEvery: time.Hour})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); f.Shutdown() })
	f.Load(ctx)
	srv := rcontest.New(t, "pw")
	sum, err := f.Add(input("Home", srv.Port()))
	if err != nil {
		t.Fatal(err)
	}
	var told []string
	var inDB, gone int
	f.OnRemove = func(id string) {
		told = append(told, id)
		st.DB.QueryRow(`SELECT COUNT(*) FROM servers WHERE id=?`, id).Scan(&inDB)
		_, ok := f.Get(id)
		if !ok {
			gone = 1
		}
	}
	if err := f.Remove("nope"); err == nil || len(told) != 0 {
		t.Fatalf("%v %v", err, told)
	}
	if err := f.Remove(sum.ID); err != nil {
		t.Fatal(err)
	}
	if len(told) != 1 || told[0] != sum.ID || inDB != 0 || gone != 1 {
		t.Fatalf("%v inDB=%d gone=%d", told, inDB, gone)
	}
}
