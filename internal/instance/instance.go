// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Package instance is one managed game server: its RCON client, pollers,
// cached live state, mute tracking, ban enforcement and log ring.
package instance

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"math/rand/v2"
	"net"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/bans"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/chatmod"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/gamelog"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/history"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rcon"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/runtime"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/textsafe"
)

// Poll intervals (design: players 5 s, GameInfo 10 s, ServerInfo+Rotation 60 s).
const (
	PlayerEvery  = 5 * time.Second
	GameEvery    = 10 * time.Second
	InfoEvery    = 60 * time.Second
	ServiceEvery = 15 * time.Second
	ringSize     = 500
	kickHold     = 15 * time.Second

	// MaxLogText is the longest text of a log line kept in the ring and the moderation log (bytes).
	MaxLogText = 2048
	// MaxLogLinesPerSecond and MaxLogBurst limit the lines one server may add to the ring and the moderation log;
	// player events, mutes and bans are still read from every line.
	MaxLogLinesPerSecond = 200
	MaxLogBurst          = 400
	// MaxLogBytesPerSecond and MaxLogBytesBurst limit the text of those lines: at most 16 KB per second, about 1.4 GB a
	// day into the moderation log in the worst case (a real server writes a few lines a second of about 100 bytes).
	MaxLogBytesPerSecond = 16 << 10
	MaxLogBytesBurst     = 128 << 10
)

const playerCmd = "ClientVarList ID Name Team Ping Score Kills Deaths KDR Credits IP Admin"

// Chat is what an instance needs of the chat moderation (internal/chatmod): whether it is on, and a way to hand a
// player's message over. Observe never waits and the instance holds no lock of its own while it runs.
type Chat interface {
	Enabled() bool
	Observe(chatmod.Snapshot) string
}

// Deps are the services an instance uses.
type Deps struct {
	Bans    *bans.Service
	History *history.Recorder
	// Chat is the chat moderation; nil (or switched off) changes nothing.
	Chat        Chat
	LatestBuild func() int
	// OnChange is called with the new summary whenever it changed.
	OnChange func(Summary)
	// RunCommand runs the update command (argv, no shell); nil = os/exec.
	RunCommand func(ctx context.Context, argv []string) (string, error)
	// Driver overrides the runtime driver built from the config (tests).
	Driver runtime.Driver
	// Intervals overrides the poll intervals (tests); zero values = defaults.
	PlayerEvery, GameEvery, InfoEvery, ServiceEvery time.Duration
	NoJitter                                        bool
}

type ident struct {
	name, team, ip, hwid, uuid, steam string
	joined                            time.Time
	seen                              time.Time
	// restore: the identifiers of a player who was here before the panel started are still to be read from the
	// history (pollPlayers); until that worked the next poll tries again
	restore bool
	// earlier are the names the player had before in this visit (a change of name), the last few: the chat may still
	// speak of him by one of them
	earlier []string
}

// maxEarlierNames is how many earlier names of a player are kept.
const maxEarlierNames = 8

// Instance is one server.
type Instance struct {
	deps Deps
	rc   *rcon.Client

	mu       sync.Mutex
	cfg      Config
	driver   runtime.Driver
	state    rcon.State
	banner   rcon.Banner
	players  []Player
	game     map[string]string
	info     map[string]string
	rotation []string
	service  string
	pending  *PendingAction
	busy     bool
	busyKind string // restart | update while busy
	idents   map[string]*ident
	kicked   map[string]time.Time
	lastJSON []byte
	ring     []LogLine
	seq      int64
	epoch    string // names this run of the instance: line numbers start at 1 again with a new one
	subs     map[chan LogLine]struct{}
	// detail subscribers get a signal whenever Detail() changed
	detailSubs map[chan struct{}]struct{}
	lastDetail []byte
	// log limits (addLine): a token bucket for game lines, and the map-start work, which runs one at a time
	logTokens   float64
	logBytes    float64
	logLast     time.Time
	logDropped  int
	logDropNote time.Time
	// namesNoted: the log said that chat moderation takes nothing in until the list of the players was read
	namesNoted bool
	mapPending bool
	mapRunning bool
	help       map[string]string
	helpMu     sync.Mutex // serialises CommandsHelp fills
	cmds       []string

	lostAt       time.Time // when the connection was last lost while online: the end of visits that ended unseen
	problem      string    // why the server is offline (rcon.Cause), "" while online
	emptyPolls   int       // consecutive polls with a valid, empty player list
	syncSessions bool      // close sessions of absent players after the next poll
	autoTried    int       // newest build an automatic update was queued for

	mutes   *Mutes
	wake    chan struct{}
	ctx     context.Context // set by Start; ends with Stop
	cancel  context.CancelFunc
	stopped bool
	wg      sync.WaitGroup
}

// rconAddr joins host and port; a bracketed IPv6 host is accepted.
func rconAddr(host string, port int) string {
	return net.JoinHostPort(strings.Trim(host, "[]"), strconv.Itoa(port))
}

// spawn runs f in a goroutine that Stop waits for; it does nothing once the
// instance is stopped.
func (i *Instance) spawn(f func(ctx context.Context)) {
	i.mu.Lock()
	if i.stopped || i.ctx == nil {
		i.mu.Unlock()
		return
	}
	ctx := i.ctx
	i.wg.Add(1)
	i.mu.Unlock()
	go func() {
		defer i.wg.Done()
		f(ctx)
	}()
}

// newEpoch is a random name for one run of an instance.
func newEpoch() string {
	return strconv.FormatUint(rand.Uint64(), 36)
}

// Epoch names this run of the instance. The log numbers (LogLine.Seq) are only comparable within one epoch: a
// replaced instance, or a restarted panel, numbers from 1 again.
func (i *Instance) Epoch() string { return i.epoch }

// New creates an instance; call Start to run it.
func New(cfg Config, deps Deps) (*Instance, error) {
	d := deps.Driver
	if d == nil {
		var err error
		d, err = runtime.New(runtime.Config{Kind: cfg.Runtime, Unit: cfg.Unit, UserUnit: cfg.UserUnit})
		if err != nil {
			return nil, err
		}
	}
	if deps.PlayerEvery == 0 {
		deps.PlayerEvery = PlayerEvery
	}
	if deps.GameEvery == 0 {
		deps.GameEvery = GameEvery
	}
	if deps.InfoEvery == 0 {
		deps.InfoEvery = InfoEvery
	}
	if deps.ServiceEvery == 0 {
		deps.ServiceEvery = ServiceEvery
	}
	i := &Instance{deps: deps, cfg: cfg, driver: d, state: rcon.StateOffline, service: runtime.Unknown,
		idents: map[string]*ident{}, kicked: map[string]time.Time{}, subs: map[chan LogLine]struct{}{}, detailSubs: map[chan struct{}]struct{}{},
		help: map[string]string{}, mutes: NewMutes(), wake: make(chan struct{}, 1), syncSessions: true, epoch: newEpoch()}
	i.rc = rcon.New(rcon.Options{
		Addr:      rconAddr(cfg.Host, cfg.RconPort),
		Password:  i.password,
		OnLine:    i.onLine,
		OnState:   i.onState,
		OnProblem: i.onProblem,
	})
	return i, nil
}

// problemText is what the shared log says of a cause: no address, path or password, so that people who may not see
// the connection settings can read it.
var problemText = map[rcon.Cause]string{
	rcon.CausePassword:  "the RCON password could not be read from its file",
	rcon.CauseResolve:   "the host name could not be resolved",
	rcon.CauseRefused:   "the connection was refused (nothing listens on the RCON port)",
	rcon.CauseTimeout:   "no answer in time",
	rcon.CauseNetwork:   "the server cannot be reached",
	rcon.CauseLost:      "the connection was lost",
	rcon.CauseNoLogin:   "the server hung up or stayed silent before it accepted the login",
	rcon.CauseViolation: "the server sent a line or an answer that is too long",
}

// onProblem is called when the reason why the server is offline changes: the shared log gets the category, the
// program log the detail (it can hold the path of the password file).
func (i *Instance) onProblem(cause rcon.Cause, detail error) {
	i.mu.Lock()
	i.problem = string(cause)
	name := i.cfg.Name
	i.mu.Unlock()
	i.logPanel("offline: " + problemText[cause])
	if detail != nil {
		log.Printf("instance %s: offline (%s): %v", name, cause, detail)
	}
	i.notify()
}

// Problem is the category of the last reason why the server could not be reached ("" while online or before the first
// try); no address, path or password in it.
func (i *Instance) Problem() string {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.problem
}

func (i *Instance) password() (string, error) {
	i.mu.Lock()
	pw, file := i.cfg.Password, i.cfg.PasswordFile
	i.mu.Unlock()
	if file != "" {
		return ReadPasswordFile(file)
	}
	return pw, nil
}

// MaxPasswordFile is the largest password file the panel reads.
const MaxPasswordFile = 256

// ReadPasswordFile reads an RCON password from a file: at most
// MaxPasswordFile bytes and a single line, so that a file that is not a
// password file (a database, a config) is never sent to a game server.
func ReadPasswordFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, MaxPasswordFile+1))
	if err != nil {
		return "", err
	}
	if len(b) > MaxPasswordFile {
		return "", errors.New("password file too large")
	}
	pw := strings.TrimSpace(string(b))
	if pw == "" || strings.ContainsAny(pw, "\r\n\x00") {
		return "", errors.New("password file must hold one line")
	}
	return pw, nil
}

// Config returns the stored config.
func (i *Instance) Config() Config {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.cfg
}

// Reconfigure applies changes that do not need a new RCON connection.
func (i *Instance) Reconfigure(cfg Config) error {
	d, err := runtime.New(runtime.Config{Kind: cfg.Runtime, Unit: cfg.Unit, UserUnit: cfg.UserUnit})
	if err != nil {
		return err
	}
	i.mu.Lock()
	i.cfg, i.driver = cfg, d
	if cfg.Runtime == runtime.KindNone {
		i.pending = nil
	}
	i.mu.Unlock()
	i.refreshService()
	i.notify()
	return nil
}

// Start runs the RCON client and the pollers until Stop.
func (i *Instance) Start(parent context.Context) {
	ctx, cancel := context.WithCancel(parent)
	i.mu.Lock()
	i.ctx, i.cancel = ctx, cancel
	i.mu.Unlock()
	i.wg.Add(2)
	go func() { defer i.wg.Done(); i.rc.Run(ctx) }()
	go func() { defer i.wg.Done(); i.loop(ctx) }()
}

// Stop ends the goroutines and closes log and detail subscribers.
func (i *Instance) Stop() {
	i.mu.Lock()
	i.stopped = true
	cancel := i.cancel
	i.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	i.wg.Wait()
	i.mu.Lock()
	for c := range i.subs {
		close(c)
		delete(i.subs, c)
	}
	for c := range i.detailSubs {
		close(c)
		delete(i.detailSubs, c)
	}
	i.mu.Unlock()
}

func (i *Instance) onState(s rcon.State, b rcon.Banner) {
	i.mu.Lock()
	if i.state == rcon.StateOnline && s != rcon.StateOnline && i.lostAt.IsZero() {
		i.lostAt = time.Now() // the first loss counts: visits that ended unseen ended then, not at a later flicker
	}
	i.state, i.banner = s, b
	if s != rcon.StateOnline {
		i.players, i.game, i.info, i.rotation = nil, nil, nil, nil
		i.idents = map[string]*ident{}
		i.emptyPolls = 0
		i.cmds, i.help = nil, map[string]string{} // the game may be another build after a reconnect
	}
	if s == rcon.StateOnline {
		i.syncSessions = true
		i.problem = ""
	}
	i.mu.Unlock()
	if s == rcon.StateOnline && i.deps.History != nil {
		// numbers may belong to other people now: the log writes into older sessions only after the list was seen
		i.deps.History.Fence(i.Config().ID, time.Now())
	}
	if s != rcon.StateOnline {
		i.mutes.Clear() // the game may have restarted; nothing is known about mutes
	}
	switch s {
	case rcon.StateOnline:
		i.logPanel("RCON connected")
		select {
		case i.wake <- struct{}{}:
		default:
		}
	case rcon.StateAuthFailed:
		i.logPanel("RCON password rejected")
	}
	i.notify()
}

// loop runs the pollers with jittered start times.
func (i *Instance) loop(ctx context.Context) {
	jit := func(d time.Duration) time.Duration {
		if i.deps.NoJitter {
			return d
		}
		return time.Duration(rand.Int64N(int64(d))) + time.Millisecond
	}
	players := time.NewTimer(jit(i.deps.PlayerEvery))
	game := time.NewTimer(jit(i.deps.GameEvery))
	info := time.NewTimer(jit(i.deps.InfoEvery))
	svc := time.NewTimer(jit(i.deps.ServiceEvery))
	defer players.Stop()
	defer game.Stop()
	defer info.Stop()
	defer svc.Stop()
	i.refreshService()
	i.notify()
	for {
		select {
		case <-ctx.Done():
			return
		case <-i.wake:
			i.pollInfo(ctx)
			i.pollGame(ctx)
			i.pollPlayers(ctx)
		case <-players.C:
			i.pollPlayers(ctx)
			players.Reset(i.deps.PlayerEvery)
		case <-game.C:
			i.pollGame(ctx)
			game.Reset(i.deps.GameEvery)
		case <-info.C:
			i.pollInfo(ctx)
			info.Reset(i.deps.InfoEvery)
		case <-svc.C:
			i.refreshService()
			i.notify()
			svc.Reset(i.deps.ServiceEvery)
		}
	}
}

func (i *Instance) online() bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.state == rcon.StateOnline
}

// Exec runs a raw RCON command with a bounded wait.
func (i *Instance) Exec(ctx context.Context, cmd string) ([][]string, error) {
	return i.rc.Exec(ctx, cmd)
}

func pairs(rows [][]string) map[string]string {
	m := map[string]string{}
	if len(rows) > 0 {
		f := rows[0]
		for k := 0; k+1 < len(f); k += 2 {
			m[f[k]] = f[k+1]
		}
	}
	return m
}

func (i *Instance) pollGame(ctx context.Context) {
	if !i.online() {
		return
	}
	rows, err := i.rc.Exec(ctx, "GameInfo")
	if err != nil {
		return
	}
	i.mu.Lock()
	i.game = pairs(rows)
	i.mu.Unlock()
	i.notify()
}

// pollInfo reads ServerInfo and Rotation (cached 60 s: ServerInfo makes the
// game log a warning on every call).
func (i *Instance) pollInfo(ctx context.Context) {
	if !i.online() {
		return
	}
	if rows, err := i.rc.Exec(ctx, "ServerInfo"); err == nil {
		i.mu.Lock()
		i.info = pairs(rows)
		i.mu.Unlock()
	}
	if rows, err := i.rc.Exec(ctx, "Rotation"); err == nil {
		maps := []string{}
		for _, f := range rows {
			if len(f) > 0 && f[0] != "" {
				maps = append(maps, f[0])
			}
		}
		i.mu.Lock()
		i.rotation = maps
		i.mu.Unlock()
	}
	i.notify()
}

func (i *Instance) refreshService() {
	i.mu.Lock()
	d := i.driver
	i.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	st, err := d.Status(ctx)
	if err != nil {
		st = runtime.Unknown
	}
	i.mu.Lock()
	i.service = st
	i.mu.Unlock()
}

// ---- log ring ----

// mapStarted does the work a new map needs (lift the mutes, read ServerInfo again) in one goroutine that runs one
// pass at a time: a server that writes 'MAP | Start;' without end gets one pending pass, not a goroutine per line.
func (i *Instance) mapStarted() {
	i.mu.Lock()
	i.mapPending = true
	if i.mapRunning {
		i.mu.Unlock()
		return
	}
	i.mapRunning = true
	i.mu.Unlock()
	i.spawn(func(ctx context.Context) {
		for {
			i.mu.Lock()
			if !i.mapPending || ctx.Err() != nil {
				i.mapPending, i.mapRunning = false, false
				i.mu.Unlock()
				return
			}
			i.mapPending = false
			i.mu.Unlock()
			i.unmuteAll(ctx)
			i.pollInfo(ctx) // the map changed; ServerInfo is cached otherwise
		}
	})
}

// allowGameLine takes one line and size bytes of the log budget; i.mu held. Lines over the limit are dropped from the ring and
// the moderation log (not from the player tracking), and the count is logged at most every ten seconds.
func (i *Instance) allowGameLine(now time.Time, size int) bool {
	if i.logLast.IsZero() {
		i.logTokens, i.logBytes = MaxLogBurst, MaxLogBytesBurst
	} else {
		dt := now.Sub(i.logLast).Seconds()
		i.logTokens = min(MaxLogBurst, i.logTokens+dt*MaxLogLinesPerSecond)
		i.logBytes = min(MaxLogBytesBurst, i.logBytes+dt*MaxLogBytesPerSecond)
	}
	i.logLast = now
	if i.logTokens >= 1 && i.logBytes >= float64(size) {
		i.logTokens--
		i.logBytes -= float64(size)
		return true
	}
	i.logDropped++
	if now.Sub(i.logDropNote) >= 10*time.Second {
		log.Printf("instance %s: log flood, %d line(s) dropped (limit %d per second)", i.cfg.ID, i.logDropped, MaxLogLinesPerSecond)
		i.logDropped, i.logDropNote = 0, now
	}
	return false
}

func (i *Instance) addLine(kind, text, actor string) { i.addLineChat(kind, text, actor, nil) }

// addLineChat is addLine for a line that may be a player's message: when chat moderation is on, the message is handed
// over (a snapshot made under i.mu, then i.mu is let go while Observe runs) and the id of its check goes into the
// line before anybody can read it.
func (i *Instance) addLineChat(kind, text, actor string, chat *gamelog.Chat) {
	now := time.Now().UTC()
	text = textsafe.Cut(text, MaxLogText)
	i.mu.Lock()
	if kind != "panel" && !i.allowGameLine(now, len(text)) {
		i.mu.Unlock()
		return
	}
	chatID := ""
	if chat != nil && i.deps.Chat != nil && i.deps.Chat.Enabled() {
		snap := i.chatSnapshot(*chat, now)
		i.mu.Unlock()
		chatID = i.deps.Chat.Observe(snap)
		i.mu.Lock()
	}
	i.seq++
	l := LogLine{Seq: i.seq, TS: now, Kind: kind, Text: text, Actor: actor, ChatID: chatID}
	i.ring = append(i.ring, l)
	if len(i.ring) > ringSize {
		i.ring = append([]LogLine(nil), i.ring[len(i.ring)-ringSize:]...)
	}
	for c := range i.subs {
		select {
		case c <- l:
		default: // slow reader: drop; it can resync with ?since=
		}
	}
	id := i.cfg.ID
	i.mu.Unlock()
	if i.deps.History != nil {
		i.deps.History.Log(id, now, kind, text, actor)
	}
}

// chatSnapshot is the state chat moderation needs of one message: who is on the server, with the identifiers the
// panel knows. A player the log did not tell the name of (he was here before the panel started) has the name of the player
// list, and one who is in the list only is there as well, because his name stands in what the others write. Until the list
// was read once the names are not known, and the message says so. i.mu is held.
func (i *Instance) chatSnapshot(c gamelog.Chat, now time.Time) chatmod.Snapshot {
	snap := chatmod.Snapshot{ServerID: i.cfg.ID, At: now, Channel: c.Channel, Team: c.Team, PlayerID: c.PlayerID, Name: c.Name, Text: c.Text,
		Players: make([]chatmod.Player, 0, len(i.idents)+len(i.players)), NamesUnknown: i.players == nil}
	if snap.NamesUnknown && !i.namesNoted {
		i.namesNoted = true
		log.Printf("instance %s: chat moderation takes no message in until the list of the players was read", i.cfg.ID)
	} else if !snap.NamesUnknown {
		i.namesNoted = false
	}
	listed := make(map[string]Player, len(i.players))
	for _, p := range i.players {
		listed[p.ID] = p
	}
	for id, d := range i.idents {
		name, earlier := d.name, d.earlier
		if name == "" {
			name = listed[id].Name
		} else if now := listed[id].Name; now != "" && now != name && !slices.Contains(earlier, now) {
			// a change of name the log did not show: the list has the current one, and the others write that
			earlier = append(slices.Clone(earlier), now)
		}
		snap.Players = append(snap.Players, chatmod.Player{ID: id, Name: name, Team: d.team, HWID: d.hwid, UUID: d.uuid, SteamID: d.steam,
			Restoring: d.restore, Joined: d.joined, Earlier: earlier})
	}
	for _, p := range i.players {
		if _, ok := i.idents[p.ID]; !ok {
			snap.Players = append(snap.Players, chatmod.Player{ID: p.ID, Name: p.Name, Team: p.Team})
		}
	}
	return snap
}

// AnyIdent says whether the identifiers of one player on the server satisfy match (hardware id, UUID, SteamID as the panel
// holds them). Erasing a person asks it: a player whose join the history has not written yet is still here.
func (i *Instance) AnyIdent(match func(hwid, uuid, steam string) bool) bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	for _, d := range i.idents {
		if match(d.hwid, d.uuid, d.steam) {
			return true
		}
	}
	return false
}

// ForgetLines removes the lines of the log ring for which match says so (erasing a person) and says how many went.
// Clients that read the ring later do not see them; a line already sent to an open stream cannot be called back.
func (i *Instance) ForgetLines(match func(ts time.Time, kind, text string) bool) int {
	i.mu.Lock()
	defer i.mu.Unlock()
	kept := make([]LogLine, 0, len(i.ring))
	for _, l := range i.ring {
		if !match(l.TS, l.Kind, l.Text) {
			kept = append(kept, l)
		}
	}
	n := len(i.ring) - len(kept)
	i.ring = kept
	return n
}

func (i *Instance) logPanel(text string) { i.addLine("panel", text, "") }

// logPanelBy logs a panel line written on behalf of a user.
func (i *Instance) logPanelBy(actor, text string) { i.addLine("panel", text, actor) }

type actorKey struct{}

// WithActor marks a context with the name of the user acting, so the log
// lines and moderation log entries of the action carry it.
func WithActor(ctx context.Context, name string) context.Context {
	return context.WithValue(ctx, actorKey{}, name)
}

// ActorOf returns the user name of a context ("" if none).
func ActorOf(ctx context.Context) string {
	s, _ := ctx.Value(actorKey{}).(string)
	return s
}

// SubscribeLog returns the ring lines with seq > since and a live channel.
// The channel is closed on cancel or when the instance stops.
func (i *Instance) SubscribeLog(since int64) (backlog []LogLine, live <-chan LogLine, cancel func()) {
	ch := make(chan LogLine, 128)
	i.mu.Lock()
	if i.stopped {
		i.mu.Unlock()
		close(ch)
		return nil, ch, func() {}
	}
	if since > i.seq { // a client of an earlier run of the panel: start over
		since = 0
	}
	for _, l := range i.ring {
		if l.Seq > since {
			backlog = append(backlog, l)
		}
	}
	i.subs[ch] = struct{}{}
	i.mu.Unlock()
	return backlog, ch, func() {
		i.mu.Lock()
		if _, ok := i.subs[ch]; ok {
			delete(i.subs, ch)
			close(ch)
		}
		i.mu.Unlock()
	}
}

// ---- log events ----

func (i *Instance) onLine(fields []string) {
	ev := gamelog.Parse(fields)
	now := time.Now()
	i.mutes.Observe(ev, now)
	switch ev.Kind {
	case gamelog.KindEnter, gamelog.KindHWID, gamelog.KindExit, gamelog.KindChangeName:
		i.trackPlayer(ev, now)
	case gamelog.KindMapStart:
		i.mapStarted()
	}
	if !ev.IsPoll() {
		var chat *gamelog.Chat
		if ev.Kind == gamelog.KindChat {
			if c, ok := gamelog.ParseChat(fields); ok {
				chat = &c
			}
		}
		i.addLineChat(gamelog.Category(fields), gamelog.Text(fields), "", chat)
	}
}

// MaxIdents is the most players the panel keeps identifiers of per server (a game server holds a few dozen; the
// bound is for a log that names ever new player numbers).
const MaxIdents = 1024

// rename makes now the name of the player and keeps the one he had (and the one the log says he had) for the chat.
func (d *ident) rename(now, old string) {
	for _, n := range []string{d.name, old} {
		if n == "" || n == now {
			continue
		}
		dup := false
		for _, e := range d.earlier {
			dup = dup || e == n
		}
		if !dup {
			d.earlier = append(d.earlier, n)
		}
	}
	if len(d.earlier) > maxEarlierNames {
		d.earlier = append([]string(nil), d.earlier[len(d.earlier)-maxEarlierNames:]...)
	}
	d.name = now
}

// putIdent stores the identifiers of one player; i.mu is held. At the limit the entry seen longest ago makes room,
// but never one of a player who was in the last player list: for them the map may grow past the limit.
func (i *Instance) putIdent(id string, d *ident) {
	if _, ok := i.idents[id]; !ok && len(i.idents) >= MaxIdents {
		listed := make(map[string]bool, len(i.players))
		for _, p := range i.players {
			listed[p.ID] = true
		}
		oldest, at := "", time.Time{}
		for k, v := range i.idents {
			if listed[k] {
				continue
			}
			if oldest == "" || v.seen.Before(at) {
				oldest, at = k, v.seen
			}
		}
		if oldest != "" {
			delete(i.idents, oldest)
		}
	}
	i.idents[id] = d
}

// trackPlayer follows who is on the server and enforces bans. Enforcing never waits for the database: the identity
// is kept in memory and checked against the bans first, the history is written afterwards, through a queue.
func (i *Instance) trackPlayer(ev gamelog.Event, now time.Time) {
	i.mu.Lock()
	switch ev.Kind {
	case gamelog.KindEnter:
		i.putIdent(ev.PlayerID, &ident{name: ev.Name, team: ev.Team, ip: ev.IP, hwid: ev.HWID, uuid: ev.UUID, steam: ev.SteamID, joined: now, seen: now})
	case gamelog.KindHWID:
		d := i.idents[ev.PlayerID]
		if d == nil {
			d = &ident{name: ev.Name, team: ev.Team, joined: now, seen: now}
			i.putIdent(ev.PlayerID, d)
		}
		if ev.HWID != "" {
			d.hwid = ev.HWID
		}
		if ev.UUID != "" {
			d.uuid = ev.UUID
		}
		if ev.SteamID != "" {
			d.steam = ev.SteamID
		}
	case gamelog.KindExit:
		delete(i.idents, ev.PlayerID)
		delete(i.kicked, ev.PlayerID)
	case gamelog.KindChangeName:
		if d := i.idents[ev.PlayerID]; d != nil {
			d.rename(ev.Name, ev.OldName)
		}
	}
	i.mu.Unlock()
	if ev.Kind == gamelog.KindEnter || ev.Kind == gamelog.KindHWID {
		i.enforce(ev.PlayerID)
	}
	if i.deps.History != nil {
		i.deps.History.TrackAsync(i.Config().ID, ev, now)
	}
}

// unmuteAll lifts every known mute when a new map starts (mutes last a round).
func (i *Instance) unmuteAll(parent context.Context) {
	ids := i.mutes.IDs()
	if len(ids) == 0 {
		return
	}
	for _, id := range ids {
		ctx, cancel := context.WithTimeout(parent, 10*time.Second)
		_, err := i.rc.Exec(ctx, "TextUnMute pid"+id)
		cancel()
		if err == nil || !errors.Is(err, rcon.ErrTimeout) {
			i.mutes.Forget(id)
		}
	}
	i.logPanel("new round: " + strconv.Itoa(len(ids)) + " mute(s) lifted")
}

// ---- player poll, bans, pending ----

func atoi(s string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(s))
	return n
}

func teamName(t string) string {
	switch t {
	case "0":
		return "GDI"
	case "1":
		return "Nod"
	}
	return t
}

// hasPlayerHeader reports whether rows start with a ClientVarList header (a
// row with an ID column); anything else, such as a stale reply to another
// command, is not a player list.
func hasPlayerHeader(rows [][]string) bool {
	if len(rows) == 0 {
		return false
	}
	for _, h := range rows[0] {
		if strings.EqualFold(strings.TrimSpace(h), "id") {
			return true
		}
	}
	return false
}

// parsePlayers reads a ClientVarList answer (first row = header).
func parsePlayers(rows [][]string) []Player {
	if len(rows) == 0 {
		return nil
	}
	col := map[string]int{}
	for k, h := range rows[0] {
		col[strings.ToLower(h)] = k
	}
	if _, ok := col["id"]; !ok {
		col = map[string]int{"id": 0, "name": 1, "team": 2, "ping": 3, "score": 4, "kills": 5, "deaths": 6, "kdr": 7, "credits": 8, "ip": 9, "admin": 10}
	}
	get := func(r []string, k string) string {
		if idx, ok := col[k]; ok && idx < len(r) {
			return strings.TrimSpace(r[idx])
		}
		return ""
	}
	out := []Player{}
	for _, r := range rows[1:] {
		id := get(r, "id")
		if !pidRe.MatchString(id) {
			continue
		}
		adm := strings.ToLower(get(r, "admin"))
		out = append(out, Player{
			ID: id, Name: get(r, "name"), Team: teamName(get(r, "team")),
			Ping: atoi(get(r, "ping")), Score: atoi(get(r, "score")), Kills: atoi(get(r, "kills")),
			Deaths: atoi(get(r, "deaths")), Credits: atoi(get(r, "credits")),
			Admin: adm != "" && adm != "none" && adm != "0" && adm != "false",
			IP:    get(r, "ip"),
		})
	}
	return out
}

func (i *Instance) pollPlayers(ctx context.Context) {
	if !i.online() {
		return
	}
	asked := time.Now()
	rows, err := i.rc.Exec(ctx, playerCmd)
	if err != nil || !hasPlayerHeader(rows) {
		return // no answer, or an answer that is not a player list
	}
	list := parsePlayers(rows)
	now := time.Now()
	id := i.Config().ID

	nameOf, ipOf := map[string]string{}, map[string]string{}
	for _, p := range list {
		nameOf[p.ID], ipOf[p.ID] = p.Name, p.IP
	}

	names := map[string]string{}
	i.mu.Lock()
	for k := range list {
		p := &list[k]
		names[p.ID] = p.Name
		d := i.idents[p.ID]
		if d == nil {
			// a player who joined before the panel started: the identifiers come from the history after the
			// bans were checked with what the list says (restoreIdentities)
			d = &ident{seen: now, restore: i.deps.History != nil}
			i.putIdent(p.ID, d)
		}
		d.seen = now
		if p.IP != "" {
			d.ip = p.IP
		}
		p.IP, p.HWID, p.UUID, p.SteamID = d.ip, d.hwid, d.uuid, d.steam
		if !d.joined.IsZero() {
			j := d.joined.UTC()
			p.JoinedAt = &j
		}
	}
	present := map[string]bool{}
	who := map[string]history.Who{}
	for _, p := range list {
		present[p.ID] = true
		who[p.ID] = history.Who{Name: p.Name, IP: ipOf[p.ID]}
	}
	for pid, d := range i.idents { // forget players gone for a while (missed Exit)
		if !present[pid] && now.Sub(d.seen) > 30*time.Second {
			delete(i.idents, pid)
		}
	}
	i.mu.Unlock()
	i.mutes.SetNames(names)
	for k := range list {
		list[k].Muted = i.mutes.Is(list[k].ID)
	}
	i.mu.Lock()
	i.players = list
	if len(list) == 0 {
		i.emptyPolls++
	} else {
		i.emptyPolls = 0
	}
	doSync := i.syncSessions
	i.syncSessions = false
	lostAt := i.lostAt
	if doSync {
		i.lostAt = time.Time{}
	}
	i.mu.Unlock()

	// bans first, with what is in memory: they never wait for the database
	for _, p := range list {
		i.enforce(p.ID)
	}
	if i.deps.History != nil {
		i.restoreIdentities(id, list, nameOf, ipOf)
		if doSync {
			// players that left while the log was not readable: close their sessions
			i.deps.History.CloseAbsent(id, who, asked, lostAt)
		}
	}
	i.checkPending()
	i.notify()
}

// restoreIdentities reads the identifiers of players who were here before the panel started from the history, then
// checks them against the bans again. Only the open session of the same person counts: an ID is reused by the game,
// and an old session of someone else must not lend its identifiers. A history that cannot be read leaves the player
// marked, so the next poll asks again (a failed read is not "no history"). The session must also have the address the
// player list shows: after a restart of the game the same name and number can be another person.
func (i *Instance) restoreIdentities(id string, list []Player, nameOf, ipOf map[string]string) {
	type task struct {
		pid string
		d   *ident
	}
	var todo []task
	i.mu.Lock()
	for _, p := range list {
		if d := i.idents[p.ID]; d != nil && d.restore {
			todo = append(todo, task{p.ID, d})
		}
	}
	i.mu.Unlock()
	var restored []string
	for _, tk := range todo {
		pid := tk.pid
		s, ok, err := i.deps.History.LatestErr(id, pid)
		if err != nil {
			log.Printf("%s: the identifiers of players already on the server could not be read from the history yet: %v", i.Config().Name, err)
			break // the database does not answer: one wait is enough, the next poll asks again
		}
		i.mu.Lock()
		// the lookup took a while: the player may have left and her id may belong to someone else now (a new
		// *ident), or the log may have delivered her identifiers meanwhile. Only the same person's entry that is
		// still waiting is filled, and only where it is empty.
		if d := i.idents[pid]; d == tk.d && d.restore {
			d.restore = false
			if ok && s.LeftAt == nil && strings.EqualFold(textsafe.Clean(s.Name), nameOf[pid]) && SameIP(s.IP, ipOf[pid]) {
				fill := func(dst *string, v string) {
					if *dst == "" {
						*dst = v
					}
				}
				fill(&d.name, s.Name)
				fill(&d.team, s.Team)
				fill(&d.hwid, s.HWID)
				fill(&d.uuid, s.UUID)
				fill(&d.steam, s.SteamID)
				fill(&d.ip, s.IP)
				if d.joined.IsZero() {
					d.joined = s.JoinedAt
				}
				restored = append(restored, pid)
			}
		}
		i.mu.Unlock()
	}
	if len(restored) == 0 {
		return
	}
	i.mu.Lock()
	for k := range i.players { // the list of this poll shows what was restored
		p := &i.players[k]
		for _, pid := range restored {
			if p.ID == pid {
				if d := i.idents[pid]; d != nil {
					p.IP, p.HWID, p.UUID, p.SteamID = d.ip, d.hwid, d.uuid, d.steam
					if !d.joined.IsZero() {
						j := d.joined.UTC()
						p.JoinedAt = &j
					}
				}
			}
		}
	}
	i.mu.Unlock()
	for _, pid := range restored {
		i.enforce(pid)
	}
}

// enforce kicks a player who matches an active ban.
func (i *Instance) enforce(playerID string) {
	if i.deps.Bans == nil {
		return
	}
	i.mu.Lock()
	d := i.idents[playerID]
	if d == nil {
		i.mu.Unlock()
		return
	}
	idn := bans.Identity{HWID: d.hwid, SteamID: d.steam, UUID: d.uuid, IP: d.ip}
	sid := i.cfg.ID
	tags := append([]string(nil), i.cfg.Tags...) // live: tag bans follow the server's current tags
	i.mu.Unlock()
	b := i.deps.Bans.Match(sid, tags, idn)
	if b == nil {
		return
	}
	i.mu.Lock()
	if t, ok := i.kicked[playerID]; ok && time.Since(t) < kickHold {
		i.mu.Unlock()
		return
	}
	i.kicked[playerID] = time.Now()
	if len(i.kicked) > MaxIdents { // only the recent ones count (kickHold)
		for k, t := range i.kicked {
			if time.Since(t) >= kickHold {
				delete(i.kicked, k)
			}
		}
	}
	name := d.name
	i.mu.Unlock()
	i.deps.Bans.RecordHit(b.ID)
	i.spawn(func(parent context.Context) {
		ctx, cancel := context.WithTimeout(parent, 10*time.Second)
		defer cancel()
		_, err := i.Kick(ctx, playerID, "Banned: "+b.Reason)
		msg := "ban #" + strconv.FormatInt(b.ID, 10) + " kicked " + name + " (pid" + playerID + ")"
		if err != nil {
			msg += ": " + err.Error()
		}
		i.logPanel(msg)
	})
}

// ---- summary ----

// Summary returns the cached summary.
func (i *Instance) Summary() Summary {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.summaryLocked()
}

func (i *Instance) summaryLocked() Summary {
	s := Summary{
		ID: i.cfg.ID, Name: i.cfg.Name, State: string(i.state), Host: i.cfg.Host, RconPort: i.cfg.RconPort,
		GamePort: i.cfg.GamePort, Players: len(i.players), Service: i.service, Runtime: i.cfg.Runtime,
		Pending: i.pending, Tags: i.cfg.Tags, TagsManaged: i.cfg.TagsManaged, VersionName: i.banner.VersionName,
	}
	if s.Tags == nil {
		s.Tags = []string{}
	}
	if i.banner.Build > 0 {
		b := i.banner.Build
		s.Build = &b
	}
	if i.busy && i.busyKind == "update" {
		s.Service = "updating" // the game is stopped for the update: not "Stopped", not a service to start by hand
	}
	s.ServerName, s.Map, s.MaxPlayers, s.Bots = i.facts()
	if i.deps.LatestBuild != nil && s.Build != nil {
		if l := i.deps.LatestBuild(); l > 0 && *s.Build < l {
			s.UpdateAvailable = true
		}
	}
	return s
}

// notify pushes the summary to OnChange when it differs from the last one.
func (i *Instance) notify() {
	i.mu.Lock()
	if i.stopped {
		i.mu.Unlock()
		return
	}
	s := i.summaryLocked()
	if len(i.detailSubs) > 0 {
		if db, err := json.Marshal(i.detailLocked()); err == nil && string(db) != string(i.lastDetail) {
			i.lastDetail = db
			for c := range i.detailSubs {
				select {
				case c <- struct{}{}:
				default: // a signal is already waiting
				}
			}
		}
	}
	b, _ := json.Marshal(s)
	if string(b) == string(i.lastJSON) {
		i.mu.Unlock()
		return
	}
	i.lastJSON = b
	i.mu.Unlock()
	if i.deps.OnChange != nil {
		i.deps.OnChange(s)
	}
}

// Detail returns the summary plus live state.
func (i *Instance) Detail() Detail {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.detailLocked()
}

// SubscribeDetail signals on the returned channel whenever Detail() changed.
// The channel is closed when the instance stops.
func (i *Instance) SubscribeDetail() (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	i.mu.Lock()
	if i.stopped {
		i.mu.Unlock()
		close(ch)
		return ch, func() {}
	}
	i.detailSubs[ch] = struct{}{}
	i.lastDetail = nil // the next change check always signals
	i.mu.Unlock()
	return ch, func() {
		i.mu.Lock()
		if _, ok := i.detailSubs[ch]; ok {
			delete(i.detailSubs, ch)
			close(ch)
		}
		i.mu.Unlock()
	}
}

func (i *Instance) detailLocked() Detail {
	cp := func(m map[string]string) map[string]string {
		o := make(map[string]string, len(m))
		for k, v := range m {
			o[k] = v
		}
		return o
	}
	c := i.cfg
	d := Detail{Summary: i.summaryLocked(), Game: cp(i.game), Info: cp(i.info),
		Rotation: append([]string{}, i.rotation...), PlayerList: append([]Player{}, i.players...),
		Config: ServerConfig{Name: c.Name, Host: c.Host, RconPort: c.RconPort, GamePort: c.GamePort,
			PasswordSet: c.Password != "" || c.PasswordFile != "", Runtime: c.Runtime, Unit: c.Unit, UserUnit: c.UserUnit,
			UpdateCommand: c.UpdateCommand, UpdateCommandSet: c.UpdateCommand != "", AutoUpdateWhenEmpty: c.AutoUpdateWhenEmpty, Tags: append([]string{}, c.Tags...)}}
	if d.Config.Runtime == "" {
		d.Config.Runtime = runtime.KindNone
	}
	return d
}

// Player returns a live player.
func (i *Instance) Player(id string) (Player, bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	for _, p := range i.players {
		if p.ID == id {
			return p, true
		}
	}
	return Player{}, false
}

// PlayerCount is the number of players the last poll saw.
func (i *Instance) PlayerCount() int {
	i.mu.Lock()
	defer i.mu.Unlock()
	return len(i.players)
}

// Build is the build from the RCON banner (nil if unknown).
func (i *Instance) Build() *int {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.banner.Build > 0 {
		b := i.banner.Build
		return &b
	}
	return nil
}

// Recheck recomputes the summary (e.g. after a new latest build) and queues
// automatic updates.
func (i *Instance) Recheck() {
	i.checkPending()
	i.notify()
}

var errNoCmd = errors.New("no update command")

func runArgv(ctx context.Context, argv []string) (string, error) {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	ownProcessGroup(cmd)
	cmd.WaitDelay = 5 * time.Second // a child that keeps the output open must not hold the update up after the kill
	out, err := cmd.CombinedOutput()
	return string(out), err
}
