// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package instance

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/bans"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/history"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rcon/rcontest"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/runtime"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

const header = "ID\x02Name\x02Team\x02Ping\x02Score\x02Kills\x02Deaths\x02KDR\x02Credits\x02IP\x02Admin"

type env struct {
	srv  *rcontest.Server
	in   *Instance
	bans *bans.Service
	hist *history.Recorder
	st   *store.Store
	cfg  Config
	deps Deps

	mu      sync.Mutex
	players [][]string
	noList  atomic.Bool // the game gives no player list (restart)
}

func (e *env) setPlayers(p ...[]string) {
	e.mu.Lock()
	e.players = p
	e.mu.Unlock()
}

func setup(t *testing.T, mod func(*Config, *Deps)) *env {
	t.Helper()
	st, err := storetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	bs, _ := bans.New(st)
	hs, _ := history.New(st)
	e := &env{bans: bs, hist: hs, st: st}
	t.Cleanup(func() { e.hist.Close() }) // the one of the last restart (restartAll)
	e.srv = rcontest.New(t, "pw")
	e.srv.Handler = func(cmd string) ([][]string, string) {
		switch {
		case strings.HasPrefix(cmd, "ClientVarList"):
			e.mu.Lock()
			defer e.mu.Unlock()
			rows := [][]string{strings.Split(header, "\x02")}
			return append(rows, e.players...), ""
		case cmd == "GameInfo":
			return [][]string{{"PlayerLimit", "40"}}, ""
		case cmd == "ServerInfo":
			return [][]string{{"Name", "Test Server", "Level", "cq-field", "Bots", "2"}}, ""
		case cmd == "Rotation":
			return [][]string{{"CQ-Field"}, {"CQ-Pharaoh"}}, ""
		case cmd == "Bad":
			return nil, "Unknown command"
		}
		return nil, ""
	}
	cfg := Config{ID: "s1", Name: "S1", Host: "127.0.0.1", RconPort: e.srv.Port(), Password: "pw", Runtime: "none"}
	deps := Deps{Store: st, Audit: audit.New(st), Bans: bs, History: hs, NoJitter: true, PlayerEvery: 40 * time.Millisecond, GameEvery: 40 * time.Millisecond,
		InfoEvery: 200 * time.Millisecond, ServiceEvery: time.Hour}
	if mod != nil {
		mod(&cfg, &deps)
	}
	if _, err := st.DB.Exec(`INSERT INTO servers(id,name,host,rcon_port,created_at) VALUES(?,?,?,?,?)`, cfg.ID, cfg.Name, cfg.Host, cfg.RconPort, store.Time(time.Now())); err != nil {
		t.Fatal(err)
	}
	e.cfg, e.deps = cfg, deps
	in, err := New(cfg, deps)
	if err != nil {
		t.Fatal(err)
	}
	e.in = in
	ctx, cancel := context.WithCancel(context.Background())
	in.Start(ctx)
	t.Cleanup(func() { cancel(); in.Stop() })
	return e
}

func eventually(t *testing.T, what string, f func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if f() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for: %s", what)
}

func (e *env) kicks() []string {
	var out []string
	for _, c := range e.srv.Commands() {
		if strings.HasPrefix(c, "Kick ") || strings.HasPrefix(c, "ForceKick ") {
			out = append(out, c)
		}
	}
	return out
}

func TestSummaryAndPlayers(t *testing.T) {
	e := setup(t, nil)
	e.setPlayers([]string{"5", "Anna", "0", "50", "100", "3", "1", "3.0", "200", "10.0.0.5", "None"})
	eventually(t, "player in summary", func() bool {
		s := e.in.Summary()
		return s.State == "online" && s.Players == 1 && s.MaxPlayers == 40 && s.Map == "cq-field" && s.ServerName == "Test Server" && s.Bots == 2
	})
	s := e.in.Summary()
	if s.Build == nil || *s.Build != 18775 || s.VersionName != "Release 1.0.1250" {
		t.Fatalf("%+v", s)
	}
	d := e.in.Detail()
	if len(d.PlayerList) != 1 || d.PlayerList[0].Team != "GDI" || d.PlayerList[0].IP != "10.0.0.5" || len(d.Rotation) != 2 || d.Config.PasswordSet != true {
		t.Fatalf("%+v", d)
	}
}

func TestEnterEventsFillIdentifiersAndHistory(t *testing.T) {
	e := setup(t, nil)
	eventually(t, "online", func() bool { return e.in.Summary().State == "online" })
	e.setPlayers([]string{"7", "Bob", "1", "20", "0", "0", "0", "0", "0", "1.2.3.4", "None"})
	e.srv.Emit("PLAYER", "Enter;", "Nod,7,Bob", "from", "1.2.3.4", "hwid", "steamid 0x0110ABC", "UUID", "")
	e.srv.Emit("PLAYER", "HWID;", "player", "Nod,7,Bob", "hwid", "HW-1", "UUID", "UU-1")
	eventually(t, "identifiers", func() bool {
		p, ok := e.in.Player("7")
		return ok && p.HWID == "HW-1" && p.UUID == "UU-1" && p.SteamID == "0x0110ABC" && p.JoinedAt != nil
	})
	eventually(t, "history", func() bool {
		s, ok := e.hist.Latest("s1", "7")
		return ok && s.HWID == "HW-1" && s.SteamID == "0x0110ABC"
	})
}

func TestBanEnforcedOnPollAndJoin(t *testing.T) {
	e := setup(t, nil)
	b, _ := e.bans.Create(bans.Input{Name: "x", Identity: bans.Identity{SteamID: "0xBAD"}, Reason: "cheating"})
	eventually(t, "online", func() bool { return e.in.Summary().State == "online" })
	time.Sleep(1100 * time.Millisecond) // the ban's time has whole seconds
	// join event carries the steam id: kicked even before any poll lists the player
	e.srv.Emit("PLAYER", "Enter;", "GDI,9,Cheater", "from", "5.5.5.5", "hwid", "", "steamid", "0xbad", "UUID", "") // as the game writes it
	eventually(t, "kick on join", func() bool { return len(e.kicks()) >= 1 })
	if k := e.kicks()[0]; k != "ForceKick pid9 Banned: cheating" {
		t.Fatalf("kick command %q", k)
	}
	for _, c := range e.srv.Commands() {
		if strings.Contains(strings.ToLower(c), "kickban") {
			t.Fatal("KickBan must never be sent")
		}
	}
	// still listed by the poll: not kicked again within the hold time
	e.setPlayers([]string{"9", "Cheater", "0", "1", "0", "0", "0", "0", "0", "5.5.5.5", "None"})
	time.Sleep(300 * time.Millisecond)
	if len(e.kicks()) != 1 {
		t.Fatalf("kicked %d times", len(e.kicks()))
	}
	eventually(t, "one hit", func() bool { got, _ := e.bans.Get(b.ID); return got.Hits == 1 })
}

func TestRefusedByTheGame(t *testing.T) {
	for out, want := range map[string]bool{"Error: Player already admin": true, " error: x": true, "Set player as admin": false, "": false, "No Error: here": false} {
		if Refused(out) != want {
			t.Errorf("Refused(%q) = %v", out, !want)
		}
	}
}

// The game refuses to remove a banned player: the server's log says so instead of claiming a kick.
func TestRefusedBanKickIsLogged(t *testing.T) {
	e := setup(t, nil)
	base := e.srv.CurrentHandler()
	e.srv.SetHandler(func(cmd string) ([][]string, string) {
		if strings.HasPrefix(cmd, "ForceKick ") {
			return [][]string{{"Error: Failed to kick"}}, ""
		}
		return base(cmd)
	})
	b, _ := e.bans.Create(bans.Input{Name: "x", Identity: bans.Identity{SteamID: "0xBAD"}, Reason: "r"})
	eventually(t, "online", func() bool { return e.in.Summary().State == "online" })
	e.srv.Emit("PLAYER", "Enter;", "GDI,9,Cheater", "from", "5.5.5.5", "hwid", "", "steamid", "0xbad", "UUID", "")
	want := "ban #" + strconv.FormatInt(b.ID, 10) + " did not kick Cheater (pid9), the game refused: Error: Failed to kick"
	eventually(t, want, func() bool {
		lines, _, cancel := e.in.SubscribeLog(0)
		defer cancel()
		return slices.ContainsFunc(lines, func(l LogLine) bool { return l.Text == want })
	})
	if got, _ := e.bans.Get(b.ID); got.Hits != 0 {
		t.Fatalf("a refused kick is a hit (%d)", got.Hits)
	}
}

// Every visit of a banned player counts once: a kick that has to be repeated does not, a second visit does.
func TestEveryReturnOfABannedPlayerCountsOnce(t *testing.T) {
	e := setup(t, nil)
	b, _ := e.bans.Create(bans.Input{Name: "x", Identity: bans.Identity{SteamID: "0xBAD"}, Reason: "r"})
	eventually(t, "online", func() bool { return e.in.Summary().State == "online" })
	time.Sleep(1100 * time.Millisecond) // the ban's time has whole seconds
	enter := func(pid string) {
		e.srv.Emit("PLAYER", "Enter;", "GDI,"+pid+",Cheater", "from", "5.5.5.5", "hwid", "", "steamid", "0xbad", "UUID", "")
	}
	hits := func() int { got, _ := e.bans.Get(b.ID); return got.Hits }
	enter("9")
	eventually(t, "first hit", func() bool { return hits() == 1 })
	e.in.mu.Lock()
	delete(e.in.kicked, "9") // as if kickHold were over and the player were still there
	e.in.mu.Unlock()
	e.in.enforce("9")
	eventually(t, "second kick", func() bool { return len(e.kicks()) == 2 })
	time.Sleep(100 * time.Millisecond)
	if hits() != 1 {
		t.Fatalf("one visit counted %d times", hits())
	}
	enter("10")
	eventually(t, "second visit", func() bool { return hits() == 2 })
}

func TestBanEnforcedByPollViaIP(t *testing.T) {
	e := setup(t, nil)
	e.bans.Create(bans.Input{Identity: bans.Identity{IP: "6.6.6.6"}, MatchIP: true, Reason: "r"})
	e.setPlayers([]string{"3", "Lan", "0", "1", "0", "0", "0", "0", "0", "6.6.6.6", "None"},
		[]string{"4", "Other", "0", "1", "0", "0", "0", "0", "0", "7.7.7.7", "None"})
	eventually(t, "poll kick", func() bool { return len(e.kicks()) == 1 })
	if e.kicks()[0] != "ForceKick pid3 Banned: r" {
		t.Fatalf("%v", e.kicks())
	}
}

func TestMuteTrackingAndRoundReset(t *testing.T) {
	e := setup(t, nil)
	e.setPlayers([]string{"5", "Anna", "0", "50", "100", "3", "1", "3.0", "200", "10.0.0.5", "None"})
	eventually(t, "player", func() bool { return e.in.Summary().Players == 1 })
	e.srv.Emit("RCON", "Command;", "Conn3", "executed:", "TextMute pid5")
	eventually(t, "muted", func() bool { p, _ := e.in.Player("5"); return p.Muted })
	e.srv.Emit("MAP", "Start;", "CQ-Field")
	eventually(t, "unmuted by round start", func() bool {
		p, _ := e.in.Player("5")
		for _, c := range e.srv.Commands() {
			if c == "TextUnMute pid5" {
				return !p.Muted
			}
		}
		return false
	})
}

func TestActions(t *testing.T) {
	e := setup(t, nil)
	eventually(t, "online", func() bool { return e.in.Summary().State == "online" })
	ctx := context.Background()
	if _, err := e.in.Do(ctx, "kick", "12", "bad\nSay hi"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.in.Do(ctx, "changemap", "", "CQ-Field"); err != nil {
		t.Fatal(err)
	}
	cmds := strings.Join(e.srv.Commands(), "|")
	if !strings.Contains(cmds, "Kick pid12 badSay hi") || !strings.Contains(cmds, "ChangeMap CQ-Field") {
		t.Fatalf("%s", cmds)
	}
	for _, c := range []struct {
		a, p, txt string
		want      error
	}{
		{"kick", "x1", "", ErrInvalidPlayer},
		{"warn", "1", "", ErrMissingText},
		{"changemap", "", "a b", ErrInvalidMap},
		{"explode", "", "", ErrUnknownAction},
		{"say", "", "  ", ErrMissingText},
	} {
		if _, err := e.in.Do(ctx, c.a, c.p, c.txt); err != c.want {
			t.Errorf("%s: got %v want %v", c.a, err, c.want)
		}
	}
	if _, err := e.in.Console(ctx, "Bad"); err == nil || !strings.Contains(err.Error(), "Unknown command") {
		t.Fatalf("console error: %v", err)
	}
}

type fakeDriver struct {
	mu   sync.Mutex
	did  []string
	kind string
}

func (f *fakeDriver) Kind() string                           { return f.kind }
func (f *fakeDriver) Status(context.Context) (string, error) { return runtime.Active, nil }
func (f *fakeDriver) Do(_ context.Context, a string) (string, error) {
	f.mu.Lock()
	f.did = append(f.did, a)
	f.mu.Unlock()
	return "", nil
}
func (f *fakeDriver) done() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.did...)
}

func TestPendingRestartWhenEmpty(t *testing.T) {
	fd := &fakeDriver{kind: "systemd"}
	e := setup(t, func(c *Config, d *Deps) { d.Driver = fd })
	e.setPlayers([]string{"5", "Anna", "0", "50", "100", "3", "1", "3.0", "200", "10.0.0.5", "None"})
	eventually(t, "player", func() bool { return e.in.Summary().Players == 1 })
	if err := e.in.SetPending("restart"); err != nil {
		t.Fatal(err)
	}
	if p := e.in.Summary().Pending; p == nil || p.Kind != "restart" {
		t.Fatalf("pending %+v", p)
	}
	time.Sleep(200 * time.Millisecond)
	if len(fd.done()) != 0 {
		t.Fatal("restarted while players are on")
	}
	e.setPlayers()
	eventually(t, "restart when empty", func() bool { return len(fd.done()) == 1 })
	if fd.done()[0] != "restart" || e.in.Summary().Pending != nil {
		t.Fatalf("%v %+v", fd.done(), e.in.Summary().Pending)
	}
}

func TestPendingUpdateRunsCommandWithoutShell(t *testing.T) {
	fd := &fakeDriver{kind: "systemd"}
	var mu sync.Mutex
	var argv []string
	e := setup(t, func(c *Config, d *Deps) {
		d.Driver = fd
		c.UpdateCommand = "/opt/update.sh --fast; rm -rf /"
		d.RunCommand = func(_ context.Context, a []string) (string, error) {
			mu.Lock()
			argv = a
			mu.Unlock()
			return "ok", nil
		}
	})
	eventually(t, "online", func() bool { return e.in.Summary().State == "online" })
	e.setPlayers()
	if err := e.in.SetPending("update"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "update flow", func() bool { return len(fd.done()) == 2 })
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(fd.done(), ",") != "stop,start" || len(argv) != 5 || argv[0] != "/opt/update.sh" || argv[2] != "rm" {
		t.Fatalf("%v %q", fd.done(), argv)
	}
}

func TestRuntimeUnavailableAndPasswordFile(t *testing.T) {
	dir := t.TempDir()
	pf := filepath.Join(dir, "pw")
	os.WriteFile(pf, []byte("pw\n"), 0o600)
	e := setup(t, func(c *Config, d *Deps) { c.Password, c.PasswordFile = "", pf })
	eventually(t, "online via password file", func() bool { return e.in.Summary().State == "online" })
	if _, err := e.in.Runtime(context.Background(), "restart"); err != ErrRuntimeUnavailable {
		t.Fatalf("got %v", err)
	}
	if err := e.in.SetPending("restart"); err != ErrRuntimeUnavailable {
		t.Fatalf("got %v", err)
	}
}

func TestLogRingAndSubscribe(t *testing.T) {
	e := setup(t, nil)
	eventually(t, "online", func() bool { return e.in.Summary().State == "online" })
	e.srv.Emit("CHAT", "Say;", "GDI,1,A", "said:", "hi")
	e.srv.Emit("RCON", "Command;", "Conn1", "executed:", "ServerInfo") // poll noise is dropped
	eventually(t, "chat in ring", func() bool {
		b, _, c := e.in.SubscribeLog(0)
		c()
		for _, l := range b {
			if l.Kind == "chat" && strings.Contains(l.Text, "said: | hi") {
				return true
			}
		}
		return false
	})
	b, live, cancel := e.in.SubscribeLog(0)
	defer cancel()
	for _, l := range b {
		if strings.Contains(l.Text, "ServerInfo") {
			t.Fatal("poll line not filtered")
		}
	}
	e.srv.Emit("CHAT", "Say;", "GDI,1,A", "said:", "again")
	select {
	case l := <-live:
		if !strings.Contains(l.Text, "again") {
			t.Fatalf("%+v", l)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no live line")
	}
}

func TestOfflineWhenNoServer(t *testing.T) {
	in, _ := New(Config{ID: "x", Name: "X", Host: "127.0.0.1", RconPort: 1, Password: "p", Runtime: "none"}, Deps{NoJitter: true})
	ctx, cancel := context.WithCancel(context.Background())
	in.Start(ctx)
	defer func() { cancel(); in.Stop() }()
	s := in.Summary()
	if s.State == "online" || s.Players != 0 || s.Tags == nil {
		t.Fatalf("%+v", s)
	}
}

func TestAdminMessages(t *testing.T) {
	for _, c := range []struct{ a, p, txt, want string }{
		{"announce", "", "Server restarts at 3", "AMsg Server restarts at 3"},
		{"adminmessage", "7", "Stop spawn camping", "PAMsg pid7 Stop spawn camping"},
		{"say", "", "hi", "HostSay hi"},
		{"message", "7", "hi", "HostPrivateSay pid7 hi"},
		{"makeadmin", "7", "x", "MakeAdmin pid7"},
		{"revokeadmin", "7", "x", "ForceKick pid7 Your admin rights were removed"},
	} {
		got, err := BuildCommand(c.a, c.p, c.txt)
		if err != nil || got != c.want {
			t.Errorf("%s: got %q, %v; want %q", c.a, got, err, c.want)
		}
	}
	// #92: whatever the game does with these characters, the text of an action does not carry them
	for _, action := range []string{"kick", "forcekick", "warn", "message", "adminmessage", "say", "announce"} {
		got, err := BuildCommand(action, "7", "a | EndMap; \\u007c \"b\" `c`\nEndMap")
		if err != nil || strings.ContainsAny(got, "|;\\\"`\n") {
			t.Errorf("%s: %q %v", action, got, err)
		}
	}
	if _, err := BuildCommand("adminmessage", "7", " "); err != ErrMissingText {
		t.Errorf("empty admin message: %v", err)
	}
	if _, err := BuildCommand("announce", "", ""); err != ErrMissingText {
		t.Errorf("empty announce: %v", err)
	}
}

func TestDetailSubscription(t *testing.T) {
	e := setup(t, nil)
	eventually(t, "online", func() bool { return e.in.Summary().State == "online" })
	changed, cancel := e.in.SubscribeDetail()
	defer cancel()
	// the first change check after subscribing always signals
	select {
	case <-changed:
	case <-time.After(10 * time.Second):
		t.Fatal("no first signal")
	}
	e.setPlayers(anna)
	eventually(t, "player in detail", func() bool {
		select {
		case <-changed:
		default:
		}
		return len(e.in.Detail().PlayerList) == 1
	})
	e.in.Stop()
	select {
	case _, ok := <-changed:
		for ok { // drain a pending signal, then expect the close
			_, ok = <-changed
		}
	case <-time.After(5 * time.Second):
		t.Fatal("channel not closed on stop")
	}
}

// A kick can fail without the game saying so: a banned player who is still there when kickHold is over is kicked again.
func TestBannedPlayerWhoStaysIsKickedAgainAfterTheHold(t *testing.T) {
	e := setup(t, nil)
	e.bans.Create(bans.Input{Identity: bans.Identity{IP: "6.6.6.6"}, MatchIP: true, Reason: "r"})
	e.setPlayers([]string{"3", "Lan", "0", "1", "0", "0", "0", "0", "0", "6.6.6.6", "None"})
	eventually(t, "the first kick", func() bool { return len(e.kicks()) == 1 })
	e.in.mu.Lock()
	e.in.kicked["3"] = time.Now().Add(-kickHold)
	e.in.mu.Unlock()
	eventually(t, "the second kick", func() bool { return len(e.kicks()) == 2 })
}
