// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package instance

import (
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/gamelog"
)

var pidRe = regexp.MustCompile(`^[0-9]{1,6}$`)

// Mutes follows mute state. The game reports none, so the tracker reads every
// TextMute/TextUnMute from the RCON log (from the panel or any other admin),
// forgets a player on exit and is cleared when a new map starts.
type Mutes struct {
	mu    sync.Mutex
	muted map[string]time.Time // player ID -> muted since
	names map[string]string    // player ID -> name from the last player poll
}

// NewMutes returns an empty tracker.
func NewMutes() *Mutes {
	return &Mutes{muted: map[string]time.Time{}, names: map[string]string{}}
}

// SetNames records the names of the current players (from a poll).
func (m *Mutes) SetNames(names map[string]string) {
	m.mu.Lock()
	m.names = names
	m.mu.Unlock()
}

// Is reports whether a player is muted.
func (m *Mutes) Is(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.muted[id]
	return ok
}

// IDs returns all muted player IDs.
func (m *Mutes) IDs() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, 0, len(m.muted))
	for id := range m.muted {
		out = append(out, id)
	}
	return out
}

// Forget removes one mute.
func (m *Mutes) Forget(id string) {
	m.mu.Lock()
	delete(m.muted, id)
	m.mu.Unlock()
}

// Clear forgets every mute (the connection was lost: the game may have
// restarted, and nothing is known about mutes any more).
func (m *Mutes) Clear() {
	m.mu.Lock()
	m.muted = map[string]time.Time{}
	m.mu.Unlock()
}

// resolve turns "pid12", "player12" or a (partial) name into a player ID;
// "" if unknown or ambiguous.
func (m *Mutes) resolve(ref string) string {
	ref = strings.TrimSpace(ref)
	low := strings.ToLower(ref)
	for _, p := range []string{"pid", "player"} {
		if strings.HasPrefix(low, p) {
			if id := strings.TrimPrefix(low, p); pidRe.MatchString(id) {
				return id
			}
		}
	}
	// the exact name wins over names that merely contain it (Bob among Bobby and Bobcat); map order is random, so
	// look at every name before taking a partial match
	exact := ""
	for id, n := range m.names {
		if strings.EqualFold(n, ref) {
			if exact != "" {
				return "" // two players with the same name
			}
			exact = id
		}
	}
	if exact != "" {
		return exact
	}
	found := ""
	for id, n := range m.names {
		if strings.Contains(strings.ToLower(n), low) {
			if found != "" {
				return "" // ambiguous
			}
			found = id
		}
	}
	return found
}

// Observe updates the tracker from a log event.
func (m *Mutes) Observe(ev gamelog.Event, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch ev.Kind {
	case gamelog.KindExit:
		delete(m.muted, ev.PlayerID)
	case gamelog.KindRconCmd:
		cmd := strings.Fields(ev.Command)
		if len(cmd) < 2 {
			return
		}
		verb := strings.ToLower(cmd[0])
		if verb != "textmute" && verb != "textunmute" {
			return
		}
		id := m.resolve(strings.Join(cmd[1:], " "))
		if id == "" {
			return
		}
		if verb == "textmute" {
			m.muted[id] = now
		} else {
			delete(m.muted, id)
		}
	}
}
