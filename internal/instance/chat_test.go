// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package instance

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/chatmod"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/gamelog"
)

// fakeChat records what it is handed. Its Observe calls into the instance, which would hang if the instance held its
// own lock while it ran.
type fakeChat struct {
	mu      sync.Mutex
	on      bool
	taken   []chatmod.Snapshot
	id      string
	inspect func()
}

func (f *fakeChat) Enabled() bool { return f.on }

func (f *fakeChat) Observe(s chatmod.Snapshot) string {
	if f.inspect != nil {
		f.inspect()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.taken = append(f.taken, s)
	return f.id
}

func (f *fakeChat) snapshots() []chatmod.Snapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]chatmod.Snapshot(nil), f.taken...)
}

func lastLine(t *testing.T, in *Instance) LogLine {
	t.Helper()
	in.mu.Lock()
	defer in.mu.Unlock()
	if len(in.ring) == 0 {
		t.Fatal("no line in the ring")
	}
	return in.ring[len(in.ring)-1]
}

func chatEnv(t *testing.T, f *fakeChat) *env {
	e := setup(t, func(c *Config, d *Deps) {
		if f != nil {
			d.Chat = f
		}
	})
	eventually(t, "online", func() bool { return e.in.Summary().State == "online" })
	now := time.Now()
	e.in.trackPlayer(gamelog.Event{Kind: gamelog.KindEnter, PlayerID: "7", Name: "Anna", Team: "GDI", UUID: "uu-1", HWID: "hw-1"}, now)
	e.in.trackPlayer(gamelog.Event{Kind: gamelog.KindEnter, PlayerID: "8", Name: "Ben", Team: "Nod"}, now)
	return e
}

func TestAPlayersMessageIsHandedOverAndItsCheckIdGoesIntoTheLine(t *testing.T) {
	f := &fakeChat{on: true, id: "5f0c1f0e-8a57-4a39-9a55-0f7d6b1f2c11"}
	e := chatEnv(t, f)
	e.in.onLine([]string{"CHAT", "Say;", "GDI,7,Anna", "said:", "hello there"})
	l := lastLine(t, e.in)
	if l.ChatID != f.id || l.Kind != "chat" {
		t.Fatalf("%+v", l)
	}
	got := f.snapshots()
	if len(got) != 1 {
		t.Fatalf("%d messages handed over", len(got))
	}
	s := got[0]
	if s.ServerID != "s1" || s.Channel != gamelog.ChannelAll || s.Team != "GDI" || s.PlayerID != "7" || s.Name != "Anna" || s.Text != "hello there" || s.At.IsZero() {
		t.Fatalf("%+v", s)
	}
	byID := map[string]chatmod.Player{}
	for _, p := range s.Players {
		byID[p.ID] = p
	}
	if byID["7"].UUID != "uu-1" || byID["7"].HWID != "hw-1" || byID["7"].Name != "Anna" || byID["8"].Name != "Ben" {
		t.Fatalf("%+v", s.Players)
	}
	// a team message is a team message, and the id is in the JSON of the line as chatId
	e.in.onLine([]string{"CHAT", "TeamSay;", "Nod,8,Ben", "said:", "to my team"})
	if got := f.snapshots(); len(got) != 2 || got[1].Channel != gamelog.ChannelTeam || got[1].Team != "Nod" {
		t.Fatalf("%+v", got)
	}
	j, _ := json.Marshal(lastLine(t, e.in))
	if !strings.Contains(string(j), `"chatId":"5f0c1f0e-8a57-4a39-9a55-0f7d6b1f2c11"`) {
		t.Fatalf("%s", j)
	}
}

func TestObserveRunsWithoutTheLockOfTheInstance(t *testing.T) {
	f := &fakeChat{on: true, id: "x"}
	e := chatEnv(t, f)
	done := make(chan struct{})
	f.inspect = func() {
		// everything the instance offers to its readers takes i.mu: a lock that is still held would hang here
		e.in.Summary()
		e.in.Detail()
		e.in.PlayerCount()
		e.in.Player("7")
		close(done)
	}
	go e.in.onLine([]string{"CHAT", "Say;", "GDI,7,Anna", "said:", "hello"})
	select {
	case <-done:
	case <-timeoutAfter(t):
		t.Fatal("Observe ran with the lock of the instance held")
	}
}

func TestNothingChangesWhileChatModerationIsOffOrAbsent(t *testing.T) {
	off := &fakeChat{on: false, id: "should-not-be-used"}
	for name, f := range map[string]*fakeChat{"absent": nil, "off": off} {
		e := chatEnv(t, f)
		e.in.onLine([]string{"CHAT", "Say;", "GDI,7,Anna", "said:", "hello"})
		l := lastLine(t, e.in)
		j, _ := json.Marshal(l)
		if l.ChatID != "" || strings.Contains(string(j), "chatId") || !strings.Contains(l.Text, "hello") {
			t.Errorf("%s: %s", name, j)
		}
	}
	if len(off.snapshots()) != 0 {
		t.Fatal("a message was handed over while off")
	}
}

func TestOnlyPlayerMessagesAreHandedOver(t *testing.T) {
	f := &fakeChat{on: true, id: "x"}
	e := chatEnv(t, f)
	for _, l := range [][]string{
		{"CHAT", "HostSay;", "hello all"},
		{"CHAT", "HostSay;", "GDI,7,Anna", "said:", "hi"},
		{"CHAT", "Say;", "GDI,7,Anna", "said:", ""},
		{"PLAYER", "Say;", "GDI,7,Anna", "said:", "hi"},
	} {
		e.in.onLine(l)
		if ln := lastLine(t, e.in); ln.ChatID != "" {
			t.Errorf("%v got a check id", l)
		}
	}
	if n := len(f.snapshots()); n != 0 {
		t.Fatalf("%d lines handed over: %+v", n, f.snapshots())
	}
}

// A text that holds the way a line is shown, or a field separator, is still taken: nobody can dodge moderation with it.
func TestATextWithSeparatorsIsHandedOverToo(t *testing.T) {
	f := &fakeChat{on: true, id: "x"}
	e := chatEnv(t, f)
	e.in.onLine([]string{"CHAT", "Say;", "GDI,7,Anna", "said:", "a | b"})
	e.in.onLine([]string{"CHAT", "Say;", "GDI,7,Anna", "said:", "c", "d"})
	got := f.snapshots()
	if len(got) != 2 || got[0].Text != "a | b" || got[1].Text != "c d" {
		t.Fatalf("%+v", got)
	}
}

func TestALineOverTheFloodLimitIsNotHandedOver(t *testing.T) {
	f := &fakeChat{on: true, id: "x"}
	e := chatEnv(t, f)
	for n := 0; n < MaxLogBurst+2000; n++ {
		e.in.onLine([]string{"CHAT", "Say;", "GDI,7,Anna", "said:", "spam"})
	}
	if got := len(f.snapshots()); got > MaxLogBurst+MaxLogLinesPerSecond*5 {
		t.Fatalf("%d messages handed over although the flood limit dropped the lines", got)
	}
}

func timeoutAfter(t *testing.T) <-chan time.Time { return time.After(3 * time.Second) }

func TestForgetLinesRemovesLinesFromTheRing(t *testing.T) {
	e := chatEnv(t, nil)
	e.in.onLine([]string{"CHAT", "Say;", "GDI,7,Anna", "said:", "gone"})
	e.in.onLine([]string{"CHAT", "Say;", "GDI,8,Ben", "said:", "stays"})
	n := e.in.ForgetLines(func(ts time.Time, kind, text string) bool {
		return kind == "chat" && strings.Contains(text, "GDI,7,Anna")
	})
	if n != 1 {
		t.Fatalf("%d lines", n)
	}
	if l := lastLine(t, e.in); !strings.Contains(l.Text, "stays") {
		t.Fatalf("%+v", l)
	}
	e.in.mu.Lock()
	defer e.in.mu.Unlock()
	for _, l := range e.in.ring {
		if strings.Contains(l.Text, "Anna") {
			t.Fatal("the line stays")
		}
	}
}

// pollRow is a row of the player list of the server.
func pollRow(id, name, team string) []string {
	return []string{id, name, team, "10", "0", "0", "0", "0", "0", "203.0.113.9", "none"}
}

// A player who was on the server before the panel started and whose identifiers the history could not restore has no name in
// the log; his name stands in the list of the players, and the others write it in their messages.
func TestAPlayerOnlyTheListKnowsIsHandedOverWithHisName(t *testing.T) {
	f := &fakeChat{on: true, id: "x"}
	e := chatEnv(t, f)
	e.setPlayers(pollRow("9", "Zebulon", "GDI"))
	eventually(t, "the poll lists him", func() bool {
		e.in.mu.Lock()
		defer e.in.mu.Unlock()
		for _, p := range e.in.players {
			if p.ID == "9" {
				return true
			}
		}
		return false
	})
	e.in.mu.Lock()
	e.in.idents["9"] = &ident{seen: time.Now()} // what the poll makes of him when the history has nothing
	e.in.mu.Unlock()
	e.in.onLine([]string{"CHAT", "Say;", "GDI,7,Anna", "said:", "Zebulon is cheating"})
	found := false
	for _, p := range f.snapshots()[0].Players {
		if p.ID == "9" {
			found = true
			if p.Name != "Zebulon" {
				t.Errorf("the name of player 9 is %q", p.Name)
			}
		}
	}
	if !found {
		t.Fatal("player 9 is not in the snapshot")
	}
	// one who is in the list only, with no entry of his own at all, is there with his name as well
	e.in.mu.Lock()
	delete(e.in.idents, "9")
	e.in.mu.Unlock()
	e.in.onLine([]string{"CHAT", "Say;", "GDI,7,Anna", "said:", "Zebulon again"})
	got := f.snapshots()
	seen := false
	for _, p := range got[len(got)-1].Players {
		if p.ID == "9" {
			seen = true
			if p.Name != "Zebulon" {
				t.Errorf("the name of player 9 is %q", p.Name)
			}
		}
	}
	if !seen {
		t.Fatal("a player only the list knows is not in the snapshot")
	}
}

// Before the list of the players was read once, the names on the server are not known, and the message says so.
func TestTheSnapshotSaysWhenTheNamesOnTheServerAreNotKnownYet(t *testing.T) {
	f := &fakeChat{on: true, id: "x"}
	e := chatEnv(t, f)
	e.in.mu.Lock()
	e.in.players = nil
	unknown := e.in.chatSnapshot(gamelog.Chat{Channel: gamelog.ChannelAll, PlayerID: "7", Name: "Anna", Text: "hi"}, time.Now()).NamesUnknown
	e.in.players = []Player{}
	known := !e.in.chatSnapshot(gamelog.Chat{Channel: gamelog.ChannelAll, PlayerID: "7", Name: "Anna", Text: "hi"}, time.Now()).NamesUnknown
	e.in.mu.Unlock()
	if !unknown || !known {
		t.Fatalf("unknown without a list: %v, known with an empty one: %v", unknown, known)
	}
}

// The names a player had before in this visit are handed over, a few of them.
func TestTheEarlierNamesOfAPlayerAreHandedOver(t *testing.T) {
	f := &fakeChat{on: true, id: "x"}
	e := chatEnv(t, f)
	now := time.Now()
	e.in.trackPlayer(gamelog.Event{Kind: gamelog.KindChangeName, PlayerID: "7", OldName: "Anna", Name: "Anni", Team: "GDI"}, now)
	e.in.trackPlayer(gamelog.Event{Kind: gamelog.KindChangeName, PlayerID: "7", OldName: "Anni", Name: "Annika", Team: "GDI"}, now)
	for i := 0; i < 2*maxEarlierNames; i++ {
		e.in.trackPlayer(gamelog.Event{Kind: gamelog.KindChangeName, PlayerID: "7", OldName: "", Name: fmt.Sprintf("Anna%d", i), Team: "GDI"}, now)
	}
	e.in.onLine([]string{"CHAT", "Say;", "Nod,8,Ben", "said:", "hello"})
	for _, p := range f.snapshots()[0].Players {
		if p.ID != "7" {
			continue
		}
		if len(p.Earlier) != maxEarlierNames || p.Earlier[len(p.Earlier)-1] != fmt.Sprintf("Anna%d", 2*maxEarlierNames-2) {
			t.Fatalf("earlier names %v", p.Earlier)
		}
	}
	e.in.trackPlayer(gamelog.Event{Kind: gamelog.KindChangeName, PlayerID: "8", OldName: "Ben", Name: "Benny", Team: "Nod"}, now)
	e.in.onLine([]string{"CHAT", "Say;", "GDI,7,Anna15", "said:", "hello"})
	got := f.snapshots()
	for _, p := range got[len(got)-1].Players {
		if p.ID == "8" && (len(p.Earlier) != 1 || p.Earlier[0] != "Ben") {
			t.Fatalf("earlier names of Ben %v", p.Earlier)
		}
	}
}

// A player the server holds in memory is found by his identifiers, whatever the history has written yet.
func TestAnyIdentFindsAPlayerOnTheServer(t *testing.T) {
	e := chatEnv(t, nil)
	if !e.in.AnyIdent(func(hwid, uuid, steam string) bool { return uuid == "uu-1" && hwid == "hw-1" }) {
		t.Fatal("not found")
	}
	if e.in.AnyIdent(func(hwid, uuid, steam string) bool { return uuid == "somebody-else" }) {
		t.Fatal("found somebody who is not there")
	}
}

// After a change of name the log did not show, the name of the player list is the current one, and the others write that
// one: it is handed over as one more name of the player.
func TestTheNameOfTheListIsHandedOverWhenItDiffersFromTheLogs(t *testing.T) {
	f := &fakeChat{on: true, id: "x"}
	e := chatEnv(t, f)
	e.in.mu.Lock()
	e.in.idents["9"] = &ident{name: "Zeb", team: "GDI", uuid: "uuid-9", seen: time.Now(), earlier: []string{"Zebby"}}
	e.in.players = []Player{{ID: "9", Name: "Zebulon", Team: "GDI"}}
	snap := e.in.chatSnapshot(gamelog.Chat{Channel: gamelog.ChannelAll, PlayerID: "7", Name: "Anna", Text: "hi"}, time.Now())
	e.in.mu.Unlock()
	for _, p := range snap.Players {
		if p.ID != "9" {
			continue
		}
		if p.Name != "Zeb" {
			t.Errorf("the name is %q", p.Name)
		}
		if len(p.Earlier) != 2 || p.Earlier[0] != "Zebby" || p.Earlier[1] != "Zebulon" {
			t.Errorf("other names %v", p.Earlier)
		}
		return
	}
	t.Fatal("player 9 is not in the snapshot")
}

// The list's name that is the one already known adds nothing.
func TestTheNameOfTheListIsNotRepeated(t *testing.T) {
	f := &fakeChat{on: true, id: "x"}
	e := chatEnv(t, f)
	e.in.mu.Lock()
	e.in.idents["9"] = &ident{name: "Zeb", team: "GDI", uuid: "uuid-9", seen: time.Now(), earlier: []string{"Zebulon"}}
	e.in.players = []Player{{ID: "9", Name: "Zebulon", Team: "GDI"}}
	snap := e.in.chatSnapshot(gamelog.Chat{Channel: gamelog.ChannelAll, PlayerID: "7", Name: "Anna", Text: "hi"}, time.Now())
	e.in.players = []Player{{ID: "9", Name: "Zeb", Team: "GDI"}}
	same := e.in.chatSnapshot(gamelog.Chat{Channel: gamelog.ChannelAll, PlayerID: "7", Name: "Anna", Text: "hi"}, time.Now())
	e.in.mu.Unlock()
	for _, s := range []chatmod.Snapshot{snap, same} {
		for _, p := range s.Players {
			if p.ID == "9" && len(p.Earlier) != 1 {
				t.Errorf("other names %v", p.Earlier)
			}
		}
	}
}

// The log says once that messages are refused for want of the list of the players, not once per message.
func TestTheLogSaysOnceThatTheNamesAreNotKnownYet(t *testing.T) {
	f := &fakeChat{on: true, id: "x"}
	e := chatEnv(t, f)
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	e.in.mu.Lock()
	e.in.players = nil
	for n := 0; n < 3; n++ {
		e.in.chatSnapshot(gamelog.Chat{Channel: gamelog.ChannelAll, PlayerID: "7", Name: "Anna", Text: "hi"}, time.Now())
	}
	e.in.mu.Unlock()
	if n := strings.Count(buf.String(), "chat moderation takes no message in"); n != 1 {
		t.Fatalf("%d log lines:\n%s", n, buf.String())
	}
}
