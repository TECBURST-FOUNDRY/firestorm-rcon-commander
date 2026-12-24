// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package instance

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/history"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rcon"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/runtime"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/textsafe"
)

// Errors the API maps to codes.
var (
	ErrInvalidPlayer      = errors.New("invalid player")
	ErrInvalidMap         = errors.New("invalid map")
	ErrMissingText        = errors.New("missing text")
	ErrUnknownAction      = errors.New("unknown action")
	ErrRuntimeUnavailable = errors.New("runtime unavailable")
	ErrBadCommand         = errors.New("bad command")
	ErrNoUpdateCommand    = errors.New("no update command configured")
	ErrTextTooLong        = errors.New("text too long")
	ErrBusy               = errors.New("the server is being restarted or updated")
)

// updateTimeout is how long a restart or update may take in all. A variable for tests.
var updateTimeout = 45 * time.Minute

// MaxActionText is the longest text of an action (characters).
const MaxActionText = 500

var (
	mapRe = regexp.MustCompile(`^[A-Za-z0-9_\-]{1,64}$`)
	cmdRe = regexp.MustCompile(`^[A-Za-z0-9_]{1,40}$`)
)

// revokeReason is what the game shows a player whose admin rights are taken away (English, like the game).
const revokeReason = "Your admin rights were removed"

// Clean strips control characters (so no text can start a second command)
// and trims.
func Clean(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return -1
		}
		return r
	}, s)
	return strings.TrimSpace(s)
}

// oneCommand replaces what a game console may read as the end of a command or as an escape. Nobody has confirmed that
// the game does (#92), so the text of an action never carries these characters.
var oneCommand = strings.NewReplacer("|", "/", ";", ",", `\`, "/", `"`, "'", "`", "'")

func formatRows(rows [][]string) string {
	lines := make([]string, 0, len(rows))
	for _, f := range rows {
		lines = append(lines, strings.Join(f, " | "))
	}
	return strings.Join(lines, "\n")
}

// BuildCommand maps an API action to the RCON command line.
func BuildCommand(action, playerID, text string) (string, error) {
	playerID, text = Clean(playerID), oneCommand.Replace(Clean(text))
	if utf8.RuneCountInString(text) > MaxActionText {
		return "", ErrTextTooLong
	}
	needPid := func() error {
		if !pidRe.MatchString(playerID) {
			return ErrInvalidPlayer
		}
		return nil
	}
	verbs := map[string]string{"kick": "Kick", "forcekick": "ForceKick", "mute": "TextMute", "unmute": "TextUnMute",
		"kill": "Kill", "team": "Team", "spectate": "SpectateMode", "unspectate": "NormalMode", "makeadmin": "MakeAdmin"}
	switch action {
	case "kick", "forcekick", "mute", "unmute", "kill", "team", "spectate", "unspectate", "makeadmin":
		if err := needPid(); err != nil {
			return "", err
		}
		cmd := verbs[action] + " pid" + playerID
		if (action == "kick" || action == "forcekick") && text != "" {
			cmd += " " + text
		}
		return cmd, nil
	case "revokeadmin":
		// The game has no command that takes admin rights away, and it keeps those of MakeAdmin only with the player's
		// presence: out and in again ends them. A plain Kick does nothing to an admin.
		if err := needPid(); err != nil {
			return "", err
		}
		return "ForceKick pid" + playerID + " " + revokeReason, nil
	case "warn", "message", "adminmessage":
		if err := needPid(); err != nil {
			return "", err
		}
		if text == "" {
			return "", ErrMissingText
		}
		verb := "Warn"
		switch action {
		case "message":
			verb = "HostPrivateSay"
		case "adminmessage":
			verb = "PAMsg"
		}
		return verb + " pid" + playerID + " " + text, nil
	case "say", "announce":
		if text == "" {
			return "", ErrMissingText
		}
		if action == "announce" {
			return "AMsg " + text, nil // shown as an admin message
		}
		return "HostSay " + text, nil
	case "changemap":
		if !mapRe.MatchString(text) {
			return "", ErrInvalidMap
		}
		return "ChangeMap " + text, nil
	case "endmap":
		return "EndMap", nil
	case "swapteams":
		return "SwapTeams", nil
	}
	return "", ErrUnknownAction
}

// Do runs an action from the API and returns the game's output. The command
// is also written to the log (kind panel).
func (i *Instance) Do(ctx context.Context, action, playerID, text string) (string, error) {
	cmd, err := BuildCommand(action, playerID, text)
	if err != nil {
		return "", err
	}
	i.logPanelBy(ActorOf(ctx), "> "+cmd)
	rows, err := i.rc.Exec(ctx, cmd)
	if err != nil {
		return "", err
	}
	return formatRows(rows), nil
}

// Sent says whether a command may have reached the game, given the error Do or Console returned (nil: it did): not
// when the request was refused before it was sent. A command that got no answer, an error or a timeout may still have
// taken effect, so the API audits it.
func Sent(err error) bool {
	for _, e := range []error{ErrInvalidPlayer, ErrInvalidMap, ErrMissingText, ErrUnknownAction, ErrBadCommand, ErrTextTooLong, ErrRuntimeUnavailable} {
		if errors.Is(err, e) {
			return false
		}
	}
	return true
}

// Console runs a raw RCON command.
func (i *Instance) Console(ctx context.Context, command string) (string, error) {
	command = Clean(command)
	if command == "" {
		return "", ErrBadCommand
	}
	i.logPanelBy(ActorOf(ctx), "> "+command)
	rows, err := i.rc.Exec(ctx, command)
	if err != nil {
		return "", err
	}
	return formatRows(rows), nil
}

// Refused: the game answers a command it did not carry out with a line of text ("Error: Player already admin"). The UI
// (PlayerDialogs.vue) reads it the same way.
func Refused(out string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(out)), "error:")
}

// Kick removes a banned player with a reason (never KickBan). ForceKick, because the game ignores a plain Kick of its admins.
// The next polls leave the player alone for kickHold.
func (i *Instance) Kick(ctx context.Context, playerID, reason string) (string, error) {
	i.mu.Lock()
	i.kicked[playerID] = time.Now()
	i.mu.Unlock()
	return i.Do(ctx, "forcekick", playerID, reason)
}

// Announce shows a line to everyone on the server as an admin message, without waiting for it: what it announces has
// already happened. It says whether the line is on its way: an empty or unconnected server is left out.
func (i *Instance) Announce(actor, line string) bool {
	if i.PlayerCount() == 0 || i.Summary().State != string(rcon.StateOnline) {
		return false
	}
	i.spawn(func(parent context.Context) {
		ctx, cancel := context.WithTimeout(WithActor(parent, actor), 10*time.Second)
		defer cancel()
		if _, err := i.Do(ctx, "announce", "", line); err != nil {
			i.logPanel("the announcement was not shown: " + err.Error())
		}
	})
	return true
}

// Commands returns the game's command list (cached).
func (i *Instance) Commands(ctx context.Context) ([]string, error) {
	i.mu.Lock()
	c := i.cmds
	i.mu.Unlock()
	if c != nil {
		return c, nil
	}
	rows, err := i.rc.Exec(ctx, "Help")
	if err != nil {
		return nil, err
	}
	c = []string{}
	if len(rows) > 0 && len(rows[0]) > 1 {
		c = rows[0][1:]
	}
	i.mu.Lock()
	i.cmds = c
	i.mu.Unlock()
	return c, nil
}

// HelpFor returns the help text of one command (cached).
func (i *Instance) HelpFor(ctx context.Context, name string) (string, error) {
	if !cmdRe.MatchString(name) {
		return "", ErrBadCommand
	}
	key := strings.ToLower(name)
	i.mu.Lock()
	h, ok := i.help[key]
	i.mu.Unlock()
	if ok {
		return h, nil
	}
	rows, err := i.rc.Exec(ctx, "Help "+name)
	if err != nil {
		return "", err
	}
	if len(rows) > 0 {
		h = strings.Join(rows[0], " ")
	}
	i.mu.Lock()
	i.help[key] = h
	i.mu.Unlock()
	return h, nil
}

// CommandHelp is one command with the game's help split into description and
// syntax.
type CommandHelp struct {
	Name   string `json:"name"`
	Help   string `json:"help"`
	Syntax string `json:"syntax"`
}

// helpFanOut bounds the parallel Help calls so listing every command does not
// flood RCON.
const helpFanOut = 4

// ParseHelp splits the game's help text, "<description> Syntax: <syntax>",
// into description and syntax. A text without "Syntax:" is all description.
func ParseHelp(text string) (desc, syntax string) {
	text = strings.TrimSpace(text)
	if k := strings.Index(text, "Syntax:"); k >= 0 {
		return strings.TrimSpace(text[:k]), strings.TrimSpace(text[k+len("Syntax:"):])
	}
	return text, ""
}

// CommandsHelp returns every command with its parsed help. The texts are
// fetched at most helpFanOut at a time and cached per connection (cleared on
// reconnect); a command whose help failed comes back with empty texts and is
// retried by the next call.
func (i *Instance) CommandsHelp(ctx context.Context) ([]CommandHelp, error) {
	names, err := i.Commands(ctx)
	if err != nil {
		return nil, err
	}
	i.helpMu.Lock() // one fill at a time; a second caller finds the cache full
	defer i.helpMu.Unlock()
	var todo []string
	i.mu.Lock()
	for _, n := range names {
		if _, ok := i.help[strings.ToLower(n)]; !ok && cmdRe.MatchString(n) {
			todo = append(todo, n)
		}
	}
	i.mu.Unlock()
	var wg sync.WaitGroup
	sem := make(chan struct{}, helpFanOut)
	for _, n := range todo {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			i.HelpFor(ctx, n) // caches on success
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := make([]CommandHelp, 0, len(names))
	i.mu.Lock()
	defer i.mu.Unlock()
	for _, n := range names {
		d, sx := ParseHelp(i.help[strings.ToLower(n)])
		out = append(out, CommandHelp{Name: n, Help: d, Syntax: sx})
	}
	return out, nil
}

// facts reads server name, map, max players and bot count from the cached
// ServerInfo/GameInfo; the caller holds mu.
func (i *Instance) facts() (name, mapName string, maxPlayers, bots int) {
	return factsFrom(i.info, i.game)
}

// ---- runtime control ----

// Runtime runs start, stop or restart on the service. It holds the busy flag for the whole call, so that a pending
// update or restart cannot start or stop the game meanwhile and a second action gets ErrBusy. A pending action that
// is still wanted runs after it (the next poll or the check below); one that was queued before an admin's stop is
// dropped, as the admin stopped the server on purpose and the update must not start it again.
func (i *Instance) Runtime(ctx context.Context, action string) (string, error) {
	i.mu.Lock()
	d := i.driver
	if d.Kind() == runtime.KindNone {
		i.mu.Unlock()
		return "", ErrRuntimeUnavailable
	}
	switch action {
	case "start", "stop", "restart":
	default:
		i.mu.Unlock()
		return "", ErrUnknownAction
	}
	if i.busy { // a restart, update or action is under way: a start or stop now would cut into it
		i.mu.Unlock()
		return "", ErrBusy
	}
	i.busy, i.busyKind = true, action
	i.mu.Unlock()
	defer func() { // also on a panic of the driver
		i.mu.Lock()
		i.busy, i.busyKind = false, ""
		i.mu.Unlock()
		i.checkPending()
		i.notify()
	}()
	i.logPanelBy(ActorOf(ctx), "service "+action)
	out, err := d.Do(ctx, action)
	if action == "stop" && err == nil {
		i.mu.Lock()
		had := i.pending != nil
		i.pending = nil
		i.mu.Unlock()
		if had {
			i.logPanel("pending action cancelled: the server was stopped")
		}
	}
	i.refreshService()
	return out, err
}

// SetPending queues a restart or update for when the server is empty.
func (i *Instance) SetPending(kind string) error { return i.SetPendingBy("", kind) }

// SetPendingBy is SetPending for a named actor.
func (i *Instance) SetPendingBy(actor, kind string) error {
	i.mu.Lock()
	if i.driver.Kind() == runtime.KindNone {
		i.mu.Unlock()
		return ErrRuntimeUnavailable
	}
	if kind == "update" && len(strings.Fields(i.cfg.UpdateCommand)) == 0 {
		i.mu.Unlock()
		return ErrNoUpdateCommand
	}
	i.pending = &PendingAction{Kind: kind, When: "empty", Since: time.Now().UTC().Truncate(time.Second)}
	i.mu.Unlock()
	i.logPanelBy(actor, "queued "+kind+" when empty")
	i.checkPending()
	i.notify()
	return nil
}

// CancelPending clears a queued action.
func (i *Instance) CancelPending() { i.CancelPendingBy("") }

// CancelPendingBy is CancelPending for a named actor.
func (i *Instance) CancelPendingBy(actor string) {
	i.mu.Lock()
	had := i.pending != nil
	i.pending = nil
	i.mu.Unlock()
	if had {
		i.logPanelBy(actor, "pending action cancelled")
	}
	i.notify()
}

// checkPending queues the automatic update when due and runs a pending
// action once the server reports zero players.
func (i *Instance) checkPending() {
	i.mu.Lock()
	if i.pending == nil && i.cfg.AutoUpdateWhenEmpty && i.driver.Kind() != runtime.KindNone &&
		len(strings.Fields(i.cfg.UpdateCommand)) > 0 && i.banner.Build > 0 && i.deps.LatestBuild != nil {
		// one automatic attempt per target build: after a failure or a
		// cancel it waits for a newer build instead of looping
		if l := i.deps.LatestBuild(); l > i.banner.Build && l > i.autoTried {
			i.autoTried = l
			i.pending = &PendingAction{Kind: "update", When: "empty", Since: time.Now().UTC().Truncate(time.Second)}
		}
	}
	// empty = the game answered with a player list and had no player twice in
	// a row (a single odd answer must not trigger a restart)
	if i.pending == nil || i.busy || i.state != "online" || len(i.players) != 0 || i.players == nil || i.emptyPolls < 2 {
		i.mu.Unlock()
		return
	}
	p := i.pending
	i.pending, i.busy, i.busyKind = nil, true, p.Kind
	i.mu.Unlock()
	i.spawn(func(ctx context.Context) { i.runPending(ctx, p.Kind) })
}

func (i *Instance) runPending(parent context.Context, kind string) {
	defer func() {
		i.mu.Lock()
		i.busy, i.busyKind = false, ""
		i.mu.Unlock()
		i.refreshService()
		i.notify()
	}()
	ctx, cancel := context.WithTimeout(parent, updateTimeout)
	defer cancel()
	i.mu.Lock()
	d, cmdline := i.driver, i.cfg.UpdateCommand
	i.mu.Unlock()
	if kind == "restart" {
		i.logPanel("server empty: restarting")
		if out, err := d.Do(ctx, "restart"); err != nil {
			i.logPanel("restart failed")
			i.programLog("restart failed: %v %s", err, strings.TrimSpace(out))
		}
		return
	}
	argv := strings.Fields(cmdline)
	if len(argv) == 0 {
		i.logPanel("update skipped: no update command")
		return
	}
	// Whatever happens to the stop and to the update, the game is started again, with a context of its own: the
	// update ran out of time, the stop was cut short, or the panel stops managing this server meanwhile. The
	// server must not be left down.
	defer func() {
		sctx, scancel := context.WithTimeout(context.WithoutCancel(parent), 30*time.Second)
		defer scancel()
		if out, err := d.Do(sctx, "start"); err != nil {
			i.logPanel("start failed")
			i.programLog("start failed: %v %s", err, strings.TrimSpace(out))
		}
	}()
	i.logPanel("server empty: stopping for update")
	if out, err := d.Do(ctx, "stop"); err != nil {
		i.logPanel("stop failed")
		i.programLog("stop failed: %v %s", err, strings.TrimSpace(out))
		return
	}
	run := i.deps.RunCommand
	if run == nil {
		run = runArgv
	}
	out, err := run(ctx, argv)
	if len(out) > 2000 {
		out = out[len(out)-2000:]
	}
	if err != nil {
		// The shared log is read by people who may not see the update command: only the outcome goes there; the
		// path and the output go to the program log.
		i.logPanel("update command failed" + exitText(err, ctx))
		i.programLog("update command %q failed: %v\n%s", argv[0], err, strings.TrimSpace(out))
	} else {
		i.logPanel("update command finished")
	}
}

// exitText says how a failed command ended, without its path or output: " (exit code n)", " (timed out)" or "".
func exitText(err error, ctx context.Context) string {
	var ee *exec.ExitError
	switch {
	case ctx.Err() != nil && errors.Is(ctx.Err(), context.DeadlineExceeded):
		return " (timed out)"
	case errors.As(err, &ee) && ee.ExitCode() >= 0:
		return fmt.Sprintf(" (exit code %d)", ee.ExitCode())
	}
	return ""
}

// programLog writes to the program's own log (stderr or the journal): detail that can hold paths and command output.
func (i *Instance) programLog(format string, args ...any) {
	log.Printf("instance %s: "+format, append([]any{i.Config().Name}, args...)...)
}

// SameIP says whether two addresses are the same one (both given; a port after the address does not count).
func SameIP(a, b string) bool { return history.SameIP(a, b) }

// PlayerCheck is what the moderator's dialog showed about the player: the name, and when she joined if the dialog
// knew it. The game hands a player number to somebody else after a leave, so a request that names only the number
// can hit the wrong person.
type PlayerCheck struct {
	Name     string
	JoinedAt *time.Time
}

// Empty says that the request carried nothing to check (an API client that sends only the player number).
func (c PlayerCheck) Empty() bool { return strings.TrimSpace(c.Name) == "" && c.JoinedAt == nil }

// CheckPlayer says whether the player with this number is still the one the check describes. It reads the player
// list and also what the log said since (who entered or left): the list is up to one poll old. A number nobody
// holds does not match.
func (i *Instance) CheckPlayer(pid string, c PlayerCheck) bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	same := func(a string) bool {
		return strings.EqualFold(strings.TrimSpace(textsafe.Clean(a)), strings.TrimSpace(textsafe.Clean(c.Name)))
	}
	var p *Player
	for k := range i.players {
		if i.players[k].ID == pid {
			p = &i.players[k]
		}
	}
	d := i.idents[pid]
	if p == nil || d == nil {
		return false
	}
	if strings.TrimSpace(c.Name) != "" && (!same(p.Name) || d.name != "" && !same(d.name)) {
		return false
	}
	if c.JoinedAt != nil && !d.joined.IsZero() {
		if diff := d.joined.Sub(*c.JoinedAt); diff < -time.Second || diff > time.Second {
			return false
		}
	}
	return true
}
