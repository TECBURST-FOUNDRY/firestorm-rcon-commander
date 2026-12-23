// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Package gamelog parses the log lines the game pushes over RCON into typed
// events. A raw line is split on STX (0x02) into fields; \uXXXX and \\ escapes
// are resolved first.
package gamelog

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/textsafe"
)

// STX separates the fields of an RCON line.
const STX = "\x02"

// Kind is the type of a parsed log event.
type Kind string

const (
	KindOther      Kind = "other"
	KindEnter      Kind = "enter"
	KindHWID       Kind = "hwid"
	KindExit       Kind = "exit"
	KindChangeName Kind = "changename"
	KindMapStart   Kind = "mapstart"
	KindRconCmd    Kind = "rconcommand"
	KindChat       Kind = "chat"
)

// Event is one parsed log line.
type Event struct {
	Kind   Kind
	Fields []string // unescaped fields
	// Player events.
	Team     string
	PlayerID string
	Name     string // player name; for ChangeName the new name
	OldName  string
	IP       string
	HWID     string
	UUID     string
	SteamID  string
	// Map start.
	Map string
	// RCON command.
	Conn    string
	Command string
}

// escRe is one escape of the game: \uXXXX or \\ (a backslash). Both are resolved in one pass from left to right, so
// that the text \\u000a (a typed backslash and "u000a") stays that text and does not become a line break.
var escRe = regexp.MustCompile(`\\(?:u([0-9a-fA-F]{4})|\\)`)

// Unescape resolves \uXXXX and \\ in a raw RCON string and makes the text storable (textsafe.Clean: no NUL, no
// invalid UTF-8). Cleaning happens here, once, so the player list, the log, the identity, the history and the bans
// all see the same value; a name that was cleaned in one place and not in another would no longer be found. A
// control character that an escape names (a line break in a chat line or a name) is shown as its visible picture
// (U+2400 block), never as the control character: it would break the line of the log.
func Unescape(s string) string {
	if !strings.Contains(s, `\`) {
		return textsafe.Clean(s)
	}
	s = escRe.ReplaceAllStringFunc(s, func(m string) string {
		if m[1] == '\\' {
			return `\`
		}
		n, _ := strconv.ParseUint(m[2:], 16, 32)
		return visible(rune(n), m)
	})
	return textsafe.Clean(s)
}

// visible is r as text: NUL is dropped, a control character becomes its picture (U+2400 + code, U+2421 for DEL), a C1 control
// stays as the escape text; any other character is itself.
func visible(r rune, esc string) string {
	switch {
	case r == 0: // NUL cannot be stored
		return ""
	case r < 0x20:
		return string(rune(0x2400) + r)
	case r == 0x7f:
		return "\u2421"
	case unicode.IsControl(r):
		return esc
	}
	return string(r)
}

// Split unescapes a raw log body and splits it into fields.
func Split(raw string) []string {
	f := strings.Split(raw, STX)
	for i := range f {
		f[i] = Unescape(f[i])
	}
	return f
}

var pidRe = regexp.MustCompile(`^[0-9]{1,6}$`)

// ParseRef parses a player reference "<team>,<id>,<name>".
func ParseRef(tok string) (team, id, name string, ok bool) {
	p := strings.SplitN(tok, ",", 3)
	if len(p) != 3 || !pidRe.MatchString(p[1]) {
		return "", "", "", false
	}
	return p[0], p[1], p[2], true
}

// After returns the field following the first field equal to key.
func After(f []string, key string) string {
	for i := 0; i+1 < len(f); i++ {
		if f[i] == key {
			return f[i+1]
		}
	}
	return ""
}

func indexOf(f []string, key string) int {
	for i, v := range f {
		if v == key {
			return i
		}
	}
	return -1
}

// steamIDRe is a SteamID as the game writes it: 64 bits in hexadecimal.
var steamIDRe = regexp.MustCompile(`^0[xX][0-9A-Fa-f]{1,16}$`)

// steamFrom extracts "0x..." from a field like "steamid 0x0110...". ok is
// false when the field is not a steam id field.
func steamFrom(s string) (string, bool) {
	t := strings.Fields(s)
	if len(t) == 2 && strings.EqualFold(t[0], "steamid") {
		return t[1], true
	}
	return "", false
}

// Parse classifies a list of fields (already unescaped).
func Parse(f []string) Event {
	ev := Event{Kind: KindOther, Fields: f}
	if len(f) == 0 {
		return ev
	}
	switch f[0] {
	case "CHAT":
		ev.Kind = KindChat
	case "MAP":
		if len(f) >= 3 && f[1] == "Start;" {
			ev.Kind = KindMapStart
			ev.Map = f[2]
		}
	case "RCON":
		if len(f) >= 5 && f[1] == "Command;" && f[3] == "executed:" {
			ev.Kind = KindRconCmd
			ev.Conn = f[2]
			ev.Command = f[4]
		}
	case "PLAYER":
		parsePlayer(&ev)
	}
	return ev
}

func parsePlayer(ev *Event) {
	parsePlayerRaw(ev)
	// identifiers are compared as stored and as banned (trimmed on creation): trim them once, here, so that a hardware
	// id with a space at the end can match its ban
	ev.IP, ev.HWID, ev.UUID, ev.SteamID = strings.TrimSpace(ev.IP), strings.TrimSpace(ev.HWID), strings.TrimSpace(ev.UUID), strings.TrimSpace(ev.SteamID)
}

func parsePlayerRaw(ev *Event) {
	f := ev.Fields
	if len(f) < 3 {
		return
	}
	switch f[1] {
	case "Enter;":
		team, id, name, ok := ParseRef(f[2])
		if !ok {
			return
		}
		ev.Kind, ev.Team, ev.PlayerID, ev.Name = KindEnter, team, id, name
		ev.IP = After(f, "from")
		ev.UUID = After(f, "UUID")
		if i := indexOf(f, "hwid"); i >= 0 {
			// The game writes: hwid, the hardware id (empty: it follows in a HWID line), then "steamid" and the id as
			// two fields, or "nosteam". The spelling "steamid 0x..." in one field is read as well.
			for j := i + 1; j < len(f) && j <= i+2; j++ {
				if sid, isSteam := steamFrom(f[j]); isSteam {
					ev.SteamID = sid
					continue
				}
				if j == i+1 {
					ev.HWID = f[j]
				}
			}
			if i+3 < len(f) && strings.EqualFold(f[i+2], "steamid") && steamIDRe.MatchString(f[i+3]) {
				ev.SteamID = f[i+3]
			}
		}
	case "HWID;":
		team, id, name, ok := ParseRef(After(f, "player"))
		if !ok {
			return
		}
		ev.Kind, ev.Team, ev.PlayerID, ev.Name = KindHWID, team, id, name
		ev.HWID = After(f, "hwid")
		ev.UUID = After(f, "UUID")
		// The SteamID is taken from the Enter line only, which the server writes after the Steam login. A hardware
		// id that begins with 'steamid' is not one: a player can send any text there.
		if len(ev.HWID) >= len("steamid") && strings.EqualFold(ev.HWID[:len("steamid")], "steamid") {
			ev.HWID = ""
		}
	case "Exit;":
		team, id, name, ok := ParseRef(f[2])
		if !ok {
			return
		}
		ev.Kind, ev.Team, ev.PlayerID, ev.Name = KindExit, team, id, name
	case "ChangeName;":
		team, id, name, ok := ParseRef(f[2])
		if !ok {
			return
		}
		nn := After(f, "to:")
		if nn == "" {
			return
		}
		ev.Kind, ev.Team, ev.PlayerID, ev.OldName, ev.Name = KindChangeName, team, id, name, nn
	}
}

// ParseRaw splits, unescapes and parses a raw log body.
func ParseRaw(raw string) Event { return Parse(Split(raw)) }

// Text renders fields the way the log view shows them.
func Text(f []string) string { return strings.Join(f, " | ") }

// Category maps a line to a log kind of the API (chat, player, admin, ...).
func Category(f []string) string {
	if len(f) == 0 {
		return "other"
	}
	switch f[0] {
	case "CHAT":
		return "chat"
	case "PLAYER":
		return "player"
	case "ADMIN":
		return "admin"
	case "VOTE":
		return "vote"
	case "MAP":
		return "map"
	case "GAME":
		return "game"
	case "RCON":
		return "rcon"
	}
	return "other"
}

// Persisted says whether a line of this category belongs in the moderation log.
func Persisted(kind string) bool {
	switch kind {
	case "chat", "player", "admin", "vote", "map", "panel":
		return true
	}
	return false
}

var pollRe = regexp.MustCompile(`^(ServerInfo|GameInfo|Rotation|ClientList|ClientVarList [A-Za-z ]+|Ping keepalive|Help)\s*$`)

// IsPoll reports whether an RCON command event is the panel's own polling,
// which would flood the log.
func (e Event) IsPoll() bool {
	return e.Kind == KindRconCmd && pollRe.MatchString(strings.TrimSpace(e.Command))
}

// Chat channels of a player's message.
const (
	ChannelAll  = "all"
	ChannelTeam = "team"
)

// Chat is one message a player typed ("Say;" to everybody, "TeamSay;" to the team).
type Chat struct {
	Channel  string // ChannelAll or ChannelTeam
	Team     string // the team of the player when he wrote
	PlayerID string
	Name     string
	Text     string
}

// ParseChat reads a player's chat message from the fields of a line. The shape is exactly
// CHAT, Say; | TeamSay;, "<team>,<id>,<name>", said:, <text>: five fields. Anything else is not a player's message: a
// message of the server (HostSay;), a line with more fields (a text that carried a field separator), an empty text. A text that
// holds " | " is refused too, because that is how a line is shown in the log: such a text could pass for the
// fields of another line wherever the line is read again from its shown form.
func ParseChat(f []string) (Chat, bool) {
	if len(f) != 5 || f[0] != "CHAT" || f[3] != "said:" {
		return Chat{}, false
	}
	var channel string
	switch f[1] {
	case "Say;":
		channel = ChannelAll
	case "TeamSay;":
		channel = ChannelTeam
	default:
		return Chat{}, false
	}
	team, id, name, ok := ParseRef(f[2])
	if !ok || name == "" {
		return Chat{}, false
	}
	text := f[4]
	if strings.TrimSpace(text) == "" || strings.Contains(text, " | ") || strings.Contains(text, STX) {
		return Chat{}, false
	}
	return Chat{Channel: channel, Team: team, PlayerID: id, Name: name, Text: text}, true
}
