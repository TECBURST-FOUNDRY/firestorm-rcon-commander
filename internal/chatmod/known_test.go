// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package chatmod

import (
	"strings"
	"testing"
)

// A hardware id is any text the client sends: one that has no usual shape is cut out of the texts all the same, of
// everybody on the server and however it is written.
func TestKnownIdentifiersOfAnyShapeAreCutOutOfTheTexts(t *testing.T) {
	players := []Player{
		{ID: "1", Name: "Anna", HWID: "Office-PC-0042", UUID: "short-1"},
		{ID: "2", Name: "Bob", HWID: "stupid idiot", UUID: "player.uuid.7777", SteamID: "0x0110000100000010"},
	}
	for in, want := range map[string]string{
		"his id is Office-PC-0042, look":        "his id is [hwid], look",
		"OFFICE-pc-0042office-pc-0042":          "[hwid][hwid]",
		"player.uuid.7777 and Office-PC-0042 ß": "[uuid] and [hwid] ß",
		"you stupid idiot":                      "you stupid idiot", // no digit: an insult cannot be hidden behind a hardware id
		"short-1":                               "short-1",
		"office-pc-004":                         "office-pc-004",
		"":                                      "",
	} {
		if got := cutKnown(in, players); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestAKnownHardwareIdNeverReachesTheRequestOrTheRow(t *testing.T) {
	m := newMessage("c", Snapshot{PlayerID: "1", Name: "Anna", Text: strings.Repeat("x", maxText-4) + " Office-PC-0042",
		Players: []Player{{ID: "1", Name: "Anna", HWID: "Office-PC-0042"}}}, Player{HWID: "Office-PC-0042"}, newEnv(t).keyer)
	if strings.Contains(m.text, "Off") {
		t.Errorf("a cut piece of the id is left: %q", m.text[maxText-10:])
	}
}
