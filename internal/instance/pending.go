// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package instance

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rcon"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/runtime"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

// A restart or update "when empty" that a person queued is kept in the settings table, one row per server, so it
// survives a restart of the commander. pendMu makes each change of the row and of i.pending one step. The polls never
// take it and never touch the database: checkPending decides in memory and leaves the rest to a goroutine.

// Queuer is the account that queued an action: the id its rights are checked with, and the name the logs show.
type Queuer struct{ ID, Name string }

// Queued is a waiting action with what is kept about it but not shown (PendingAction is what everybody sees).
type Queued struct {
	PendingAction
	by     Queuer
	build  int    // the game build when an update was queued, 0 = not known then
	target string // targetOf the config it was queued for
	// auto: queued by the "update automatically when empty" flag, which queues it again after a restart: not stored
	auto bool
	// stoppedAt: from before a restart, and the service was not seen running since. When it is still stopped at this
	// time the action is dropped (refreshService). Zero: it was seen.
	stoppedAt time.Time
	// cancelling: a cancel is waiting for pendMu, the action must not start any more; started: it did. i.mu guards both.
	cancelling, started bool
}

// StoppedGrace is how long after the start of the commander a service may be stopped before the action that waited is
// dropped: a host that boots starts the commander before the game.
const StoppedGrace = 5 * time.Minute

// storedPending is the row in the settings table.
type storedPending struct {
	Kind   string    `json:"kind"`
	Since  time.Time `json:"since"`
	ByID   string    `json:"byId"`
	By     string    `json:"by"`
	Build  int       `json:"build"`
	Target string    `json:"target"`
}

// PendingKey is the settings key of a server's waiting action; it goes with the server (fleet.Remove).
func PendingKey(serverID string) string { return "pending-action:" + serverID }

// targetOf names what an action was queued for: the server, its service and, for an update, the command. A hash,
// because only equality matters.
func targetOf(c Config, kind string) string {
	cmd := ""
	if kind == "update" {
		cmd = c.UpdateCommand
	}
	raw, _ := json.Marshal([]any{strings.ToLower(c.Host), c.RconPort, c.Runtime, c.Unit, c.UserUnit, cmd})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// LoadPending reads the stored action of a server at the start of the commander (nil: none). A row that makes no sense
// is removed; a database that does not answer is an error.
func LoadPending(db *store.Store, serverID string) (*Queued, error) {
	raw, found, err := db.SettingErr(PendingKey(serverID))
	if err != nil || !found {
		return nil, err
	}
	var s storedPending
	if err := json.Unmarshal([]byte(raw), &s); err != nil || (s.Kind != "restart" && s.Kind != "update") {
		log.Printf("instance %s: the stored when-empty action makes no sense and is removed", serverID)
		if _, err := db.DB.Exec(`DELETE FROM settings WHERE key=? AND value=?`, PendingKey(serverID), raw); err != nil {
			log.Printf("instance %s: it could not be removed, the next start tries again: %v", serverID, err)
		}
		return nil, nil
	}
	return &Queued{PendingAction: PendingAction{Kind: s.Kind, When: "empty", Since: s.Since},
		by: Queuer{s.ByID, s.By}, build: s.Build, target: s.Target}, nil
}

// Restore puts a waiting action back, before Start. stored: it was just loaded, so its row is as it should be, and
// whether the service runs is not known yet; otherwise it comes from HandOver and its row is written again (or removed,
// for nil).
func (i *Instance) Restore(q *Queued, stored bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.pendDirty = !stored
	if q != nil {
		c := *q
		if stored {
			c.stoppedAt = time.Now().Add(i.deps.StoppedGrace)
		}
		i.pending = &c
	}
}

// HandOver ends the changes of the waiting action here and returns it, for the instance that replaces this one. It may
// wait for the database, so it comes before Stop: this instance goes on enforcing bans meanwhile.
func (i *Instance) HandOver() *Queued {
	i.pendMu.Lock()
	defer i.pendMu.Unlock()
	i.mu.Lock()
	defer i.mu.Unlock()
	i.pendClosed = true
	if i.pending == nil || i.pending.auto {
		return nil
	}
	c := *i.pending
	c.cancelling = false // that cancel gets ErrBusy
	return &c
}

// writePending makes the row say p (nil: no row); pendMu held. A row is only written for a server that is still
// there, so a write that comes after the removal of the server leaves nothing behind.
func (i *Instance) writePending(p *Queued) error {
	if i.deps.Store == nil {
		return nil
	}
	id := i.Config().ID
	if p == nil {
		_, err := i.deps.Store.DB.Exec(`DELETE FROM settings WHERE key=?`, PendingKey(id))
		return err
	}
	i.mu.Lock()
	row := storedPending{p.Kind, p.Since, p.by.ID, p.by.Name, p.build, p.target}
	i.mu.Unlock()
	raw, err := json.Marshal(row)
	if err != nil {
		return err
	}
	res, err := i.deps.Store.DB.Exec(`INSERT INTO settings(key,value) SELECT CAST(? AS TEXT),CAST(? AS TEXT) WHERE EXISTS (SELECT 1 FROM servers WHERE id=?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, PendingKey(id), string(raw), id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return errServerGone
	}
	return nil
}

var errServerGone = errors.New("the server is no longer managed")

// syncPending makes the row what memory says after a write that failed or a drop; pendMu held.
func (i *Instance) syncPending() {
	i.mu.Lock()
	p := i.pending
	if p != nil && p.auto {
		p = nil
	}
	i.pendDirty = false
	i.mu.Unlock()
	err := i.writePending(p)
	if errors.Is(err, errServerGone) {
		err = nil
	}
	if err != nil {
		i.mu.Lock()
		i.pendDirty = true
		i.mu.Unlock()
	}
	i.notePending(err)
}

// notePending writes why the waiting action waits for the database to the program log, once until it works again.
func (i *Instance) notePending(err error) {
	i.mu.Lock()
	said := i.pendNoted
	i.pendNoted = err != nil
	i.mu.Unlock()
	if err != nil && !said {
		i.programLog("the when-empty action could not be checked or stored, trying again: %v", err)
	}
}

// SetPending queues a restart or update for when the server is empty.
func (i *Instance) SetPending(kind string) error { return i.SetPendingBy(Queuer{}, kind) }

// SetPendingBy is SetPending for an account. It is stored first: after an error nothing is queued, and what waited
// before still waits. The next poll (or Recheck) starts it.
func (i *Instance) SetPendingBy(by Queuer, kind string) error {
	i.pendMu.Lock()
	defer i.pendMu.Unlock()
	i.mu.Lock()
	var err error
	switch {
	case i.pendClosed || i.stopped: // being replaced or removed
		err = ErrBusy
	case i.driver.Kind() == runtime.KindNone:
		err = ErrRuntimeUnavailable
	case kind == "update" && len(strings.Fields(i.cfg.UpdateCommand)) == 0:
		err = ErrNoUpdateCommand
	}
	p := &Queued{PendingAction: PendingAction{Kind: kind, When: "empty", Since: time.Now().UTC().Truncate(time.Second)},
		by: by, build: i.banner.Build, target: targetOf(i.cfg, kind)}
	i.mu.Unlock()
	if err != nil {
		return err
	}
	if err := i.writePending(p); err != nil {
		if errors.Is(err, errServerGone) {
			return ErrBusy
		}
		i.mu.Lock()
		i.pendDirty = true // the row may be there although the answer was lost
		i.mu.Unlock()
		return err
	}
	i.mu.Lock()
	i.pending, i.pendDirty = p, false
	i.mu.Unlock()
	i.logPanelBy(by.Name, "queued "+kind+" when empty")
	i.notify()
	return nil
}

// CancelPending clears a queued action.
func (i *Instance) CancelPending() error {
	_, err := i.CancelPendingBy(Queuer{})
	return err
}

// CancelPendingBy is CancelPending for an account. After an error the action still waits (it cannot start without the
// database either), or with ErrBusy: it has begun, or something else waits now. A cancel wins over a start that is
// still being checked. cancelled is false when nothing waited (any more).
func (i *Instance) CancelPendingBy(by Queuer) (cancelled bool, err error) {
	i.mu.Lock()
	p := i.pending
	if p == nil {
		defer i.mu.Unlock()
		if i.pendRunning {
			return false, ErrBusy
		}
		return false, nil
	}
	p.cancelling = true
	i.mu.Unlock()

	i.pendMu.Lock()
	defer i.pendMu.Unlock()
	i.mu.Lock()
	gone := i.pending == nil && !p.started // cancelled by somebody else, or dropped
	if !gone && (i.pending != p || i.pendClosed) {
		err = ErrBusy
	}
	i.mu.Unlock()
	if gone {
		return false, nil
	}
	if err == nil && !p.auto {
		if err = i.writePending(nil); err != nil {
			i.mu.Lock()
			i.pendDirty = true
			i.mu.Unlock()
		}
	}
	i.mu.Lock()
	p.cancelling = false
	had := err == nil && i.pending == p
	if had {
		i.pending = nil
	}
	i.mu.Unlock()
	if had {
		i.logPanelBy(by.Name, "pending action cancelled")
	}
	i.notify()
	return had, err
}

// dropPending removes the waiting action because its reason is gone; i.mu held. In memory it is gone at once, the row
// follows (syncPending). The returned func writes the logs and is called without i.mu.
func (i *Instance) dropPending(why string) (tell func()) {
	p := i.pending
	i.pending = nil
	if !p.auto {
		i.pendDirty = true
	}
	return func() {
		i.logPanel("pending action cancelled: " + why)
		i.auditPending(p, "cancelled: "+why)
	}
}

// auditPending writes what became of a queued action to the audit log, under the account that queued it. In a
// goroutine: the audit log waits for the database.
func (i *Instance) auditPending(p *Queued, detail string) {
	if i.deps.Audit == nil || p.auto {
		return
	}
	e := audit.Entry{TS: time.Now(), ActorID: p.by.ID, Actor: p.by.Name, Action: audit.Runtime, ServerID: i.Config().ID,
		Target: p.Kind + "_when_empty", Detail: detail}
	i.spawn(func(context.Context) { i.deps.Audit.Add(e) })
}

// goneReason says why the waiting action must not run any more ("" = it still may); i.mu held.
func (i *Instance) goneReason() string {
	p := i.pending
	switch {
	case i.driver.Kind() == runtime.KindNone:
		return "the server has no service control any more"
	case p.Kind == "update" && len(strings.Fields(i.cfg.UpdateCommand)) == 0:
		return "the server has no update command any more"
	case p.auto:
		return ""
	case p.target != targetOf(i.cfg, p.Kind):
		return "the address, the service or the update command was changed"
	case p.Kind == "update" && p.build > 0 && i.banner.Build > p.build:
		return "the server was updated meanwhile"
	}
	return ""
}

// provenEmpty: the game answered with a player list and had no player twice in a row (a single odd answer must not
// trigger a restart), and nothing else is under way; i.mu held.
func (i *Instance) provenEmpty() bool {
	return !i.busy && i.state == rcon.StateOnline && i.players != nil && len(i.players) == 0 && i.emptyPolls >= 2
}

// checkPending queues the automatic update when due, drops an action whose reason is gone and starts a pending one
// once the server reports zero players. It never waits for the database.
func (i *Instance) checkPending() {
	i.mu.Lock()
	if i.pending == nil && i.cfg.AutoUpdateWhenEmpty && i.driver.Kind() != runtime.KindNone &&
		len(strings.Fields(i.cfg.UpdateCommand)) > 0 && i.banner.Build > 0 && i.deps.LatestBuild != nil {
		// one automatic attempt per target build: after a failure or a
		// cancel it waits for a newer build instead of looping
		if l := i.deps.LatestBuild(); l > i.banner.Build && l > i.autoTried {
			i.autoTried = l
			i.pending = &Queued{PendingAction: PendingAction{Kind: "update", When: "empty", Since: time.Now().UTC().Truncate(time.Second)}, auto: true}
		}
	}
	if p := i.pending; p != nil && !p.auto && p.Kind == "update" && p.build == 0 && i.banner.Build > 0 {
		p.build, i.pendDirty = i.banner.Build, true // queued while the game was offline: the first build it shows
	}
	if i.pending != nil {
		if why := i.goneReason(); why != "" {
			defer i.dropPending(why)() // the logs, after the unlock below
		}
	}
	defer i.mu.Unlock()
	if i.pendDirty && !i.pendSyncing && !i.pendClosed {
		i.pendSyncing = i.spawnLocked(func(context.Context) {
			i.pendMu.Lock()
			defer i.pendMu.Unlock()
			i.mu.Lock()
			closed := i.pendClosed
			i.pendSyncing = false
			i.mu.Unlock()
			if !closed {
				i.syncPending()
			}
		})
	}
	p := i.pending
	if p == nil || p.cancelling || i.pendClaiming || !i.provenEmpty() {
		return
	}
	if p.auto {
		i.startPending(p)
		return
	}
	i.pendClaiming = i.spawnLocked(func(ctx context.Context) { i.claimPending(ctx, p) })
}

// startPending takes the action out of the queue and runs it; i.mu held.
func (i *Instance) startPending(p *Queued) {
	i.pending, i.busy, i.busyKind = nil, true, p.Kind
	p.started, i.pendRunning = true, true
	d, cmdline := i.driver, i.cfg.UpdateCommand
	i.spawnLocked(func(ctx context.Context) { i.runPending(ctx, p, d, cmdline) })
}

// claimPending starts an action that a person queued. Its row goes first, and only then the action begins: a commander
// that is restarted in the middle never runs it a second time. While the database does not answer the action waits.
func (i *Instance) claimPending(ctx context.Context, p *Queued) {
	i.pendMu.Lock()
	defer i.pendMu.Unlock()
	defer func() {
		i.mu.Lock()
		i.pendClaiming = false
		i.mu.Unlock()
	}()
	i.mu.Lock()
	mine := i.pending == p && !i.pendClosed && !p.cancelling
	i.mu.Unlock()
	if !mine {
		return // cancelled, replaced or handed over
	}
	if i.deps.MayRun != nil {
		ok, err := i.deps.MayRun(i.Config().ID, p.Kind, p.by.ID)
		if err != nil { // not known is neither yes nor no
			i.notePending(err)
			return
		}
		if !ok {
			i.mu.Lock()
			tell := func() {}
			if i.pending == p {
				tell = i.dropPending("the account that queued it may not do this any more")
			}
			i.mu.Unlock()
			tell()
			i.syncPending()
			i.notify()
			return
		}
	}
	if err := i.writePending(nil); err != nil {
		i.mu.Lock()
		i.pendDirty = true // the row may be gone although the answer was lost
		i.mu.Unlock()
		i.notePending(err)
		return
	}
	i.notePending(nil)
	i.mu.Lock()
	if i.pending != p || p.cancelling { // the server was stopped meanwhile, or a cancel waits for pendMu
		i.mu.Unlock()
		return
	}
	// the database took its time: a player may have joined, or the commander is being stopped
	if ctx.Err() != nil || i.stopped || !i.provenEmpty() || i.goneReason() != "" {
		i.mu.Unlock()
		i.syncPending() // it goes on waiting
		return
	}
	i.startPending(p)
	i.mu.Unlock()
	i.auditPending(p, "started: the server was empty")
}
