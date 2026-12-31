// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package fleet

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/instance"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rcon/rcontest"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

func newFleet(t *testing.T) (*Fleet, *store.Store, string) {
	dir := t.TempDir()
	st, err := storetest.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	f := New(st, testBox(t, dir), instance.Deps{NoJitter: true, PlayerEvery: 50 * time.Millisecond, GameEvery: 50 * time.Millisecond, InfoEvery: time.Second, ServiceEvery: time.Hour})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); f.Shutdown() })
	if err := f.Load(ctx); err != nil {
		t.Fatal(err)
	}
	return f, st, dir
}

func input(name string, port int) Input {
	return Input{Name: name, Host: "127.0.0.1", RconPort: port, Password: "pw", Runtime: "none"}
}

func TestSlug(t *testing.T) {
	for in, want := range map[string]string{"Home": "home", " EU #1 | P42.de ": "eu-1-p42-de", "": "server", "ÄÖ": "server"} {
		if got := Slug(in); got != want {
			t.Errorf("Slug(%q)=%q want %q", in, got, want)
		}
	}
	if len(Slug("a123456789a123456789a123456789a123456789a123456789")) > 40 {
		t.Fatal("slug too long")
	}
}

func TestAddValidateDuplicateAndPersist(t *testing.T) {
	f, st, dir := newFleet(t)
	srv := rcontest.New(t, "pw")
	sum, err := f.Add(input("Home", srv.Port()))
	if err != nil || sum.ID != "home" {
		t.Fatalf("%+v %v", sum, err)
	}
	if _, err := f.Add(input("home", srv.Port())); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("duplicate name: %v", err)
	}
	s2, err := f.Add(input("Home!", srv.Port())) // same slug, different name
	if err != nil || s2.ID != "home-2" {
		t.Fatalf("%+v %v", s2, err)
	}
	var ie *InvalidError
	for _, bad := range []Input{
		{Name: "", Host: "h", RconPort: 1, Password: "p"},
		{Name: "a", Host: "bad host", RconPort: 1, Password: "p"},
		{Name: "a", Host: "h", RconPort: 0, Password: "p"},
		{Name: "a", Host: "h", RconPort: 1},
		{Name: "a", Host: "h", RconPort: 1, Password: "p", Runtime: "docker"},
		{Name: "a", Host: "h", RconPort: 1, Password: "p", Runtime: "systemd", Unit: "x; rm"},
	} {
		if _, err := f.Add(bad); !errors.As(err, &ie) {
			t.Errorf("%+v accepted: %v", bad, err)
		}
	}
	// reload from the database
	f2 := New(st, testBox(t, dir), instance.Deps{NoJitter: true})
	ctx, cancel := context.WithCancel(context.Background())
	defer func() { cancel(); f2.Shutdown() }()
	if err := f2.Load(ctx); err != nil {
		t.Fatal(err)
	}
	l := f2.List()
	if len(l) != 2 || l[0].Name != "Home" || l[1].Name != "Home!" {
		t.Fatalf("%+v", l)
	}
}

func TestUpdateRemoveAndEvents(t *testing.T) {
	f, _, _ := newFleet(t)
	srv := rcontest.New(t, "pw")
	srv.Handler = func(string) ([][]string, string) { return nil, "" }
	f.Add(input("A", srv.Port()))
	initial, ch, cancel := f.Subscribe()
	defer cancel()
	if len(initial) != 1 {
		t.Fatal("initial list")
	}
	name := "Alpha"
	tags := []string{"eu"}
	sum, err := f.Update("a", Patch{Name: &name, Tags: &tags})
	if err != nil || sum.Name != "Alpha" || sum.ID != "a" || len(sum.Tags) != 1 {
		t.Fatalf("%+v %v", sum, err)
	}
	gotServer := false
	deadline := time.After(2 * time.Second)
	for !gotServer {
		select {
		case e := <-ch:
			gotServer = e.Name == "server"
		case <-deadline:
			t.Fatal("no server event")
		}
	}
	// connection change restarts the instance and keeps the id
	port := srv.Port()
	if _, err := f.Update("a", Patch{RconPort: &port, GamePort: OptInt{Set: true}}); err != nil {
		t.Fatal(err)
	}
	bad := "x y"
	if _, err := f.Update("a", Patch{Host: &bad}); err == nil {
		t.Fatal("invalid patch accepted")
	}
	if _, err := f.Update("nope", Patch{}); !errors.Is(err, ErrNotFound) {
		t.Fatal("unknown id")
	}
	if err := f.Remove("a"); err != nil {
		t.Fatal(err)
	}
	removed := false
	deadline = time.After(2 * time.Second)
	for !removed {
		select {
		case e := <-ch:
			removed = e.Name == "removed"
		case <-deadline:
			t.Fatal("no removed event")
		}
	}
	if f.Remove("a") != ErrNotFound || len(f.List()) != 0 {
		t.Fatal("remove twice")
	}
}

func TestSlowSubscriberIsDropped(t *testing.T) {
	f, _, _ := newFleet(t)
	_, ch, cancel := f.Subscribe()
	defer cancel()
	for i := 0; i < 600; i++ {
		f.publish(Event{Name: "server"})
	}
	n := 0
	for range ch { // closed after overflow
		n++
	}
	if n == 0 || n > 512 {
		t.Fatalf("n=%d", n)
	}
}
