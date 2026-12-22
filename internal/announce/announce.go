// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Package announce writes the line players read when an admin bans, kicks or mutes somebody. It is English, like the
// game. web/src/lib/announce.ts shows the same line before it is sent; both are tested against testdata/lines.json.
package announce

import (
	"strconv"
	"strings"
	"unicode"
)

// What was done to the player.
const (
	Ban  = "ban"
	Kick = "kick"
	Mute = "mute"
)

// Longest name and reason of a line (characters).
const (
	maxName   = 40
	maxReason = 100
)

// plainMarks are the characters besides letters, digits and spaces that a line may hold.
const plainMarks = "_-.,:!?()[]'+*=~#@/"

// Plain keeps what is safe inside a console command and in the game's chat. A player picks the name, and the line is
// part of an RCON command: whether the game reads | ; \ or quotes as the start of another command is not known (issue
// #92), and < > & are markup to its chat window. Everything not listed becomes a space, and so do letters and marks
// that show nothing (a name of Hangul fillers would leave a line without a name).
func Plain(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if !unicode.In(r, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector) && (unicode.In(r, unicode.L, unicode.M, unicode.Nd) || strings.ContainsRune(plainMarks, r)) {
			return r
		}
		return ' '
	}, s)
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) > max {
		r = r[:max]
	}
	return strings.TrimSpace(string(r))
}

// Line is the announcement, "" when there is no name to show. minutes counts for a ban only; 0 is permanent.
func Line(kind, name, reason string, minutes int) string {
	name, reason = Plain(name, maxName), Plain(reason, maxReason)
	if name == "" {
		return ""
	}
	why := " by an admin"
	if reason != "" {
		why = " for " + reason
	}
	switch kind {
	case Ban:
		return name + " received a" + length(minutes) + " ban" + why
	case Kick:
		return name + " was kicked" + why
	case Mute:
		return name + " was muted" + why
	}
	return ""
}

// length is the rest of the article and the length of a ban: " 7 day", "n 8 hour", " permanent".
func length(minutes int) string {
	if minutes <= 0 {
		return " permanent"
	}
	n, unit := minutes, "minute"
	switch {
	case minutes%1440 == 0:
		n, unit = minutes/1440, "day"
	case minutes%60 == 0:
		n, unit = minutes/60, "hour"
	}
	num := strconv.Itoa(n)
	article := ""
	if num[0] == '8' || n == 11 || n == 18 { // an 8 day ban, an 11 hour ban
		article = "n"
	}
	return article + " " + num + " " + unit
}
