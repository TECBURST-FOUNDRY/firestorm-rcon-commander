// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package instance

import (
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/gamelog"
)

func ev(line string) gamelog.Event { return gamelog.Parse(strings.Split(line, " | ")) }

func TestMutes(t *testing.T) {
	m := NewMutes()
	now := time.Now()
	m.SetNames(map[string]string{"256": "TECBURST", "300": "Troll"})
	m.Observe(ev("RCON | Command; | Conn3 | executed: | TextMute pid256"), now)
	m.Observe(ev("RCON | Command; | Conn1 | executed: | textmute troll"), now)
	if !m.Is("256") || !m.Is("300") || len(m.IDs()) != 2 {
		t.Fatalf("want 2 muted, got %v", m.IDs())
	}
	m.Observe(ev("RCON | Command; | Conn3 | executed: | TextUnMute pid256"), now)
	if m.Is("256") {
		t.Fatal("256 should be unmuted")
	}
	m.Observe(ev("PLAYER | Exit; | Nod,300,Troll | from | 1.2.3.4"), now)
	if len(m.IDs()) != 0 {
		t.Fatalf("exit should clear the mute, got %v", m.IDs())
	}
}

func TestMuteResolve(t *testing.T) {
	m := NewMutes()
	m.SetNames(map[string]string{"1": "Anna", "2": "Annabell"})
	if id := m.resolve("anna"); id != "1" {
		t.Fatalf("exact name should win, got %q", id)
	}
	if id := m.resolve("nn"); id != "" {
		t.Fatalf("ambiguous should be empty, got %q", id)
	}
	if id := m.resolve("Player12"); id != "12" {
		t.Fatalf("got %q", id)
	}
}

// Another admin mutes "Bob" by name while Bobby and Bobcat are on: the exact name must win.
func TestMuteByExactNameWinsOverLongerNames(t *testing.T) {
	miss := 0
	for n := 0; n < 200; n++ {
		m := NewMutes()
		m.SetNames(map[string]string{"1": "Bobby", "2": "Bobcat", "3": "Bob"})
		m.Observe(gamelog.Event{Kind: gamelog.KindRconCmd, Command: "TextMute Bob"}, time.Now())
		if !m.Is("3") {
			miss++
		}
	}
	if miss > 0 {
		t.Errorf("mute of the exact name Bob not tracked in %d of 200 runs", miss)
	}
}
