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
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/bans"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/gamelog"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/history"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rcon"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/runtime"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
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

// Deps are the services an instance uses.
type Deps struct {
	Bans        *bans.Service
	History     *history.Recorder
	LatestBuild func() int
	// OnChange is called with the new summary whenever it changed.
	OnChange func(Summary)
	// Store keeps the waiting when-empty action over a restart; nil = in memory only (tests).
	Store *store.Store
	// Audit gets what became of a queued action, under the account that queued it (nil: nothing is written).
	Audit *audit.Log
	// MayRun says whether the account may still restart or update (kind) the server; asked right before a queued
	// action starts. An error means it is not known, and the action waits. nil = always (tests).
	MayRun func(serverID, kind, actorID string) (bool, error)
	// RunCommand runs the update command (argv, no shell); nil = os/exec.
	RunCommand func(ctx context.Context, argv []string) (string, error)
	// Driver overrides the runtime driver built from the config (tests).
	Driver runtime.Driver
	// Intervals overrides the poll intervals (tests); zero values = defaults.
	PlayerEvery, GameEvery, InfoEvery, ServiceEvery time.Duration
	// StoppedGrace overrides StoppedGrace (tests).
	StoppedGrace time.Duration
	NoJitter     bool
}

type ident struct {
	name, team, ip, hwid, uuid, steam string
	joined                            time.Time
	seen                              time.Time
	made                              time.Time // when a line of the log made this entry; zero: a list did
	// restore: the identifiers of a player who was here before the panel started are still to be read from the
	// history (pollPlayers); until that worked the next poll tries again
	restore bool
	// read: that worked once, but events still waited to be written: it is read once more when they are (restore stays)
	read bool
	// renamed: the player has a new name since the last lookup, which the history may not have yet (fillIdentity)
	renamed bool
	// taken is what is known of the person whose visit this entry took over, from an entry before it or from the history,
	// by number, name and address: until the log gives an identifier of her that agrees. With another one this is
	// somebody else with that name and address, and a visit of her own (trackPlayer). An identifier of the entry that
	// taken has too was lent from there (own); it goes as soon as the log gives identifiers and none agrees.
	taken *ident
	// visit outlives the entry: an Enter line for the same stay, or a reconnect, makes a new entry with the same visit
	visit *visit
}

// visit is what the counter of a ban must know about one stay of a player (countReturn); i.mu guards it.
type visit struct {
	seen  time.Time // the first sign of the player
	start time.Time // when the visit began; zero: the join was not seen, the history may know it
	// hit: this visit is in the ban's counter already; a kick that has to be repeated is still one attempt
	hit bool
	// asking: a goroutine is finding out the start
	asking bool
}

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
	pending  *Queued
	busy     bool
	busyKind string // restart | update while busy
	idents   map[string]*ident
	reading  bool              // a goroutine reads identifiers from the history (restoreIdentities)
	before   map[string]*ident // the entries of before the connection was lost, until the first player list after it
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
	mapPending  bool
	mapRunning  bool
	help        map[string]string
	helpMu      sync.Mutex // serialises CommandsHelp fills
	cmds        []string

	lostAt       time.Time // when the connection was last lost while online: the end of visits that ended unseen
	problem      string    // why the server is offline (rcon.Cause), "" while online
	emptyPolls   int       // consecutive polls with a valid, empty player list
	syncSessions bool      // close sessions of absent players after the next poll
	autoTried    int       // newest build an automatic update was queued for

	// the waiting action (pending.go): pendMu makes a change of its row and of pending one step, i.mu guards the flags
	pendMu       sync.Mutex
	pendDirty    bool // the row may differ from memory: it is written again
	pendSyncing  bool // a goroutine is about to do that
	pendClaiming bool // a goroutine is about to start the action
	pendClosed   bool // handed over to the instance that replaces this one
	pendNoted    bool // the program log has the reason why it waits
	pendRunning  bool // a waiting action was started and is not done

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
	defer i.mu.Unlock()
	i.spawnLocked(f)
}

// spawnLocked is spawn for a caller that holds i.mu; it says whether f runs.
func (i *Instance) spawnLocked(f func(ctx context.Context)) bool {
	if i.stopped || i.ctx == nil {
		return false
	}
	ctx := i.ctx
	i.wg.Add(1)
	go func() {
		defer i.wg.Done()
		f(ctx)
	}()
	return true
}

// newEpoch is a random name for one run of an instance.
func newEpoch() string {
	return strconv.FormatUint(rand.Uint64(), 36) //nolint:gosec // G404: a name to tell runs apart, no secret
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
	if deps.StoppedGrace == 0 {
		deps.StoppedGrace = StoppedGrace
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
	text := problemText[cause]
	if errors.Is(detail, errPasswordUnreadable) {
		text = "the stored RCON password cannot be opened (enter it again in the settings of the server, or restore the key file)"
	}
	i.logPanel("offline: " + text)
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

var errPasswordUnreadable = errors.New("the stored RCON password cannot be opened with the key file server-password-key of the data directory: restore that file from your backup, or enter the password of this server again")

func (i *Instance) password() (string, error) {
	i.mu.Lock()
	pw, file, unreadable := i.cfg.Password, i.cfg.PasswordFile, i.cfg.PasswordUnreadable
	i.mu.Unlock()
	if file != "" {
		return ReadPasswordFile(file)
	}
	if unreadable {
		return "", errPasswordUnreadable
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
	defer func() { _ = f.Close() }()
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
	cfg.TagSince = TagsSince(i.cfg, cfg.Tags, time.Now())
	i.cfg, i.driver = cfg, d
	i.mu.Unlock()
	i.refreshService()
	i.checkPending() // what waits may have been queued for another service or command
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

// wakeLoop asks for a poll now; it never waits.
func (i *Instance) wakeLoop() {
	select {
	case i.wake <- struct{}{}:
	default:
	}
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
		if i.before == nil {
			i.before = map[string]*ident{}
		}
		for pid, d := range i.idents { // a second loss before a player list was seen keeps those of the first
			if len(i.before) < MaxIdents {
				i.before[pid] = d
			}
		}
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
		i.wakeLoop()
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
		return time.Duration(rand.Int64N(int64(d))) + time.Millisecond //nolint:gosec // G404: spreads the load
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
	i.checkPending()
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
			i.checkPending() // no player poll does it while the game is offline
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
	settled := !errors.Is(err, runtime.ErrDeactivating)
	if err != nil && settled {
		st = runtime.Unknown
	}
	i.mu.Lock()
	i.service = st
	tell := func() {}
	if p := i.pending; p != nil && !p.stoppedAt.IsZero() && st != runtime.Unknown && settled {
		if st != runtime.Inactive {
			p.stoppedAt = time.Time{}
		} else if !time.Now().Before(p.stoppedAt) { // stopped while the commander was not running: as an admin's stop does
			tell = i.dropPending("the service was not running when the commander started")
		}
	}
	i.mu.Unlock()
	tell()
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

func (i *Instance) addLine(kind, text, actor string) {
	now := time.Now().UTC()
	text = textsafe.Cut(text, MaxLogText)
	i.mu.Lock()
	if kind != "panel" && !i.allowGameLine(now, len(text)) {
		i.mu.Unlock()
		return
	}
	i.seq++
	l := LogLine{Seq: i.seq, TS: now, Kind: kind, Text: text, Actor: actor}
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
		i.addLine(gamelog.Category(fields), gamelog.Text(fields), "")
	}
}

// MaxIdents is the most players the panel keeps identifiers of per server (a game server holds a few dozen; the
// bound is for a log that names ever new player numbers).
const MaxIdents = 1024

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

func (d *ident) ids() history.IDs { return history.IDs{HWID: d.hwid, UUID: d.uuid, SteamID: d.steam} }

func (d *ident) setIDs(v history.IDs) { d.hwid, d.uuid, d.steam = v.HWID, v.UUID, v.SteamID }

// fillIDs gives d the identifiers it does not have yet.
func (d *ident) fillIDs(v history.IDs) { d.setIDs(d.ids().Or(v)) }

// own is the identifiers the log gave for this entry, without those lent from taken.
func (d *ident) own() history.IDs {
	v := d.ids()
	if t := d.taken; t != nil { // the log never gave one that is the same: taken would be gone
		for _, f := range []struct {
			v    *string
			lent string
		}{{&v.HWID, t.hwid}, {&v.UUID, t.uuid}, {&v.SteamID, t.steam}} {
			if strings.EqualFold(*f.v, f.lent) {
				*f.v = ""
			}
		}
	}
	return v
}

// known is an entry with all that tells who has the visit: what it lacks itself is known of who had it before.
func (d *ident) known() *ident {
	k := &ident{name: d.name, ip: d.ip}
	k.setIDs(d.ids())
	if d.taken != nil {
		k.fillIDs(d.taken.ids())
	}
	return k
}

// show puts the identity of a player into the list; i.mu is held.
func (p *Player) show(d *ident) {
	if d.ip != "" { // a hardware id line has no address
		p.IP = d.ip
	}
	p.HWID, p.UUID, p.SteamID, p.JoinedAt = d.hwid, d.uuid, d.steam, nil
	if !d.joined.IsZero() {
		j := d.joined.UTC()
		p.JoinedAt = &j
	}
}

// showPlayer does that for a player of the list there is; i.mu is held.
func (i *Instance) showPlayer(pid string, d *ident) {
	for k := range i.players {
		if p := &i.players[k]; p.ID == pid {
			p.show(d)
		}
	}
}

// samePerson says whether two entries of one player number are the same person: an identifier both have decides,
// else the name and the address do (history.SamePerson).
func (d *ident) samePerson(o *ident) bool {
	if same, known := d.ids().Same(o.ids()); known {
		return same
	}
	return history.SamePerson(d.name, d.ip, o.name, o.ip)
}

// takeOver gives d the visit of an older entry, if that is of the same person (as far as is known); taken stays until
// an identifier says that it is her.
func (d *ident) takeOver(old *ident) bool {
	k := old.known()
	if !k.samePerson(d) {
		return false
	}
	d.visit = old.visit
	if _, known := k.ids().Same(d.ids()); !known {
		d.taken = k
	}
	return true
}

// somebodyElse is what the log says when it contradicts taken: she came while nobody looked, the visit is not hers, and
// neither is what was lent her or is about to be lent her. What the log gave for her stays. i.mu is held.
func (i *Instance) somebodyElse(pid string, d *ident, now time.Time) {
	d.setIDs(d.own())
	d.taken = nil
	d.visit, d.joined = &visit{seen: now, start: now}, now
	d.restore, d.read, d.renamed = false, false, false
	delete(i.kicked, pid) // the kick was meant for the other one: a ban of her own does not wait for it
}

// unseenVisit gives a player whose join was not seen her visit: the one of before the connection was lost if it is
// the same person (the connection was away, the player was not), else one whose start is not known. i.mu is held.
func (i *Instance) unseenVisit(pid string, d *ident, now time.Time) {
	if old := i.before[pid]; old == nil || !d.takeOver(old) {
		d.visit = &visit{seen: now}
	}
}

// trackPlayer follows who is on the server and enforces bans. Enforcing never waits for the database: the identity
// is kept in memory and checked against the bans first, the history is written afterwards, through a queue.
func (i *Instance) trackPlayer(ev gamelog.Event, now time.Time) {
	other := false // the list shows identifiers that may be somebody else's
	i.mu.Lock()
	switch ev.Kind {
	case gamelog.KindEnter:
		d := &ident{name: ev.Name, team: ev.Team, ip: ev.IP, hwid: ev.HWID, uuid: ev.UUID, steam: ev.SteamID, joined: now, seen: now, made: now}
		// The line can come again during a visit, or after a poll saw the player: without an Exit line the same person
		// is still on the same visit. Only that is kept; the identifiers are the ones of the new line.
		if old := i.idents[ev.PlayerID]; old != nil && d.takeOver(old) {
			if !old.joined.IsZero() {
				d.joined = old.joined
			}
		} else {
			d.visit = &visit{seen: now, start: now}
		}
		i.putIdent(ev.PlayerID, d)
	case gamelog.KindHWID:
		d := i.idents[ev.PlayerID]
		line := history.IDs{HWID: ev.HWID, UUID: ev.UUID, SteamID: ev.SteamID}
		if d == nil {
			// with the identifiers: they tell her from somebody else with the name and number of before. Her join was not
			// seen: what it said (the SteamID) the history may have
			d = &ident{name: ev.Name, team: ev.Team, hwid: ev.HWID, uuid: ev.UUID, steam: ev.SteamID, joined: now, seen: now, made: now, restore: i.deps.History != nil}
			i.unseenVisit(ev.PlayerID, d, now)
			i.putIdent(ev.PlayerID, d)
		}
		if d.taken != nil { // compared with the line alone: the entry may have what was lent
			switch lent := d.taken.ids(); {
			case line == history.IDs{}: // says nothing
			case lent.MayBe(line):
				d.taken = nil
			case lent.Contradicts(line):
				i.somebodyElse(ev.PlayerID, d, now)
				other = true
			default: // nothing in common: not proven to be somebody else, but nothing says that what was lent is hers
				d.setIDs(d.own())
				other = true
			}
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
		if other { // not at the next poll: a ban made from the list takes what it shows
			i.showPlayer(ev.PlayerID, d)
		}
	case gamelog.KindExit:
		delete(i.idents, ev.PlayerID)
		delete(i.before, ev.PlayerID)
		delete(i.kicked, ev.PlayerID)
	case gamelog.KindChangeName:
		if d := i.idents[ev.PlayerID]; d != nil {
			d.name = ev.Name
			if d.restore || d.read {
				d.restore, d.renamed = true, true
			}
		}
	}
	i.mu.Unlock()
	if ev.Kind == gamelog.KindEnter || ev.Kind == gamelog.KindHWID {
		i.enforce(ev.PlayerID)
	}
	if i.deps.History != nil {
		i.deps.History.TrackAsync(i.Config().ID, ev, now)
	}
	if other {
		i.notify()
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

	ipOf := map[string]string{}
	for _, p := range list {
		ipOf[p.ID] = p.IP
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
			d = &ident{name: p.Name, ip: p.IP, seen: now, restore: i.deps.History != nil}
			i.unseenVisit(p.ID, d, now)
			i.putIdent(p.ID, d)
		}
		d.seen = now
		// Whoever came after the list was asked for may have the number of somebody who is still on it: her address is
		// the one of her own line, or comes with the next list.
		if p.IP != "" && !d.made.After(asked) {
			d.ip = p.IP
		}
	}
	i.before = nil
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
	for k := range list { // as they are now: the log may have said meanwhile that somebody is another person
		// not if she left and somebody else has the number: that is for the next list
		if d := i.idents[list[k].ID]; d != nil && history.SamePerson(d.name, "", list[k].Name, "") {
			list[k].show(d)
		}
	}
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
	for k := range list { // not a copy of the player: the list is shared by now (fillIdentity)
		i.enforce(list[k].ID)
	}
	if i.deps.History != nil {
		i.restoreIdentities(id, list)
		if doSync {
			// players that left while the log was not readable: close their sessions
			i.mu.Lock()
			// With what the log said of them since the connection is up: those lines are not in their sessions (Fence). In
			// one step with the queueing, which waits for nothing: a line after this comes after it in the queue too.
			for pid, w := range who {
				if d := i.idents[pid]; d != nil && history.SamePerson(d.name, "", w.Name, "") {
					w.IDs = d.own()
					who[pid] = w
				}
			}
			if !i.deps.History.CloseAbsent(id, who, asked, lostAt) { // the queue is full: the next poll asks again
				i.syncSessions = true
				if !lostAt.IsZero() {
					i.lostAt = lostAt
				}
			}
			i.mu.Unlock()
		}
	}
	i.checkPending()
	i.notify()
}

// restoreIdentities reads the identifiers of players who were here before the panel started from the history, then
// checks them against the bans again. It has a goroutine of its own, one at a time: the polls, which enforce bans, do
// not wait for the database. Only the open session of the same person counts: an ID is reused by the game, and an old
// session of someone else must not lend its identifiers. A history that cannot be read leaves the player marked, so the
// next poll asks again (a failed read is not "no history"). The session must also have the address the player list
// shows: after a restart of the game the same name and number can be another person. While events of the server still
// wait to be written (after an outage of the database), the history may not have the join or the hardware id yet: what
// is there is taken, and it is read once more when they are written. Name, number and address can still be somebody
// else's, who came while the panel was away: what was taken is given back when the log says so (ident.taken).
func (i *Instance) restoreIdentities(id string, list []Player) {
	settled := i.deps.History.Settled(id)
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.reading || i.stopped {
		return
	}
	todo := map[string]*ident{}
	for k := range list {
		pid := list[k].ID
		if d := i.idents[pid]; d != nil && d.restore && (settled || !d.read) {
			todo[pid] = d
		}
	}
	if len(todo) == 0 {
		return
	}
	i.reading = true
	i.spawnLocked(func(ctx context.Context) {
		answered := i.readIdentities(ctx, id, todo)
		i.mu.Lock()
		i.reading = false
		if answered { // after a failure the next poll is soon enough
			for _, d := range i.idents {
				if d.restore && !d.read { // came while this ran, as after a short loss of the connection
					i.wakeLoop()
					break
				}
			}
		}
		i.mu.Unlock()
		i.notify()
	})
}

// readIdentities does the lookups of restoreIdentities; false: the history did not answer all of them.
func (i *Instance) readIdentities(ctx context.Context, id string, todo map[string]*ident) bool {
	for pid, asked := range todo {
		settled := i.deps.History.Settled(id) // asked before the lookup: what is written meanwhile may be missing in it
		s, ok, err := i.deps.History.LatestCtx(ctx, id, pid)
		if err != nil {
			if ctx.Err() == nil { // else the instance stops
				log.Printf("%s: the identifiers of players already on the server could not be read from the history yet: %v", i.Config().Name, err)
			}
			return false // the database does not answer: one wait is enough, the next poll asks again
		}
		if i.fillIdentity(pid, asked, s, ok, settled) {
			i.enforce(pid)
		}
	}
	return true
}

// fillIdentity puts what the history has into the entry of a player and into the list; false: nothing was taken.
//
// The lookup took a while: the player may have left and her id may belong to someone else now (a new *ident), the log
// may have delivered her identifiers meanwhile, or a new name. Only the same person's entry that is still waiting is
// filled, only where it is empty, and it is compared as it is now.
func (i *Instance) fillIdentity(pid string, asked *ident, s history.Session, ok, settled bool) bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	d := i.idents[pid]
	if d != asked || !d.restore {
		return false
	}
	// after a new name the history may still have the old one: once more
	d.restore, d.read, d.renamed = !settled || d.renamed, true, false
	if !ok || s.LeftAt != nil || !history.SamePerson(s.Name, s.IP, d.name, d.ip) || !SameIP(s.IP, d.ip) {
		return false
	}
	said, has := d.own(), s.IDs()
	if !has.MayBe(said) {
		return false // the log gave identifiers with this name and address, and none is that of the session
	}
	agrees, _ := has.Same(said)
	switch before := d.taken != nil && d.taken.ids().Contradicts(has); {
	case before && !agrees:
		return false // the log named somebody else before the connection was lost: the session is not of now
	case before: // the session is hers, so the visit that was taken over is not
		i.somebodyElse(pid, d, s.JoinedAt)
	case agrees:
		d.taken = nil
	case said == history.IDs{}: // hers by name and address only: what is lent now is remembered
		k := &ident{name: d.name, ip: d.ip}
		if d.taken != nil {
			k = d.taken.known()
		}
		k.fillIDs(has)
		d.taken = k
	}
	if d.team == "" {
		d.team = s.Team
	}
	d.fillIDs(s.IDs())
	if d.joined.IsZero() {
		d.joined = s.JoinedAt
	}
	i.showPlayer(pid, d)
	return true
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
	who := *d // as she is matched: the log may say meanwhile that she is somebody else
	idn := bans.Identity{HWID: who.hwid, SteamID: who.steam, UUID: who.uuid, IP: who.ip}
	sid := i.cfg.ID
	cfg := i.cfg // live: tag bans follow the server's current tags (a change replaces the slice)
	i.mu.Unlock()
	b := i.deps.Bans.Match(sid, cfg.Tags, idn)
	if b == nil {
		return
	}
	i.mu.Lock()
	if now := i.idents[playerID]; now != d || d.visit != who.visit || d.ids() != who.ids() {
		i.mu.Unlock()
		return // who changed the entry checks it, or the next poll does
	}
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
	name := who.name
	i.mu.Unlock()
	i.spawn(func(parent context.Context) {
		ctx, cancel := context.WithTimeout(parent, 10*time.Second)
		defer cancel()
		out, err := i.Kick(ctx, playerID, "Banned: "+b.Reason)
		kicked := false
		msg := "ban #" + strconv.FormatInt(b.ID, 10) + " kicked " + name + " (pid" + playerID + ")"
		if err != nil {
			msg += ": " + err.Error()
		} else if Refused(out) {
			msg = "ban #" + strconv.FormatInt(b.ID, 10) + " did not kick " + name + " (pid" + playerID + "), the game refused: " + Clean(out)
		} else {
			kicked = true
		}
		i.logPanel(msg)
		if kicked {
			i.countReturn(parent, playerID, d, &who, b, cfg.reachedSince(b))
		}
	})
}

// countRetry is the wait before the history is asked again for the start of a visit (a variable for tests).
var countRetry = time.Second

// countReturn puts a kick into the counter of its ban if the player came back: the counter says how often a banned
// person did, once per visit. Who was on the server already when the ban began to reach it (since) is only removed.
// A visit whose join was not seen has its start in the history. That may take as long as the database does, so this
// runs after the kick, in the goroutine of the kick, and ends with the instance. who is the entry d as it was kicked:
// when the log has said since that d is somebody else, the banned person did not come back.
func (i *Instance) countReturn(ctx context.Context, playerID string, d, who *ident, b *bans.Ban, since time.Time) {
	v := who.visit
	i.mu.Lock()
	if v.hit || v.asking {
		i.mu.Unlock()
		return
	}
	v.asking = true
	start, seen, sid := v.start, v.seen, i.cfg.ID
	i.mu.Unlock()
	counted := false // before this entry existed, by an earlier run of the commander
	if start.IsZero() {
		start = seen
		s, ok, err := i.visitAt(ctx, sid, playerID, who, seen)
		if err != nil {
			i.mu.Lock()
			v.asking = false
			i.mu.Unlock()
			return // the instance stops: the start is not known, so nothing is counted
		}
		if ok {
			start = s.JoinedAt
			// The mark of a visit does not outlive the program, the time of the last hit does: a hit since the visit
			// began was this visit's (or, rarely, somebody else's under the same ban: then one is missing).
			counted = b.LastHitAt != nil && !b.LastHitAt.Before(start)
		}
	}
	hit := !counted && start.Truncate(time.Second).After(since) // the ban's time has whole seconds
	i.mu.Lock()
	hit = hit && d.visit == v
	v.asking, v.start = false, start
	v.hit = hit || counted
	i.mu.Unlock()
	if hit {
		i.deps.Bans.RecordHit(b.ID)
	}
}

// visitAt finds the session of a person that was open at a time. It waits until the history answers and has written
// what was queued; the error is only that ctx ended.
func (i *Instance) visitAt(ctx context.Context, sid, playerID string, who *ident, at time.Time) (history.Session, bool, error) {
	if i.deps.History == nil {
		return history.Session{}, false, nil
	}
	for {
		settled := i.deps.History.Settled(sid)
		s, ok, err := i.deps.History.VisitAt(ctx, sid, playerID, at)
		if err == nil {
			if ok = ok && history.SamePerson(s.Name, s.IP, who.name, who.ip) && !s.IDs().Contradicts(who.ids()); ok || settled {
				return s, ok, nil
			}
		}
		select {
		case <-ctx.Done():
			return history.Session{}, false, ctx.Err()
		case <-time.After(countRetry):
		}
	}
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
		Tags: i.cfg.Tags, TagsManaged: i.cfg.TagsManaged, VersionName: i.banner.VersionName,
		PlayersKnown: i.state == rcon.StateOnline && i.players != nil, UpdateCommandSet: i.cfg.UpdateCommand != "",
	}
	if i.pending != nil {
		s.Pending = &i.pending.PendingAction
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
			PasswordSet: c.Password != "" || c.PasswordUnreadable || c.PasswordFile != "", Runtime: c.Runtime, Unit: c.Unit, UserUnit: c.UserUnit,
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

func runArgv(ctx context.Context, argv []string) (string, error) {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...) //nolint:gosec // G204: the update command of the server, set through the API by who may do that; only with -update-command-dir must the program be in that folder. No shell
	ownProcessGroup(cmd)
	cmd.WaitDelay = 5 * time.Second // a child that keeps the output open must not hold the update up after the kill
	out, err := cmd.CombinedOutput()
	return string(out), err
}
