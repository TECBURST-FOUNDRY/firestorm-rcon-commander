// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package fleet

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/history"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/instance"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rcon/rcontest"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// A server removed while players are on keeps their sessions open forever, and the retention never clears them.
func TestRemovedServersSessionsAreClosedSoTheRetentionReachesThem(t *testing.T) {
	dir := t.TempDir()
	st, err := storetest.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	hs, _ := history.New(st)
	t.Cleanup(hs.Close)
	f := New(st, testBox(t, dir), instance.Deps{History: hs, NoJitter: true, PlayerEvery: 50 * time.Millisecond, GameEvery: 50 * time.Millisecond, InfoEvery: time.Second, ServiceEvery: time.Hour})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); f.Shutdown() })
	f.Load(ctx)
	srv := rcontest.New(t, "pw")
	srv.Handler = func(cmd string) ([][]string, string) {
		if strings.HasPrefix(cmd, "ClientVarList") {
			return [][]string{{"ID", "Name", "Team", "Ping", "Score", "Kills", "Deaths", "KDR", "Credits", "IP", "Admin"}, {"256", "Alice", "0", "1", "0", "0", "0", "0", "0", "1.1.1.1", "None"}}, ""
		}
		return nil, ""
	}
	sum, err := f.Add(input("Home", srv.Port()))
	if err != nil {
		t.Fatal(err)
	}
	in, _ := f.Get(sum.ID)
	deadline := time.Now().Add(3 * time.Second)
	for in.Summary().State != "online" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	srv.Emit("PLAYER", "Enter;", "GDI,256,Alice", "from", "1.1.1.1", "hwid", "", "nosteam", "UUID", "")
	srv.Emit("PLAYER", "HWID;", "player", "GDI,256,Alice", "hwid", "HW-ALICE", "UUID", "UU-A")
	time.Sleep(200 * time.Millisecond)
	hs.Wait()
	if err := f.Remove(sum.ID); err != nil {
		t.Fatal(err)
	}
	hs.Wait()
	// a year later, with a 30-day retention
	if _, err := hs.PurgeIdentifiers(time.Now().AddDate(1, 0, 0)); err != nil {
		t.Fatal(err)
	}
	all, _, _ := hs.SearchAll("", 50, 0)
	for _, s := range all {
		if s.HWID != "" || s.IP != "" {
			t.Errorf("row %d of removed server %s: left=%v ip=%q hwid=%q kept past the retention", s.ID, s.ServerID, s.LeftAt, s.IP, s.HWID)
		}
	}
	if len(all) == 0 {
		t.Fatal("no session recorded")
	}
}
