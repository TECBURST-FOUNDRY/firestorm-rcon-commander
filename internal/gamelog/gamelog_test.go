// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package gamelog

import (
	"bufio"
	"os"
	"strings"
	"testing"
)

func fields(line string) []string { return strings.Split(line, " | ") }

func load(t *testing.T) map[string][][]string {
	t.Helper()
	f, err := os.Open("testdata/lines.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	out := map[string][][]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		l := sc.Text()
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		k, rest, _ := strings.Cut(l, " | ")
		out[k] = append(out[k], strings.Split(rest, " | "))
	}
	return out
}

func TestParseTestdata(t *testing.T) {
	d := load(t)
	for kind, lines := range d {
		for _, f := range lines {
			if got := string(Parse(f).Kind); got != strings.SplitN(kind, "-", 2)[0] {
				t.Errorf("%q parsed as %s, want %s", f, got, kind)
			}
		}
	}
}

func TestEnter(t *testing.T) {
	d := load(t)
	e := Parse(d["enter"][0])
	if e.Team != "GDI" || e.PlayerID != "257" || e.Name != "PlayerOne" || e.IP != "203.0.113.24" || e.HWID != "" || e.SteamID != "" {
		t.Fatalf("%+v", e)
	}
	s := Parse(d["enter-steam"][0])
	if s.SteamID != "0x0110000100ABCDEF" || s.HWID != "" || s.Name != "SteamGuy" {
		t.Fatalf("%+v", s)
	}
}

func TestHWIDExitRename(t *testing.T) {
	d := load(t)
	h := Parse(d["hwid"][0])
	if h.PlayerID != "257" || h.HWID != "c6d3cd1e1-3eb9-9471-fa82-69aa7638e1cc" || h.UUID != "cfa71afe6-4379-b16ca-51ff-16c7c05dc5e" {
		t.Fatalf("%+v", h)
	}
	if e := Parse(d["exit-from"][0]); e.PlayerID != "256" || e.Name != "TECBURST" {
		t.Fatalf("%+v", e)
	}
	if c := Parse(d["changename"][0]); c.Name != "PlayerOne2" || c.OldName != "PlayerOne" {
		t.Fatalf("%+v", c)
	}
	if m := Parse(d["mapstart"][0]); m.Map != "CQ-Wasteland" {
		t.Fatalf("%+v", m)
	}
	r := Parse(d["rconcommand"][0])
	if r.Conn != "Conn3" || r.Command != "TextMute pid256" || r.IsPoll() {
		t.Fatalf("%+v", r)
	}
	if !Parse(d["rconcommand"][1]).IsPoll() {
		t.Fatal("ServerInfo should be a poll")
	}
}

func TestUnescapeAndSplit(t *testing.T) {
	if got := Unescape(`Café a\\b`); got != `Café a\b` {
		t.Fatalf("got %q", got)
	}
	f := Split("CHAT" + STX + "Say;" + STX + `GDI,1,Jürgen`)
	if len(f) != 3 || f[2] != "GDI,1,Jürgen" {
		t.Fatalf("%q", f)
	}
}

func TestCategory(t *testing.T) {
	if Category(fields("CHAT | x")) != "chat" || Category(fields("ZZZ")) != "other" || !Persisted("chat") || Persisted("rcon") {
		t.Fatal("category")
	}
}

// Review 2, F1: text from the game is cleaned where a line is taken apart, so the player list, the log, the
// identity, the history and the bans see one value (NUL removed, invalid UTF-8 replaced).
func TestSplitAndUnescapeCleanTheText(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{`Che\u0000ater`, "Cheater"},
		{"Che\x00ater", "Cheater"},
		{"Che\xffater", "Che�ater"},
	} {
		if got := Unescape(tc.in); got != tc.want {
			t.Errorf("Unescape(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	f := Split("a\x00b\x02c\xffd")
	if len(f) != 2 || f[0] != "ab" || f[1] != "c�d" {
		t.Errorf("Split = %q", f)
	}
}

// The SteamID comes from the Enter line only. A player can pick any name for his hardware id field, so a HWID line
// that says 'steamid ...' must not make that value somebody's SteamID (a ban would then hit another player).
func TestHWIDLineNeverSetsSteamID(t *testing.T) {
	for _, hw := range []string{"steamid 0x0110000100ABCDEF", "SteamID 0x0110000100ABCDEF", "steamid", "steamid 1 2"} {
		ev := Parse(fields("PLAYER | HWID; | player | GDI,257,Mallory | hwid | " + hw + " | UUID | u1"))
		if ev.Kind != KindHWID || ev.SteamID != "" || ev.HWID != "" || ev.UUID != "u1" {
			t.Errorf("%q: %+v", hw, ev)
		}
	}
	ev := Parse(fields("PLAYER | HWID; | player | GDI,257,Bob | hwid | c6d3cd1e1-3eb9 | UUID | u1"))
	if ev.HWID != "c6d3cd1e1-3eb9" || ev.SteamID != "" {
		t.Errorf("a plain hwid: %+v", ev)
	}
	// the Enter line still carries it
	ev = Parse(fields("PLAYER | Enter; | Nod,301,SteamGuy | from | 203.0.113.25 | hwid | steamid 0x0110000100ABCDEF | UUID | "))
	if ev.SteamID != "0x0110000100ABCDEF" {
		t.Errorf("enter: %+v", ev)
	}
}

// The join line of the real game (values made up): the SteamID is a field of its own.
func TestEnterLineOfTheRealGame(t *testing.T) {
	ev := Parse([]string{"PLAYER", "Enter;", "Nod,301,SteamGuy", "from", "203.0.113.25", "hwid", "", "steamid", "0x0110000100ABCDEF", "UUID", ""})
	if ev.Kind != KindEnter || ev.SteamID != "0x0110000100ABCDEF" || ev.HWID != "" || ev.UUID != "" || ev.IP != "203.0.113.25" {
		t.Errorf("Steam login: %+v", ev)
	}
	ev = Parse([]string{"PLAYER", "Enter;", "GDI,302,NoSteam", "from", "203.0.113.26", "hwid", "", "nosteam", "UUID", ""})
	if ev.Kind != KindEnter || ev.SteamID != "" || ev.HWID != "" || ev.UUID != "" {
		t.Errorf("no Steam login: %+v", ev)
	}
	// only a SteamID is one
	for _, v := range []string{"", "UUID", "0x", "0xZZ", "76561197960287930x", "0x01100001000ABCDEF01"} {
		if ev = Parse([]string{"PLAYER", "Enter;", "Nod,303,X", "from", "203.0.113.27", "hwid", "", "steamid", v}); ev.SteamID != "" {
			t.Errorf("%q was taken as a SteamID", v)
		}
	}
}

// The game writes a real backslash as two; a typed \u000a arrives as \\u000a and stays text. An escaped line break
// shows as its picture, never as a line break in the log.
func TestUnescapeIsOnePassFromTheLeft(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{`a\\u000ab`, `a\u000ab`}, // typed text
		{`a\u000ab`, "a\u240ab"},  // an escaped line break: visible
		{`\\\u000a`, "\\\u240a"},  // typed backslash, then an escaped line break
		{`\u0041\\`, `A\`},
		{`x\u007fy`, "x\u2421y"},
		{`\u0085`, `\u0085`}, // a C1 control stays as text
		{`C:\\dir`, `C:\dir`},
		{`Zo\u00ebt`, "Zo\u00ebt"},
	} {
		if got := Unescape(c.in); got != c.want {
			t.Errorf("Unescape(%q) = %q, want %q", c.in, got, c.want)
		}
		if strings.ContainsAny(Unescape(c.in), "\n\r") {
			t.Errorf("Unescape(%q) holds a line break", c.in)
		}
	}
}

// A hardware id with a space at the end is trimmed once, where the line is taken apart: the ban made from it (also
// trimmed) matches.
func TestParsePlayerTrimsIdentifiers(t *testing.T) {
	ev := Parse(Split("PLAYER\x02Enter;\x02GDI,5,Anna\x02from\x02 10.0.0.5 \x02hwid\x02HW-1 \x02nosteam\x02UUID\x02 UU-1 "))
	if ev.HWID != "HW-1" || ev.UUID != "UU-1" || ev.IP != "10.0.0.5" {
		t.Errorf("Enter: hwid %q uuid %q ip %q", ev.HWID, ev.UUID, ev.IP)
	}
	ev = Parse(Split("PLAYER\x02HWID;\x02player\x02GDI,5,Anna\x02hwid\x02HW-2  \x02UUID\x02UU-2\t"))
	if ev.HWID != "HW-2" || ev.UUID != "UU-2" {
		t.Errorf("HWID: hwid %q uuid %q", ev.HWID, ev.UUID)
	}
}

func TestParseChatTakesPlayerMessagesOnly(t *testing.T) {
	line := func(parts ...string) string { return strings.Join(parts, STX) }
	ok := []struct {
		raw  string
		want Chat
	}{
		{line("CHAT", "Say;", "GDI,12,Anna", "said:", "hello there"), Chat{ChannelAll, "GDI", "12", "Anna", "hello there"}},
		{line("CHAT", "TeamSay;", "Nod,3,Bo,b", "said:", "push left"), Chat{ChannelTeam, "Nod", "3", "Bo,b", "push left"}},
		{line("CHAT", "Say;", "GDI,12,Anna", "said:", "a | PLAYER | Exit; | GDI,1,X"), Chat{ChannelAll, "GDI", "12", "Anna", "a | PLAYER | Exit; | GDI,1,X"}},
		{line("CHAT", "Say;", "GDI,12,Anna", "said:", "a", "b"), Chat{ChannelAll, "GDI", "12", "Anna", "a b"}},
		{line("CHAT", "Say;", "GDI,12,Anna", "said:", `quoted \u0041 text`), Chat{ChannelAll, "GDI", "12", "Anna", "quoted A text"}},
	}
	for _, c := range ok {
		got, isChat := ParseChat(Split(c.raw))
		if !isChat || got != c.want {
			t.Errorf("%q: %+v %v", c.raw, got, isChat)
		}
	}
	for name, raw := range map[string]string{
		"server message":   line("CHAT", "HostSay;", "GDI,12,Anna", "said:", "hi"),
		"server says":      line("CHAT", "HostSay;", "hello"),
		"empty text":       line("CHAT", "Say;", "GDI,12,Anna", "said:", ""),
		"blank text":       line("CHAT", "Say;", "GDI,12,Anna", "said:", "  \t"),
		"a field less":     line("CHAT", "Say;", "GDI,12,Anna", "said:"),
		"no player number": line("CHAT", "Say;", "GDI,x,Anna", "said:", "hi"),
		"no name":          line("CHAT", "Say;", "GDI,12,", "said:", "hi"),
		"other word":       line("CHAT", "Say;", "GDI,12,Anna", "says:", "hi"),
		"other kind":       line("PLAYER", "Say;", "GDI,12,Anna", "said:", "hi"),
		"unknown channel":  line("CHAT", "RadioSay;", "GDI,12,Anna", "said:", "hi"),
	} {
		if got, isChat := ParseChat(Split(raw)); isChat {
			t.Errorf("%s was taken: %+v", name, got)
		}
	}
	if _, isChat := ParseChat(nil); isChat {
		t.Error("no fields")
	}
}

func TestNormalizeSteamID(t *testing.T) {
	const want = "0x0110000100ABCDEF"
	for _, in := range []string{"0x0110000100ABCDEF", "0x0110000100abcdef", " 0X0110000100abcdef ", "[U:1:11259375]", "STEAM_0:1:5629687", "steam_1:1:5629687", "76561197971525103"} {
		got, ok := NormalizeSteamID(in)
		if !ok || got != want {
			t.Errorf("%q: %q %v", in, got, ok)
		}
	}
	// the account number 1 is the same in every spelling
	for _, in := range []string{"[U:1:1]", "STEAM_0:1:0", "76561197960265729", "0x0110000100000001"} {
		if got, ok := NormalizeSteamID(in); !ok || got != "0x0110000100000001" {
			t.Errorf("%q: %q %v", in, got, ok)
		}
	}
	for _, in := range []string{"", "abc", "0x", "0x12", "[U:2:5]", "STEAM_0:2:5", "76561197960265727", "1", "0x0110000200000000", "-1", "STEAM_0:1:", "76561197971525103x"} {
		if got, ok := NormalizeSteamID(in); ok {
			t.Errorf("%q was accepted: %q", in, got)
		}
	}
}
