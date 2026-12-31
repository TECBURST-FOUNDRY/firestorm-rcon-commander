// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Package history stores player sessions (who was on which server, from where,
// when) and the per-server daily moderation log, both in SQLite.
package history

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/gamelog"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/privacy"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/textsafe"
)

// Session is one visit of a player, as the API shows it.
type Session struct {
	ID       int64      `json:"id"` // the row id: what a ban from history names (sessionId)
	ServerID string     `json:"serverId"`
	PlayerID string     `json:"playerId"`
	Name     string     `json:"name"`
	Team     string     `json:"team"`
	IP       string     `json:"ip"`
	HWID     string     `json:"hwid"`
	UUID     string     `json:"uuid"`
	SteamID  string     `json:"steamId"`
	JoinedAt time.Time  `json:"joinedAt"`
	LeftAt   *time.Time `json:"leftAt"`
	// Keys are the opaque keys of the identifiers, sent instead of the
	// values to principals without players.view_identifiers.
	Keys *privacy.Keys `json:"keys,omitempty"`
}

// IDs are the identifiers that tell one person from another.
type IDs struct{ HWID, UUID, SteamID string }

// IDs returns the identifiers of the session.
func (s Session) IDs() IDs { return IDs{HWID: s.HWID, UUID: s.UUID, SteamID: s.SteamID} }

// Same compares the identifiers both sides have; known: there is one. The UUID decides only when there is neither a
// hardware id nor a SteamID to compare: those belong to the computer and the account, the UUID is the weakest of the
// three. A new one beside the same hardware id must not take a player's SteamID away, and with it the ban on that.
func (a IDs) Same(b IDs) (same, known bool) {
	for _, v := range [][2]string{{a.HWID, b.HWID}, {a.SteamID, b.SteamID}} {
		if v[0] == "" || v[1] == "" {
			continue
		}
		if !strings.EqualFold(v[0], v[1]) {
			return false, true
		}
		same, known = true, true
	}
	if known || a.UUID == "" || b.UUID == "" {
		return same, known
	}
	return strings.EqualFold(a.UUID, b.UUID), true
}

// MayBe says whether a session with the identifiers a, found by name and address, can be the one of a player of whom
// the log said b: as soon as it said something, one of them has to agree. "Nothing in common" is not enough to lend
// her the identifiers of the session or to write into it.
func (a IDs) MayBe(b IDs) bool {
	same, _ := a.Same(b)
	return same || a == IDs{} || b == IDs{}
}

// clean is the identifiers as they are stored (ct).
func (a IDs) clean() IDs { return IDs{HWID: ct(a.HWID), UUID: ct(a.UUID), SteamID: ct(a.SteamID)} }

// Or is a, with what a lacks from b.
func (a IDs) Or(b IDs) IDs {
	return IDs{HWID: cmp.Or(a.HWID, b.HWID), UUID: cmp.Or(a.UUID, b.UUID), SteamID: cmp.Or(a.SteamID, b.SteamID)}
}

// Contradicts says that the two belong to different people: they differ in an identifier both have.
func (a IDs) Contradicts(b IDs) bool {
	same, known := a.Same(b)
	return known && !same
}

// Redacted replaces the identifier values with their opaque keys.
func (s Session) Redacted(k *privacy.Keyer) Session {
	s.Keys = k.KeysOf(s.IP, s.HWID, s.UUID, s.SteamID)
	s.IP, s.HWID, s.UUID, s.SteamID = "", "", "", ""
	return s
}

// LogEntry is one moderation log line; Actor is the user whose action it
// records ("" for lines from the game).
type LogEntry struct {
	ServerID string
	TS       time.Time
	Kind     string
	Text     string
	Actor    string
}

// Recorder tracks sessions and batches the moderation log.
type Recorder struct {
	db *store.Store

	mu   sync.Mutex
	open map[string]int64 // serverID/playerID -> open session row
	// openedAt is when a session of open began, for those that began while this program runs (CloseAbsent)
	openedAt map[string]time.Time
	// unsure are the open sessions that went on after the last time without the log because the player list has the same
	// name and address (CloseAbsent), until an identifier in the log says whether it is her (confirm)
	unsure map[string]unsure
	// fence is, per server, the moment its log was connected again: until the next CloseAbsent has looked at the
	// player list, what the log says about a number (identifiers, a new name) is not written into a session opened
	// before that moment, as the number may belong to somebody else by now. It has a lock of its own: mu is held
	// during statements, and Fence is called by the goroutine that reads the game's log and enforces the bans, which
	// never waits for the database.
	fenceMu sync.Mutex
	fence   map[string]time.Time
	// waiting is, per server, how many queued items are not written yet (Settled); fenceMu guards it too
	waiting map[string]int
	// listed is, per server, when the newest player list CloseAbsent has looked at was asked for: it lifts the fences
	// before it, also for events that were queued behind one. mu guards it.
	listed map[string]time.Time
	// gapEnd is, per server, the newest fence CloseAbsent has seen: it stays when the fence is gone, for a second try
	// after the database did not answer. mu guards it.
	gapEnd map[string]time.Time

	logCh chan LogEntry
	done  chan struct{}
	wg    sync.WaitGroup

	// trackCh holds the player events TrackAsync queued; one goroutine writes them in order
	trackCh chan trackItem
	// droppedTrack counts the events dropped because the queue was full or given up at shutdown; logged once, when the
	// database works again (or at shutdown), with the count
	droppedTrack atomic.Int64
	// droppedLog counts the moderation log lines dropped because the queue was full
	droppedLog atomic.Int64
}

// unsure is what an unsure session needs if it was somebody else's: its end, and the name it had before the log gave a
// new one (renamed, "": it did not).
type unsure struct {
	leftAt        time.Time
	name, renamed string
}

type trackItem struct {
	serverID string
	ev       gamelog.Event
	now      time.Time
	// fence is the fence of the server when the event was queued (zero: none): an event from before a reconnect is
	// about the person who had the number then, however late it is written
	fence time.Time
	// absent, when set, ends the open sessions of serverID whose player id is not in it (CloseAbsent): it runs in
	// order with the joins and leaves
	absent map[string]Who
	// leftAt is when the sessions closed by absent ended (zero: now)
	leftAt time.Time
	// sync is closed by the worker when it reaches the item (Wait)
	sync chan struct{}
}

const trackQueue = 4096

// searchTimeout is the limit of one search of the sessions (all of its statements): a big history is slow to scan,
// and the 10 seconds every other statement gets on PostgreSQL are too short for it. A variable for tests.
var searchTimeout = 30 * time.Second

// The timings of the writer of player events (variables: tests make them short).
var (
	// trackRetryFirst is the wait before the first new try of an event the database did not take because it did not
	// answer; it doubles up to trackRetryMax.
	trackRetryFirst = 500 * time.Millisecond
	trackRetryMax   = 10 * time.Second
	// closeLimit is the total time Close spends writing what is still queued; the rest is dropped and counted.
	closeLimit = 10 * time.Second
)

// New loads open sessions and starts the log writer.
func New(db *store.Store) (*Recorder, error) {
	r := &Recorder{db: db, open: map[string]int64{}, openedAt: map[string]time.Time{}, unsure: map[string]unsure{}, fence: map[string]time.Time{}, waiting: map[string]int{}, listed: map[string]time.Time{}, gapEnd: map[string]time.Time{}, logCh: make(chan LogEntry, 4096), done: make(chan struct{}),
		trackCh: make(chan trackItem, trackQueue)}
	rows, err := db.DB.Query(`SELECT id, server_id, player_id FROM player_sessions WHERE left_at IS NULL ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var sid, pid string
		if err := rows.Scan(&id, &sid, &pid); err != nil {
			return nil, err
		}
		r.open[sid+"/"+pid] = id
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	r.wg.Add(2)
	go r.writer()
	go r.tracker()
	return r, nil
}

// Close flushes the log and stops the writers. What is still queued is written for closeLimit at most (the rest is
// dropped, counted and logged); a database that makes even one statement take longer does not hold the program for
// more than a short time beyond that.
func (r *Recorder) Close() {
	close(r.done)
	ended := make(chan struct{})
	go func() { r.wg.Wait(); close(ended) }()
	select {
	case <-ended:
	case <-time.After(closeLimit + closeGrace):
		log.Printf("history: the database does not answer; what is queued is dropped and the program stops without it")
	}
}

// closeGrace is how long past closeLimit Close waits for a statement that is under way.
const closeGrace = 2 * time.Second

// tracker writes the queued player events in order. A database that hangs or is away holds up only this goroutine
// (the log reader of every server has long since checked the player against the bans, instance.trackPlayer): it
// keeps the event it is at and tries again until the database answers, while the queue behind it stays bounded
// (TrackAsync drops, counts, and the count is logged once when the database is back).
func (r *Recorder) tracker() {
	defer r.wg.Done()
	report := func() {
		if n := r.droppedTrack.Swap(0); n > 0 {
			log.Printf("history: %d player event(s) dropped while the database was away or too slow (the queue holds %d)", n, trackQueue)
		}
	}
	// do writes one item; waiting is true while the database is away and the first try failed. It gives up on
	// shutdown (the drain below has its own limit) and counts what it gives up.
	do := func(it trackItem, drain bool) {
		if it.sync != nil {
			close(it.sync)
			return
		}
		defer r.finished(it.serverID)
		wait := trackRetryFirst
		for {
			err := r.apply(it)
			if err == nil || !store.Unavailable(err) {
				return
			}
			if drain { // shutdown: one try, then the event is given up
				r.droppedTrack.Add(1)
				return
			}
			select {
			case <-r.done:
				r.droppedTrack.Add(1)
				return
			case <-time.After(wait):
			}
			if wait *= 2; wait > trackRetryMax {
				wait = trackRetryMax
			}
		}
	}
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	for {
		select {
		case it := <-r.trackCh:
			do(it, false)
			report() // after a wait: the loss of the time the database was away, once
		case <-t.C:
			report()
		case <-r.done:
			deadline := time.Now().Add(closeLimit)
			for {
				select {
				case it := <-r.trackCh:
					if time.Now().After(deadline) {
						if it.sync != nil {
							close(it.sync)
						} else {
							r.droppedTrack.Add(1)
						}
						continue
					}
					do(it, true)
				default:
					report()
					return
				}
			}
		}
	}
}

// apply writes one queued item. A database that does not answer is returned (the item is tried again); any other
// failure is logged where it happens and the item is done.
func (r *Recorder) apply(it trackItem) error {
	if it.absent != nil {
		return r.closeAbsent(it.serverID, it.absent, it.now, it.leftAt)
	}
	return r.track(it.serverID, it.ev, it.now, it.fence)
}

// TrackAsync queues Track and never waits: the caller is the log reader of a server, which must go on checking
// players against the bans whatever the database does. The queue is bounded; an event that does not fit is dropped
// and counted (logged once per interval).
func (r *Recorder) TrackAsync(serverID string, ev gamelog.Event, now time.Time) {
	if !r.enqueue(trackItem{serverID: serverID, ev: ev, now: now}) {
		r.droppedTrack.Add(1)
	}
}

// enqueue puts an item into the queue of player events unless it is full; it never waits for the database.
func (r *Recorder) enqueue(it trackItem) bool {
	r.fenceMu.Lock()
	defer r.fenceMu.Unlock()
	it.fence = r.fence[it.serverID]
	select {
	case r.trackCh <- it:
		r.waiting[it.serverID]++ // the tracker takes it back under the same lock, so never before this
		return true
	default:
		return false
	}
}

// finished takes a written (or given up) item of a server off the count of waiting ones.
func (r *Recorder) finished(serverID string) {
	r.fenceMu.Lock()
	defer r.fenceMu.Unlock()
	if r.waiting[serverID]--; r.waiting[serverID] <= 0 {
		delete(r.waiting, serverID)
	}
}

// Settled says whether every event of a server that was queued so far is written: only then does "no session" or "no
// hardware id" in the history mean that there is none. It never waits for the database.
func (r *Recorder) Settled(serverID string) bool {
	r.fenceMu.Lock()
	defer r.fenceMu.Unlock()
	return r.waiting[serverID] == 0
}

// Wait returns once every event queued before the call is written (tests; a database that hangs makes it wait).
func (r *Recorder) Wait() {
	it := trackItem{sync: make(chan struct{})}
	select {
	case r.trackCh <- it:
		<-it.sync
	case <-r.done:
	}
}

func (r *Recorder) writer() {
	defer r.wg.Done()
	t := time.NewTicker(500 * time.Millisecond)
	defer t.Stop()
	var batch []LogEntry
	flush := func() {
		if len(batch) == 0 {
			return
		}
		r.writeBatch(batch)
		batch = batch[:0]
	}
	for {
		select {
		case e := <-r.logCh:
			batch = append(batch, e)
			if len(batch) >= 200 {
				flush()
			}
		case <-t.C:
			flush()
			r.reportDroppedLog()
		case <-r.done:
			for {
				select {
				case e := <-r.logCh:
					batch = append(batch, e)
				default:
					flush()
					r.reportDroppedLog()
					return
				}
			}
		}
	}
}

// writeBatch stores log lines in one transaction. The log is a record, not a gate: when the database does not
// answer the batch is dropped and the loss is logged once per batch. When the database refuses the batch for
// another reason, the lines are written one by one and only the refused ones are lost: one bad line must not take
// the others of all servers with it.
func (r *Recorder) writeBatch(b []LogEntry) {
	err := r.storeBatch(b)
	if err == nil {
		return
	}
	if store.Unavailable(err) {
		log.Printf("history: %d moderation log line(s) lost: %v", len(b), err)
		return
	}
	lost := 0
	var first error
	for i, e := range b {
		if err := r.storeBatch([]LogEntry{e}); err != nil {
			if first == nil {
				first = err
			}
			if store.Unavailable(err) { // the database went away meanwhile: the rest cannot be written either
				lost += len(b) - i
				break
			}
			lost++
		}
	}
	if lost > 0 {
		log.Printf("history: %d of %d moderation log line(s) lost (first error: %v)", lost, len(b), first)
	}
}

func (r *Recorder) storeBatch(b []LogEntry) error {
	tx, err := r.db.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	st, err := tx.Prepare(`INSERT INTO modlog(server_id,day,ts,kind,text,actor) VALUES(?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer st.Close()
	for _, e := range b {
		if _, err := st.Exec(store.CleanText(e.ServerID), e.TS.UTC().Format("2006-01-02"), store.Time(e.TS), store.CleanText(e.Kind), store.CleanText(e.Text), store.CleanText(textsafe.Cut(e.Actor, 200))); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Log queues a line for the daily moderation log; lines of kinds that do not
// belong in it are dropped. It never blocks. The text is cut to MaxLogText and loses addresses, hardware ids,
// UUIDs and SteamIDs before it is queued: the table is not a place for identifiers (the history of sessions is).
// With at most 4096 queued lines of MaxLogText bytes the queue holds a few MB at most.
func (r *Recorder) Log(serverID string, ts time.Time, kind, text, actor string) {
	if !gamelog.Persisted(kind) {
		return
	}
	text = privacy.RedactText(textsafe.Cut(text, MaxLogText))
	select {
	case r.logCh <- LogEntry{serverID, ts, kind, text, actor}:
	default:
		r.droppedLog.Add(1) // reported by the writer with the count
	}
}

// reportDroppedLog logs how many moderation log lines were dropped because the queue was full since the last report.
func (r *Recorder) reportDroppedLog() {
	if n := r.droppedLog.Swap(0); n > 0 {
		log.Printf("history: %d moderation log line(s) dropped: the queue was full (%d lines)", n, cap(r.logCh))
	}
}

// DayLog returns the moderation log of one day (UTC), oldest first. It is
// consistent only after Close or a flush interval.
func (r *Recorder) DayLog(serverID string, day time.Time) ([]LogEntry, error) {
	rows, err := r.db.DB.Query(`SELECT ts, kind, text, actor FROM modlog WHERE server_id=? AND day=? ORDER BY id`, serverID, day.UTC().Format("2006-01-02"))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LogEntry
	for rows.Next() {
		var ts string
		e := LogEntry{ServerID: serverID}
		if err := rows.Scan(&ts, &e.Kind, &e.Text, &e.Actor); err != nil {
			return nil, err
		}
		e.TS = store.ParseTime(ts)
		out = append(out, e)
	}
	return out, rows.Err()
}

// Track follows Enter/HWID/Exit/ChangeName events of one server and writes them now (the live path is TrackAsync).
func (r *Recorder) Track(serverID string, ev gamelog.Event, now time.Time) {
	r.fenceMu.Lock()
	fence := r.fence[serverID]
	r.fenceMu.Unlock()
	if err := r.track(serverID, ev, now, fence); err != nil {
		log.Printf("history: a player event was not recorded: %v", err)
	}
}

// forget takes a session that has ended off the open ones; r.mu is held.
func (r *Recorder) forget(key string) {
	delete(r.open, key)
	delete(r.openedAt, key)
	delete(r.unsure, key)
}

// track writes one event. It returns only an error that says the database did not answer: what it was doing is not
// marked as done then (the open session stays open in memory), so that writing the same event again does the rest.
// Any other failure is logged and the event is done. fence is the fence of the server when the event happened.
func (r *Recorder) track(serverID string, ev gamelog.Event, now, fence time.Time) error {
	key := serverID + "/" + ev.PlayerID
	r.mu.Lock()
	defer r.mu.Unlock()
	switch ev.Kind {
	case gamelog.KindEnter:
		if old, ok := r.open[key]; ok { // ID reused without an Exit line
			if err := r.exec("close the session of a reused player id", `UPDATE player_sessions SET left_at=? WHERE id=?`, store.Time(now), old); err != nil && store.Unavailable(err) {
				return err
			}
			r.forget(key)
		}
		id, err := r.openSession(serverID, ev, now)
		switch {
		case err == nil:
			r.open[key], r.openedAt[key] = id, now
		case store.Unavailable(err):
			return err
		default:
			log.Printf("history: a player join was not recorded: %v", err)
		}
	case gamelog.KindHWID:
		if id, ok := r.open[key]; ok && !r.fenced(serverID, key, fence) {
			if replaced, err := r.confirm(serverID, ev, id, now); replaced || err != nil {
				return err
			}
			return r.storeIDs(id, IDs{HWID: ev.HWID, UUID: ev.UUID, SteamID: ev.SteamID}.clean())
		}
	case gamelog.KindExit:
		if id, ok := r.open[key]; ok {
			if err := r.exec("close a player session", `UPDATE player_sessions SET left_at=? WHERE id=?`, store.Time(now), id); err != nil && store.Unavailable(err) {
				return err
			}
			r.forget(key)
		}
	case gamelog.KindChangeName:
		if id, ok := r.open[key]; ok && !r.fenced(serverID, key, fence) {
			if u, ok := r.unsure[key]; ok {
				if u.renamed == "" {
					if err := r.db.DB.QueryRow(`SELECT name FROM player_sessions WHERE id=?`, id).Scan(&u.name); err != nil {
						if store.Unavailable(err) {
							return err
						}
						log.Printf("history: a name change was not recorded: %v", err)
						return nil
					}
				}
				u.renamed = ct(ev.Name)
				r.unsure[key] = u
			}
			if err := r.exec("store a name change", `UPDATE player_sessions SET name=? WHERE id=?`, ct(ev.Name), id); err != nil && store.Unavailable(err) {
				return err
			}
		}
	}
	return nil
}

// storeIDs writes the identifiers there are into a session; the error is only that the database did not answer.
func (r *Recorder) storeIDs(id int64, v IDs) error {
	if err := r.exec("store the identifiers of a player", `UPDATE player_sessions SET hwid=CASE WHEN ?<>'' THEN ? ELSE hwid END, uuid=CASE WHEN ?<>'' THEN ? ELSE uuid END, steam_id=CASE WHEN ?<>'' THEN ? ELSE steam_id END WHERE id=?`,
		v.HWID, v.HWID, v.UUID, v.UUID, v.SteamID, v.SteamID, id); err != nil && store.Unavailable(err) {
		return err
	}
	return nil
}

// confirm decides an unsure session when the log gives identifiers. If none of them agrees with those stored, the session
// ends as it is and the player gets one of her own (replaced): so no row mixes two people, and none loses anything. Only a
// name that was written into it since goes back, and only if the identifiers prove that it is somebody else's. The error
// is only that the database did not answer. r.mu is held.
func (r *Recorder) confirm(serverID string, ev gamelog.Event, id int64, now time.Time) (replaced bool, err error) {
	key := serverID + "/" + ev.PlayerID
	line := IDs{HWID: ev.HWID, UUID: ev.UUID, SteamID: ev.SteamID}.clean()
	u, ok := r.unsure[key]
	if !ok || line == (IDs{}) {
		return false, nil
	}
	who := Who{IDs: line}
	var stored IDs
	err = r.db.DB.QueryRow(`SELECT name, ip, hwid, uuid, steam_id FROM player_sessions WHERE id=?`, id).Scan(&who.Name, &who.IP, &stored.HWID, &stored.UUID, &stored.SteamID)
	if err == nil && stored.MayBe(line) {
		delete(r.unsure, key)
		return false, nil
	}
	if err == nil && u.renamed != "" {
		who.Name = u.renamed // not from the row: an earlier try may have given it its name back
		if stored.Contradicts(line) {
			_, err = r.db.DB.Exec(`UPDATE player_sessions SET name=? WHERE id=?`, u.name, id)
		}
	}
	if err == nil {
		err = r.replaceSession(serverID, ev.PlayerID, id, who, now, u.leftAt)
	}
	if err != nil {
		if store.Unavailable(err) {
			return false, err
		}
		log.Printf("history: could not tell whose session it is after a time without the log: %v", err)
		r.forget(key) // rather a visit without identifiers than two people in one
	}
	return true, nil
}

// openSession stores a join and returns its row. An earlier try may have been stored with its answer lost: then the
// row of this very join is there and is taken instead of a second one, which nobody would ever close. Only the tracker
// writes joins, so the two statements need no transaction, which would keep other writers of SQLite out while it waits.
func (r *Recorder) openSession(serverID string, ev gamelog.Event, now time.Time) (int64, error) {
	var id int64
	err := r.db.DB.QueryRow(`SELECT id FROM player_sessions WHERE server_id=? AND player_id=? AND left_at IS NULL AND joined_at=? AND name=? AND ip=? ORDER BY id DESC LIMIT 1`,
		serverID, ct(ev.PlayerID), store.Time(now), ct(ev.Name), ct(ev.IP)).Scan(&id)
	if !errors.Is(err, sql.ErrNoRows) {
		return id, err
	}
	return store.InsertID(r.db.DB, `INSERT INTO player_sessions(server_id,player_id,name,team,ip,hwid,uuid,steam_id,joined_at) VALUES(?,?,?,?,?,?,?,?,?)`,
		serverID, ct(ev.PlayerID), ct(ev.Name), ct(ev.Team), ct(ev.IP), ct(ev.HWID), ct(ev.UUID), ct(ev.SteamID), store.Time(now))
}

// Fence says that the log of a server was connected again at at: until CloseAbsent has seen the player list, the
// identifiers and the names the log gives for a number are not written into a session opened before at. The live
// identity and the ban check do not depend on it.
func (r *Recorder) Fence(serverID string, at time.Time) {
	r.fenceMu.Lock()
	r.fence[serverID] = at
	r.fenceMu.Unlock()
}

// fenced says whether an event that was queued behind fence f must not go into the open session of key: the session
// began before the fence and no player list was looked at since; r.mu is held.
func (r *Recorder) fenced(serverID, key string, f time.Time) bool {
	return !f.IsZero() && !r.listed[serverID].After(f) && r.openedAt[key].Before(f) // a session loaded at start has no time: before
}

// ct is store.CleanText: a player's name or identifier may hold what PostgreSQL cannot store.
func ct(s string) string { return store.CleanText(s) }

// exec writes player history. History is a record of who played, not a gate: a write the database refused is logged
// and the next event carries on (the open sessions are kept in memory). A database that does not answer is not
// logged here (it would be one line for every try): the error goes to the caller, which waits and writes again.
func (r *Recorder) exec(what, q string, args ...any) error {
	_, err := r.db.DB.Exec(q, args...)
	if err != nil && !store.Unavailable(err) {
		log.Printf("history: could not %s: %v", what, err)
	}
	return err
}

const cols = `id,server_id,player_id,name,team,ip,hwid,uuid,steam_id,joined_at,left_at`

func scan(rows *sql.Rows) (Session, error) {
	var s Session
	var joined string
	var left sql.NullString
	if err := rows.Scan(&s.ID, &s.ServerID, &s.PlayerID, &s.Name, &s.Team, &s.IP, &s.HWID, &s.UUID, &s.SteamID, &joined, &left); err != nil {
		return s, err
	}
	s.JoinedAt = store.ParseTime(joined)
	if left.Valid {
		t := store.ParseTime(left.String)
		s.LeftAt = &t
	}
	return s, nil
}

// Page limits of the list endpoints.
const (
	DefaultLimit = 50
	MaxLimit     = 200
)

// Query selects one page of sessions.
type Query struct {
	// Server limits to one server ("" = all).
	Server string
	// Q is a case-insensitive substring of the name and, on servers listed in
	// Identifiers, of ip, hwid, uuid or steam id.
	Q             string
	Limit, Offset int
	// Allowed are the servers the caller may see; Identifiers the subset
	// where the caller may match q against identifier values. Unrestricted
	// lifts both (internal use, tests).
	Allowed, Identifiers []string
	Unrestricted         bool
}

// Search returns one page of the sessions of a server, newest first (ties by
// id), filtered by a substring of name, ip, hwid, uuid or steam id, and the
// number of all matches. It is unrestricted: callers with accounts use Find.
func (r *Recorder) Search(serverID, q string, limit, offset int) ([]Session, int, error) {
	return r.Find(context.Background(), Query{Server: serverID, Q: q, Limit: limit, Offset: offset, Unrestricted: true})
}

// SearchAll is Search across every server.
func (r *Recorder) SearchAll(q string, limit, offset int) ([]Session, int, error) {
	return r.Find(context.Background(), Query{Q: q, Limit: limit, Offset: offset, Unrestricted: true})
}

func jsonList(v []string) string {
	if v == nil {
		v = []string{}
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// Find runs a Query.
func (r *Recorder) Find(ctx context.Context, qy Query) ([]Session, int, error) {
	limit, offset := qy.Limit, qy.Offset
	if limit <= 0 {
		limit = DefaultLimit
	}
	if limit > MaxLimit {
		limit = MaxLimit
	}
	if offset < 0 {
		offset = 0
	}
	q := textsafe.NewNeedle(qy.Q)
	if !store.Storable(qy.Q) || !store.Storable(qy.Server) { // the raw text: ToLower would turn invalid bytes into valid ones
		return []Session{}, 0, nil // stored text is cleaned: nothing holds such a value, and the database is not asked
	}
	ctx, cancel := context.WithTimeout(ctx, searchTimeout)
	defer cancel()
	inList := `server_id IN (SELECT value FROM ` + r.db.JSONEach(`?`) + `)`
	if !isASCII(q.Text) {
		return r.findFolded(ctx, qy, q, limit, offset, inList)
	}
	hidden, err := r.hiddenMatches(ctx, qy, q, inList)
	if err != nil {
		return []Session{}, 0, err
	}
	like := "%" + likeEscaper.Replace(q.Text) + "%"
	where := ` FROM player_sessions WHERE (?=0 OR server_id=?) AND (?=1 OR ` + inList + `) AND (?='' OR
		CASE WHEN ?=1 OR ` + inList + ` THEN lower(name||' '||ip||' '||hwid||' '||uuid||' '||steam_id) LIKE ? ESCAPE '\'
		ELSE lower(name) LIKE ? ESCAPE '\' END`
	args := []any{qy.Server != "", qy.Server, qy.Unrestricted, jsonList(qy.Allowed), q.Text, qy.Unrestricted, jsonList(qy.Identifiers), like, like}
	if len(hidden) > 0 {
		where += ` OR id IN (SELECT CAST(value AS BIGINT) FROM ` + r.db.JSONEach(`?`) + `)`
		args = append(args, jsonList(hidden))
	}
	where += `)`
	out := []Session{}
	total := 0
	if err := r.db.DB.QueryRowContext(ctx, `SELECT COUNT(*)`+where, args...).Scan(&total); err != nil {
		return out, 0, err
	}
	rows, err := r.db.DB.QueryContext(ctx, `SELECT `+cols+where+` ORDER BY joined_at DESC, id DESC LIMIT ? OFFSET ?`, append(args, limit, offset)...)
	if err != nil {
		return out, total, err
	}
	defer rows.Close()
	for rows.Next() {
		s, err := scan(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, s)
	}
	return out, total, rows.Err()
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// hiddenMatches returns the ids of the sessions that hold an ASCII text only for the eye: characters that nobody sees
// stand between its letters, so that lower(name) LIKE misses them. The database picks the few rows that can be meant
// (something else than visible ASCII is in it, the letters come in this order, and LIKE does not find the text itself)
// and textsafe decides. Two letters outside ASCII become one of ASCII in small letters, the Turkish İ and the Kelvin
// sign, so "istanbul" and "İstanbul" find each other. In the identifiers a control character of ASCII is not looked for: the test costs as much as the
// rest of the search on texts of that length. This is a scan more for a search of ASCII text (numbers: docs/database.md).
func (r *Recorder) hiddenMatches(ctx context.Context, qy Query, q textsafe.Needle, inList string) ([]string, error) {
	if q.Text == "" {
		return nil, nil
	}
	var apart strings.Builder // %a%b%c%; the start of a long text is enough to pick rows
	for i := 0; i < len(q.Text) && i < 64; i++ {
		apart.WriteString("%" + likeEscaper.Replace(q.Text[i:i+1]))
	}
	apart.WriteString("%")
	rows, err := r.db.DB.QueryContext(ctx, `SELECT id, hay FROM (SELECT id, lower(CASE WHEN ?=1 OR `+inList+`
			THEN name||' '||ip||' '||hwid||' '||uuid||' '||steam_id ELSE name END) AS hay
			FROM player_sessions WHERE (?=0 OR server_id=?) AND (?=1 OR `+inList+`)
			AND (`+r.db.BeyondASCII(`name`)+` OR octet_length(ip||hwid||uuid||steam_id)<>length(ip||hwid||uuid||steam_id))) AS s
		WHERE replace(replace(hay, 'İ', 'i'), 'K', 'k') LIKE ? ESCAPE '\' AND hay NOT LIKE ? ESCAPE '\'`,
		qy.Unrestricted, jsonList(qy.Identifiers), qy.Server != "", qy.Server, qy.Unrestricted, jsonList(qy.Allowed),
		apart.String(), "%"+likeEscaper.Replace(q.Text)+"%")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id int64
		var hay string
		if err := rows.Scan(&id, &hay); err != nil {
			return nil, err
		}
		if q.In(hay) {
			ids = append(ids, strconv.FormatInt(id, 10))
		}
	}
	return ids, rows.Err()
}

// findFolded is Find for a query with a letter outside ASCII. The databases fold only ASCII in lower() (SQLite on
// its own, PostgreSQL with the C collation the tables use), so a name like "Иван" or "Ärger" cannot be found with
// lower(name) LIKE, whatever is stored. A row that holds only ASCII cannot match, and the database leaves those out
// itself (more bytes than characters: the same on both databases). The others are read in the order of the list and
// compared in Go with the same folding for query and text (textsafe.Needle); the page is cut there. No schema change,
// and rows stored before this change are found too (TestFoldedSearchSpeed).
func (r *Recorder) findFolded(ctx context.Context, qy Query, q textsafe.Needle, limit, offset int, inList string) ([]Session, int, error) {
	idents := map[string]bool{}
	for _, s := range qy.Identifiers {
		idents[s] = true
	}
	rows, err := r.db.DB.QueryContext(ctx, `SELECT `+cols+` FROM player_sessions WHERE (?=0 OR server_id=?) AND (?=1 OR `+inList+`)
		AND octet_length(name||ip||hwid||uuid||steam_id) <> length(name||ip||hwid||uuid||steam_id) ORDER BY joined_at DESC, id DESC`,
		qy.Server != "", qy.Server, qy.Unrestricted, jsonList(qy.Allowed))
	if err != nil {
		return []Session{}, 0, err
	}
	defer rows.Close()
	out := []Session{}
	total := 0
	for rows.Next() {
		s, err := scan(rows)
		if err != nil {
			return nil, 0, err
		}
		hay := s.Name
		if qy.Unrestricted || idents[s.ServerID] {
			hay += " " + s.IP + " " + s.HWID + " " + s.UUID + " " + s.SteamID
		}
		if !q.In(hay) {
			continue
		}
		if total >= offset && len(out) < limit {
			out = append(out, s)
		}
		total++
	}
	return out, total, rows.Err()
}

// ByID returns one session by its row id (found false: there is none; err: the database did not answer).
func (r *Recorder) ByID(id int64) (Session, bool, error) {
	return r.one(`SELECT `+cols+` FROM player_sessions WHERE id=?`, id)
}

// one reads at most one session.
func (r *Recorder) one(q string, args ...any) (Session, bool, error) {
	return r.oneCtx(context.Background(), q, args...)
}

func (r *Recorder) oneCtx(ctx context.Context, q string, args ...any) (Session, bool, error) {
	rows, err := r.db.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return Session{}, false, err
	}
	defer rows.Close()
	if rows.Next() {
		s, err := scan(rows)
		return s, err == nil, err
	}
	return Session{}, false, rows.Err()
}

var kindColumn = map[string]string{privacy.KindHWID: "hwid", privacy.KindUUID: "uuid", privacy.KindSteam: "steam_id", privacy.KindIP: "ip"}

// KeyHit is the value behind an opaque key and the servers whose sessions hold it.
type KeyHit struct {
	Value   string
	Servers []string
}

// ValuesOfKeys resolves opaque keys of one kind to values among the sessions
// of the given servers: one query, one HMAC per distinct value. Keys that
// match nothing are missing from the result.
func (r *Recorder) ValuesOfKeys(k *privacy.Keyer, kind string, keys []string, servers []string) (map[string]KeyHit, error) {
	out := map[string]KeyHit{}
	col, okc := kindColumn[kind]
	want := map[string]bool{}
	for _, key := range keys {
		if key != "" {
			want[key] = true
		}
	}
	if !okc || len(want) == 0 { // nothing to resolve: no scan of the kind's values
		return out, nil
	}
	rows, err := r.db.DB.Query(`SELECT `+col+`, server_id FROM player_sessions WHERE `+col+`<>'' AND server_id IN (SELECT value FROM `+r.db.JSONEach(`?`)+`) GROUP BY `+col+`, server_id`, jsonList(servers))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	computed := map[string]string{} // value -> key
	for rows.Next() {
		var v, sid string
		if err := rows.Scan(&v, &sid); err != nil {
			return nil, err
		}
		key, ok := computed[v]
		if !ok {
			key = k.Key(kind, v)
			computed[v] = key
		}
		if !want[key] {
			continue
		}
		hit := out[key]
		if hit.Value == "" {
			hit.Value = v
		}
		hit.Servers = append(hit.Servers, sid)
		out[key] = hit
	}
	return out, rows.Err()
}

// Latest returns the newest session of a player ID on a server. A database that does not answer reads as "none":
// for display and for rules where "none" is the careful answer; LatestErr tells the two apart.
func (r *Recorder) Latest(serverID, playerID string) (Session, bool) {
	s, ok, _ := r.LatestErr(serverID, playerID)
	return s, ok
}

// VisitAt returns the newest session of a player ID on a server that was open at a time (found false: there is none;
// err: the database did not answer, or ctx ended).
func (r *Recorder) VisitAt(ctx context.Context, serverID, playerID string, at time.Time) (Session, bool, error) {
	t := store.Time(at)
	return r.oneCtx(ctx, `SELECT `+cols+` FROM player_sessions WHERE server_id=? AND player_id=? AND joined_at<=? AND (left_at IS NULL OR left_at>=?) ORDER BY id DESC LIMIT 1`,
		serverID, playerID, t, t)
}

// LatestErr is Latest with the database error.
func (r *Recorder) LatestErr(serverID, playerID string) (Session, bool, error) {
	return r.LatestCtx(context.Background(), serverID, playerID)
}

// LatestCtx is LatestErr that ends with ctx.
func (r *Recorder) LatestCtx(ctx context.Context, serverID, playerID string) (Session, bool, error) {
	return r.oneCtx(ctx, `SELECT `+cols+` FROM player_sessions WHERE server_id=? AND player_id=? ORDER BY id DESC LIMIT 1`, serverID, playerID)
}

// Who is what is known of one player on the server: the name and the address in the player list, and the identifiers
// the log gave since the connection is up (not those read from the history).
type Who struct {
	Name, IP string
	IDs      IDs
}

// SameIP says whether two addresses are the same one (both given; a port after the address does not count).
func SameIP(a, b string) bool {
	host := func(s string) string {
		s = strings.TrimSpace(s)
		if ap, err := netip.ParseAddrPort(s); err == nil {
			return ap.Addr().String()
		}
		if ip, err := netip.ParseAddr(s); err == nil {
			return ip.String()
		}
		return s
	}
	a, b = host(a), host(b)
	return a != "" && a == b
}

// SamePerson says whether a stored session and what the player list shows now are the same person. The game hands a
// player number to somebody else after a restart, so the number alone proves nothing, and neither does the address
// alone: several people share one (a household, a carrier NAT). It is the same person only when the name and the
// address both match (as restoreIdentities decides); with an address missing on one side the name decides. The
// caller treats "no" as unsure and never lets the one person's row take the other's data.
func SamePerson(rowName, rowIP, name, ip string) bool {
	if !strings.EqualFold(strings.TrimSpace(textsafe.Clean(rowName)), strings.TrimSpace(textsafe.Clean(name))) {
		return false
	}
	if strings.TrimSpace(rowIP) != "" && strings.TrimSpace(ip) != "" {
		return SameIP(rowIP, ip)
	}
	return true
}

// CloseAbsent ends the open sessions of a server whose player ID is not in present (players that left while the
// panel could not see the log). A player who is in present but is not the person the open session belongs to
// (SamePerson, or none of the identifiers agrees, IDs.MayBe: the game restarted and gave her number to somebody else) gets the session
// closed and a new one opened with her own name, address and identifiers, so the history never lends one person's identifiers to another. A player without
// any data in present (name and address empty) is left alone. It goes through the queue of player events, in order
// with the joins and leaves, and never waits for the database. now is when the list was asked for: a player who
// joined after that cannot be in it and keeps the session. leftAt is the end a closed session gets (zero: now): the
// moment the panel last saw the server, not the moment it looked again, so that a visit is not made longer by the
// outage; it is never earlier than the session's own start. false means that the queue is full and nothing will be
// done: the caller calls again, with a new list if the server still has one (names may have changed meanwhile).
func (r *Recorder) CloseAbsent(serverID string, present map[string]Who, now, leftAt time.Time) bool {
	keep := make(map[string]Who, len(present))
	for k, v := range present {
		keep[k] = v
	}
	return r.enqueue(trackItem{serverID: serverID, absent: keep, now: now, leftAt: leftAt})
}

func (r *Recorder) closeAbsent(serverID string, present map[string]Who, now, leftAt time.Time) error {
	if leftAt.IsZero() || leftAt.After(now) {
		leftAt = now
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.fenceMu.Lock()
	f, ok := r.fence[serverID]
	if ok {
		r.gapEnd[serverID] = f
	}
	if ok && now.After(f) { // the list was asked for after the connection: it decides now
		delete(r.fence, serverID)
	}
	r.fenceMu.Unlock()
	if now.After(r.listed[serverID]) {
		r.listed[serverID] = now
	}
	prefix := serverID + "/"
	for key, id := range r.open {
		if !strings.HasPrefix(key, prefix) || r.openedAt[key].After(now) {
			continue
		}
		pid := strings.TrimPrefix(key, prefix)
		who, here := present[pid]
		// Did the log miss something since it began? Not if the join came over this connection. What was written into it
		// before the gap is its own, whatever was unsure then.
		at, seen := r.openedAt[key]
		gap := !seen || at.Before(r.gapEnd[serverID])
		if here && who.Name == "" && who.IP == "" {
			if gap {
				r.unsure[key] = unsure{leftAt: leftAt}
			}
			continue // nothing known about her: keep
		}
		if here {
			var rowName, rowIP string
			var stored IDs
			err := r.db.DB.QueryRow(`SELECT name, ip, hwid, uuid, steam_id FROM player_sessions WHERE id=?`, id).Scan(&rowName, &rowIP, &stored.HWID, &stored.UUID, &stored.SteamID)
			who.IDs = who.IDs.clean()
			switch {
			case err == nil && SamePerson(rowName, rowIP, who.Name, who.IP) && (!gap || stored.MayBe(who.IDs)):
				delete(r.unsure, key)
				if gap && who.IDs == (IDs{}) { // the log may still say that it is not her (confirm)
					r.unsure[key] = unsure{leftAt: leftAt}
				}
				if gap && who.IDs != (IDs{}) { // from lines before this list, which did not go into the session (Fence)
					if err := r.storeIDs(id, who.IDs); err != nil {
						return err
					}
				}
				if who.Name != "" && !strings.EqualFold(rowName, ct(who.Name)) { // renamed while away
					if err := r.exec("store a name change", `UPDATE player_sessions SET name=? WHERE id=?`, ct(who.Name), id); err != nil && store.Unavailable(err) {
						return err
					}
				}
				continue
			case err != nil && store.Unavailable(err):
				return err
			}
			// another person (or not to be told: then closing is the careful way); nothing else in the row changes
			if err := r.replaceSession(serverID, pid, id, who, now, leftAt); err != nil {
				if store.Unavailable(err) {
					return err
				}
				log.Printf("history: could not replace the session of a reused player id: %v", err)
				r.forget(key) // later events must not write into the other person's row
			}
			continue
		}
		if err := r.exec("close the session of an absent player", `UPDATE player_sessions SET left_at=CASE WHEN joined_at>? THEN joined_at ELSE ? END WHERE id=?`, store.Time(leftAt), store.Time(leftAt), id); err != nil && store.Unavailable(err) {
			return err // the session stays open in memory too: the next try ends it
		}
		r.forget(key)
	}
	return nil
}

// replaceSession closes a session and opens the one of the person who holds the number now, in one transaction; r.mu
// is held.
func (r *Recorder) replaceSession(serverID, pid string, old int64, who Who, now, leftAt time.Time) error {
	tx, err := r.db.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE player_sessions SET left_at=CASE WHEN joined_at>? THEN joined_at ELSE ? END WHERE id=? AND left_at IS NULL`, store.Time(leftAt), store.Time(leftAt), old)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		// The old row was closed already: an earlier try may have committed and lost its answer. Then this person's
		// row exists; opening another one would make two.
		var id int64
		var name, ip string
		err := tx.QueryRow(`SELECT id, name, ip FROM player_sessions WHERE server_id=? AND player_id=? AND left_at IS NULL ORDER BY id DESC LIMIT 1`, serverID, ct(pid)).Scan(&id, &name, &ip)
		if err == nil && SamePerson(name, ip, who.Name, who.IP) {
			key := serverID + "/" + pid
			r.forget(key)
			r.open[key], r.openedAt[key] = id, now
			return nil
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	id, err := store.InsertID(tx, `INSERT INTO player_sessions(server_id,player_id,name,team,ip,hwid,uuid,steam_id,joined_at) VALUES(?,?,?,?,?,?,?,?,?)`,
		serverID, ct(pid), ct(who.Name), "", ct(who.IP), ct(who.IDs.HWID), ct(who.IDs.UUID), ct(who.IDs.SteamID), store.Time(now))
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	key := serverID + "/" + pid
	r.forget(key)
	r.open[key], r.openedAt[key] = id, now
	return nil
}
