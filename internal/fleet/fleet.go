// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Package fleet is the registry of managed servers: stored in SQLite, added,
// edited and removed at runtime, each running as an instance.
package fleet

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/history"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/instance"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/runtime"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/secretbox"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/updates"
)

// Errors.
var (
	ErrNotFound  = errors.New("fleet: not found")
	ErrNameTaken = errors.New("fleet: name taken")
)

// NameTakenError is ErrNameTaken with the id of the server that holds the
// name (the API tells the caller only when it may see that server).
type NameTakenError struct{ ID string }

func (e *NameTakenError) Error() string { return ErrNameTaken.Error() }

// Is makes errors.Is(err, ErrNameTaken) hold.
func (e *NameTakenError) Is(target error) bool { return target == ErrNameTaken }

// ErrPasswordRequired is returned when a patch moves a server to another host
// or port without giving the password again: the stored password must never
// be sent to an address the admin typed later.
var ErrPasswordRequired = errors.New("fleet: password required")

// Policy limits what the API may point the panel at. Servers added by the
// operator at start (seed) are exempt.
type Policy struct {
	// PasswordDir: passwordFile given through the API must be a file inside
	// this directory. Empty = the API accepts no passwordFile.
	PasswordDir string
	// UpdateCommandDir: if set, the program of an updateCommand given through
	// the API must be inside this directory.
	UpdateCommandDir string
}

// inside reports whether path (after resolving symlinks) is within dir.
func inside(dir, path string) bool {
	d, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false
	}
	p, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(d, p)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (p Policy) checkPasswordFile(path string) error {
	if path == "" {
		return nil
	}
	if p.PasswordDir == "" || !filepath.IsAbs(path) || !inside(p.PasswordDir, path) {
		return &InvalidError{"passwordFile"}
	}
	if _, err := instance.ReadPasswordFile(path); err != nil {
		return &InvalidError{"passwordFile"}
	}
	return nil
}

func (p Policy) checkUpdateCommand(cmd string) error {
	argv := strings.Fields(cmd)
	if p.UpdateCommandDir == "" || len(argv) == 0 {
		return nil
	}
	if !filepath.IsAbs(argv[0]) || !inside(p.UpdateCommandDir, argv[0]) {
		return &InvalidError{"updateCommand"}
	}
	return nil
}

// InvalidError reports an invalid input field.
type InvalidError struct{ Field string }

func (e *InvalidError) Error() string { return "fleet: invalid " + e.Field }

// Event is pushed to subscribers of the fleet stream.
type Event struct {
	Name string // servers | server | removed
	Data any
}

// OptInt is an optional nullable int in a PATCH body.
type OptInt struct {
	Set bool
	Val *int
}

// UnmarshalJSON records presence and null.
func (o *OptInt) UnmarshalJSON(b []byte) error {
	o.Set = true
	if string(b) == "null" {
		o.Val = nil
		return nil
	}
	var n int
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}
	o.Val = &n
	return nil
}

// Input is a full server definition (api.md ServerInput).
type Input struct {
	Name                string   `json:"name"`
	Host                string   `json:"host"`
	RconPort            int      `json:"rconPort"`
	GamePort            *int     `json:"gamePort"`
	Runtime             string   `json:"runtime"`
	Unit                string   `json:"unit"`
	UserUnit            bool     `json:"userUnit"`
	UpdateCommand       string   `json:"updateCommand"`
	AutoUpdateWhenEmpty bool     `json:"autoUpdateWhenEmpty"`
	Tags                []string `json:"tags"`
	Password            string   `json:"password"`
	PasswordFile        string   `json:"passwordFile"`
}

// Patch is a partial update (api.md Partial<ServerInput>).
type Patch struct {
	Name                *string   `json:"name"`
	Host                *string   `json:"host"`
	RconPort            *int      `json:"rconPort"`
	GamePort            OptInt    `json:"gamePort"`
	Runtime             *string   `json:"runtime"`
	Unit                *string   `json:"unit"`
	UserUnit            *bool     `json:"userUnit"`
	UpdateCommand       *string   `json:"updateCommand"`
	AutoUpdateWhenEmpty *bool     `json:"autoUpdateWhenEmpty"`
	Tags                *[]string `json:"tags"`
	Password            *string   `json:"password"`
	PasswordFile        *string   `json:"passwordFile"`
}

// Fleet manages the instances.
type Fleet struct {
	db   *store.Store
	box  *secretbox.Box // seals the RCON passwords
	deps instance.Deps
	// Policy is set before the API starts.
	Policy Policy
	// OnTagsChange is called after a server's tags changed (they grant
	// access and ban reach: sessions that depend on tags must end).
	OnTagsChange func()

	mu     sync.RWMutex
	mayRun func(serverID, kind, actorID string) (bool, error)
	inst   map[string]*instance.Instance
	ctx    context.Context

	opMu  sync.Mutex // serialises Add/Update/Remove
	subMu sync.Mutex
	subs  map[chan Event]struct{}
}

// New creates a fleet; box seals the RCON passwords (NewBox), deps is the
// template for every instance (OnChange is set by the fleet).
func New(db *store.Store, box *secretbox.Box, deps instance.Deps) *Fleet {
	f := &Fleet{db: db, box: box, deps: deps, inst: map[string]*instance.Instance{}, subs: map[chan Event]struct{}{}}
	f.deps.OnChange = func(s instance.Summary) { f.publish(Event{Name: "server", Data: s}) }
	f.deps.Store = db
	f.deps.MayRun = func(serverID, kind, actorID string) (bool, error) {
		f.mu.RLock()
		ask := f.mayRun
		f.mu.RUnlock()
		if ask == nil { // Load comes before the rights are wired: a restored action waits
			return false, errors.New("fleet: the rights cannot be checked yet")
		}
		return ask(serverID, kind, actorID)
	}
	return f
}

// SetMayRun sets what decides whether an account may still restart or update a server (instance.Deps.MayRun).
func (f *Fleet) SetMayRun(ask func(serverID, kind, actorID string) (bool, error)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mayRun = ask
}

const cols = `id,name,host,rcon_port,game_port,password_enc,password_file,runtime,unit,user_unit,update_command,auto_update_when_empty,tags,tags_managed`

func (f *Fleet) scanCfg(r interface{ Scan(...any) error }) (instance.Config, error) {
	var c instance.Config
	var gp sql.NullInt64
	var uu, au, tm int
	var tags, sealed string
	if err := r.Scan(&c.ID, &c.Name, &c.Host, &c.RconPort, &gp, &sealed, &c.PasswordFile, &c.Runtime, &c.Unit, &uu, &c.UpdateCommand, &au, &tags, &tm); err != nil {
		return c, err
	}
	if gp.Valid {
		v := int(gp.Int64)
		c.GamePort = &v
	}
	c.UserUnit, c.AutoUpdateWhenEmpty, c.TagsManaged = uu != 0, au != 0, tm != 0
	var terr error
	if c.Tags, terr = store.ReadStrings(tags); terr != nil {
		log.Printf("fleet: server %s has the tags %q only, the rest (servers.tags) is lost: %v. Set its tags again in the UI, or in the configuration file that owns them", c.ID, c.Tags, terr)
	}
	if sealed != "" {
		pw, err := f.box.Open(sealed, passwordAAD(c.ID))
		c.Password, c.PasswordUnreadable = pw, err != nil // the server is shown and says why, the others work
	}
	return c, nil
}

// Load starts an instance for every stored server.
func (f *Fleet) Load(ctx context.Context) error {
	f.ctx = ctx
	if err := SealPasswords(ctx, f.db, func() (*secretbox.Box, error) { return f.box, nil }); err != nil {
		return err
	}
	rows, err := f.db.DB.Query(`SELECT ` + cols + ` FROM servers`)
	if err != nil {
		return err
	}
	var cfgs []instance.Config
	for rows.Next() {
		c, err := f.scanCfg(rows)
		if err != nil {
			rows.Close()
			return err
		}
		cfgs = append(cfgs, c)
	}
	err = rows.Err() // a connection lost in the middle must not start the commander with some of its servers
	rows.Close()
	if err != nil {
		return err
	}
	queued := map[string]*instance.Queued{}
	for _, c := range cfgs { // before any server starts, see above; not read is not "nothing waits"
		if queued[c.ID], err = instance.LoadPending(f.db, c.ID); err != nil {
			return err
		}
	}
	for _, c := range cfgs {
		if err := f.start(c, queued[c.ID], true); err != nil {
			return err
		}
	}
	return nil
}

// start runs an instance with the when-empty action q that waits for it (nil: none; stored: see instance.Restore).
func (f *Fleet) start(c instance.Config, q *instance.Queued, stored bool) error {
	in, err := instance.New(c, f.deps)
	if err != nil {
		return err
	}
	in.Restore(q, stored)
	f.mu.Lock()
	f.inst[c.ID] = in
	f.mu.Unlock()
	in.Start(f.ctx)
	return nil
}

// Shutdown stops all instances.
func (f *Fleet) Shutdown() {
	f.mu.Lock()
	all := f.inst
	f.inst = map[string]*instance.Instance{}
	f.mu.Unlock()
	for _, in := range all {
		in.Stop()
	}
}

var (
	slugRe = regexp.MustCompile(`[^a-z0-9]+`)
	tagRe  = regexp.MustCompile(`^[^\x00-\x1f]{1,40}$`)
	hostRe = regexp.MustCompile(`^[A-Za-z0-9.\-:\[\]_]{1,253}$`)
)

// Slug derives a server id from a name.
func Slug(name string) string {
	s := strings.Trim(slugRe.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if len(s) > 40 {
		s = strings.Trim(s[:40], "-")
	}
	if s == "" {
		s = "server"
	}
	return s
}

func validate(c instance.Config) error {
	if n := strings.TrimSpace(c.Name); n == "" || len(n) > 80 {
		return &InvalidError{"name"}
	}
	if !hostRe.MatchString(c.Host) {
		return &InvalidError{"host"}
	}
	if c.RconPort < 1 || c.RconPort > 65535 {
		return &InvalidError{"rconPort"}
	}
	if c.GamePort != nil && (*c.GamePort < 1 || *c.GamePort > 65535) {
		return &InvalidError{"gamePort"}
	}
	if c.Password == "" && c.PasswordFile == "" && !c.PasswordUnreadable {
		return &InvalidError{"password"}
	}
	// the password is written as one line of the RCON protocol: a line break would send a second command to whatever
	// listens on the address (rcon.session refuses it too)
	if len(c.Password) > instance.MaxPasswordFile || strings.ContainsFunc(c.Password, func(r rune) bool { return r < 32 || r == 127 }) {
		return &InvalidError{"password"}
	}
	if !runtime.ValidKind(c.Runtime) {
		return &InvalidError{"runtime"}
	}
	if c.Runtime == runtime.KindSystemd && !runtime.ValidUnit(c.Unit) {
		return &InvalidError{"unit"}
	}
	if len(c.UpdateCommand) > 500 || strings.ContainsAny(c.UpdateCommand, "\r\n\x00") {
		return &InvalidError{"updateCommand"}
	}
	if len(c.Tags) > 20 {
		return &InvalidError{"tags"}
	}
	for _, t := range c.Tags {
		if !tagRe.MatchString(t) {
			return &InvalidError{"tags"}
		}
	}
	return nil
}

// nameTaken returns the id of the server that holds the name.
func (f *Fleet) nameTaken(name, exceptID string) (string, bool) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	for id, in := range f.inst {
		if id != exceptID && strings.EqualFold(in.Config().Name, strings.TrimSpace(name)) {
			return id, true
		}
	}
	return "", false
}

// idUsed: is the id a live server's, a deleted one's, or still named by
// something stored (history, bans and their sources, bindings, the log)?
// Ids are never reused: a new server must not inherit the bindings, bans and
// history of an old one that happened to have the same name.
func (f *Fleet) idUsed(id string) (bool, error) {
	if f.inst[id] != nil {
		return true, nil
	}
	for _, q := range []string{
		`SELECT 1 FROM retired_servers WHERE id=?`,
		`SELECT 1 FROM player_sessions WHERE server_id=? LIMIT 1`,
		`SELECT 1 FROM modlog WHERE server_id=? LIMIT 1`,
		`SELECT 1 FROM bans WHERE server_id=?1 OR EXISTS (SELECT 1 FROM ` + f.db.JSONEach(`bans.sources`) + ` WHERE value=?1) LIMIT 1`,
		`SELECT 1 FROM bindings WHERE scope_kind='servers' AND EXISTS (SELECT 1 FROM ` + f.db.JSONEach(`scope_values`) + ` WHERE value=?) LIMIT 1`,
	} {
		var one int
		switch err := f.db.DB.QueryRow(q, id).Scan(&one); {
		case err == nil:
			return true, nil
		case !errors.Is(err, sql.ErrNoRows):
			// an unreadable table must not read as "unused": the id could be given out twice
			log.Printf("fleet: checking whether the server id %q is in use: %v", id, err)
			return true, err
		}
	}
	return false, nil
}

func (f *Fleet) freeID(base string) (string, error) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	id := base
	for n := 2; ; n++ {
		used, err := f.idUsed(id)
		if err != nil {
			return "", err
		}
		if !used {
			return id, nil
		}
		suffix := "-" + itoa(n)
		b := base
		if len(b)+len(suffix) > 40 {
			b = b[:40-len(suffix)]
		}
		id = b + suffix
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

func configFromInput(in Input) instance.Config {
	c := instance.Config{Name: strings.TrimSpace(in.Name), Host: strings.TrimSpace(in.Host), RconPort: in.RconPort,
		GamePort: in.GamePort, Password: in.Password, PasswordFile: strings.TrimSpace(in.PasswordFile),
		Runtime: in.Runtime, Unit: strings.TrimSpace(in.Unit), UserUnit: in.UserUnit,
		UpdateCommand: strings.TrimSpace(in.UpdateCommand), AutoUpdateWhenEmpty: in.AutoUpdateWhenEmpty, Tags: in.Tags}
	if c.Runtime == "" {
		c.Runtime = runtime.KindNone
	}
	c.Tags = NormTags(c.Tags)
	return c
}

// NormTags sorts and deduplicates tags (exact spelling kept), never nil. Tags
// are a set: their order must not matter anywhere.
func NormTags(in []string) []string {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, t := range in {
		if !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	sort.Strings(out)
	return out
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Add stores and starts a new server given through the API; the policy
// applies.
func (f *Fleet) Add(in Input) (instance.Summary, error) { return f.add(in, false) }

// Seed adds a server the operator named on the command line; the policy does
// not apply.
func (f *Fleet) Seed(in Input) (instance.Summary, error) { return f.add(in, true) }

func (f *Fleet) add(in Input, trusted bool) (instance.Summary, error) {
	f.opMu.Lock()
	defer f.opMu.Unlock()
	c := configFromInput(in)
	if err := validate(c); err != nil {
		return instance.Summary{}, err
	}
	if !trusted {
		if err := f.Policy.checkPasswordFile(c.PasswordFile); err != nil {
			return instance.Summary{}, err
		}
		if err := f.Policy.checkUpdateCommand(c.UpdateCommand); err != nil {
			return instance.Summary{}, err
		}
	}
	if id, taken := f.nameTaken(c.Name, ""); taken {
		return instance.Summary{}, &NameTakenError{ID: id}
	}
	id, err := f.freeID(Slug(c.Name))
	if err != nil {
		return instance.Summary{}, err
	}
	c.ID = id
	tags, _ := json.Marshal(c.Tags)
	var gp any
	if c.GamePort != nil {
		gp = *c.GamePort
	}
	sealed, err := sealPassword(f.box, c.ID, c.Password)
	if err != nil {
		return instance.Summary{}, err
	}
	_, err = f.db.DB.Exec(`INSERT INTO servers(`+cols+`,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,0,?)`,
		c.ID, c.Name, c.Host, c.RconPort, gp, sealed, c.PasswordFile, c.Runtime, c.Unit, boolInt(c.UserUnit),
		c.UpdateCommand, boolInt(c.AutoUpdateWhenEmpty), string(tags), store.Time(time.Now()))
	if err != nil {
		if store.IsUnique(err) {
			return instance.Summary{}, ErrNameTaken
		}
		return instance.Summary{}, err
	}
	if err := f.start(c, nil, true); err != nil {
		return instance.Summary{}, err
	}
	s, _ := f.Get(c.ID)
	sum := s.Summary()
	f.publish(Event{Name: "server", Data: sum})
	return sum, nil
}

// Count returns the number of servers.
func (f *Fleet) Count() int {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return len(f.inst)
}

// Update applies a patch. A changed connection restarts the instance.
func (f *Fleet) Update(id string, p Patch) (instance.Summary, error) {
	f.opMu.Lock()
	defer f.opMu.Unlock()
	in, ok := f.Get(id)
	if !ok {
		return instance.Summary{}, ErrNotFound
	}
	old := in.Config()
	c := old
	if p.Name != nil {
		c.Name = strings.TrimSpace(*p.Name)
	}
	if p.Host != nil {
		c.Host = strings.TrimSpace(*p.Host)
	}
	if p.RconPort != nil {
		c.RconPort = *p.RconPort
	}
	if p.GamePort.Set {
		c.GamePort = p.GamePort.Val
	}
	if p.Runtime != nil {
		c.Runtime = *p.Runtime
	}
	if p.Unit != nil {
		c.Unit = strings.TrimSpace(*p.Unit)
	}
	if p.UserUnit != nil {
		c.UserUnit = *p.UserUnit
	}
	if p.UpdateCommand != nil {
		c.UpdateCommand = strings.TrimSpace(*p.UpdateCommand)
	}
	if p.AutoUpdateWhenEmpty != nil {
		c.AutoUpdateWhenEmpty = *p.AutoUpdateWhenEmpty
	}
	if p.Tags != nil {
		c.Tags = *p.Tags
	}
	newPassword := false
	if p.Password != nil && *p.Password != "" {
		c.Password, c.PasswordFile = *p.Password, ""
		newPassword = true
	}
	if p.PasswordFile != nil && strings.TrimSpace(*p.PasswordFile) != "" {
		c.PasswordFile, c.Password = strings.TrimSpace(*p.PasswordFile), ""
		newPassword = true
	}
	if newPassword {
		c.PasswordUnreadable = false
	}
	if c.Runtime == "" {
		c.Runtime = runtime.KindNone
	}
	c.Tags = NormTags(c.Tags)
	if err := validate(c); err != nil {
		return instance.Summary{}, err
	}
	moved := !strings.EqualFold(c.Host, old.Host) || c.RconPort != old.RconPort
	if moved && !newPassword {
		return instance.Summary{}, ErrPasswordRequired
	}
	if c.PasswordFile != old.PasswordFile || moved {
		if err := f.Policy.checkPasswordFile(c.PasswordFile); err != nil {
			return instance.Summary{}, err
		}
	}
	if c.UpdateCommand != old.UpdateCommand {
		if err := f.Policy.checkUpdateCommand(c.UpdateCommand); err != nil {
			return instance.Summary{}, err
		}
	}
	if other, taken := f.nameTaken(c.Name, id); taken {
		return instance.Summary{}, &NameTakenError{ID: other}
	}
	tags, _ := json.Marshal(c.Tags)
	var gp any
	if c.GamePort != nil {
		gp = *c.GamePort
	}
	var sealed any // nil keeps the stored value, also one that cannot be opened: the right key file may come back
	if newPassword {
		s, err := sealPassword(f.box, id, c.Password)
		if err != nil {
			return instance.Summary{}, err
		}
		sealed = s
	}
	_, err := f.db.DB.Exec(`UPDATE servers SET name=?,host=?,rcon_port=?,game_port=?,password_enc=COALESCE(?,password_enc),password_file=?,runtime=?,unit=?,user_unit=?,update_command=?,auto_update_when_empty=?,tags=? WHERE id=?`,
		c.Name, c.Host, c.RconPort, gp, sealed, c.PasswordFile, c.Runtime, c.Unit, boolInt(c.UserUnit),
		c.UpdateCommand, boolInt(c.AutoUpdateWhenEmpty), string(tags), id)
	if err != nil {
		if store.IsUnique(err) {
			return instance.Summary{}, ErrNameTaken
		}
		return instance.Summary{}, err
	}
	if c.SameConnection(old) {
		if err := in.Reconfigure(c); err != nil {
			return instance.Summary{}, err
		}
	} else {
		q := in.HandOver()
		in.Stop()
		f.mu.Lock()
		delete(f.inst, id)
		f.mu.Unlock()
		c.TagSince = instance.TagsSince(old, c.Tags, time.Now())
		if err := f.start(c, q, false); err != nil {
			return instance.Summary{}, err
		}
	}
	n, _ := f.Get(id)
	sum := n.Summary()
	if !sameTags(old.Tags, c.Tags) && f.OnTagsChange != nil {
		f.OnTagsChange()
	}
	f.publish(Event{Name: "server", Data: sum})
	return sum, nil
}

// SameTags compares two tag lists as sets.
func SameTags(a, b []string) bool { return sameTags(a, b) }

// sameTags compares two tag lists as sets (stored rows may be unsorted).
func sameTags(a, b []string) bool {
	a, b = NormTags(a), NormTags(b)
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Refs lists every server with its current tags (cheap: no RCON, no summary).
func (f *Fleet) Refs() []rbac.ServerRef {
	f.mu.RLock()
	defer f.mu.RUnlock()
	out := make([]rbac.ServerRef, 0, len(f.inst))
	for id, in := range f.inst {
		out = append(out, rbac.ServerRef{ID: id, Tags: in.Config().Tags})
	}
	return out
}

// Remove stops managing a server (the game is untouched).
func (f *Fleet) Remove(id string) error {
	f.opMu.Lock()
	defer f.opMu.Unlock()
	f.mu.RLock()
	in, ok := f.inst[id]
	f.mu.RUnlock()
	if !ok {
		return ErrNotFound
	}
	// the database first: when it fails the server is still managed (and its bans still enforced), and the retry
	// finds it. Deleted and retired together: an id that is gone but not retired could be given to a new server,
	// which would inherit the bindings, bans and history of the old one
	tx, err := f.db.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM servers WHERE id=?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM settings WHERE key=?`, instance.PendingKey(id)); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO retired_servers(id,retired_at) VALUES(?,?) ON CONFLICT DO NOTHING`, id, store.Time(time.Now())); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	f.mu.Lock()
	delete(f.inst, id)
	f.mu.Unlock()
	in.Stop()
	if h := f.deps.History; h != nil {
		// the players of a removed server never leave: close their sessions, or their addresses and hardware ids
		// would stay open for ever and escape the retention
		f.closeSessions(h, id, time.Now())
	}
	f.publish(Event{Name: "removed", Data: map[string]string{"id": id}})
	return nil
}

// closeRetry is the wait before the sessions of a removed server are tried again (a variable for tests).
var closeRetry = 5 * time.Second

// closeSessions ends the open sessions of a removed server. No poll of it comes that would repeat a call the full
// queue did not take, so it is repeated here until it is taken or the fleet's context ends.
func (f *Fleet) closeSessions(h *history.Recorder, id string, now time.Time) {
	if h.CloseAbsent(id, map[string]history.Who{}, now, time.Time{}) {
		return
	}
	ctx := f.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	t := time.NewTicker(closeRetry)
	go func() {
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if h.CloseAbsent(id, map[string]history.Who{}, now, time.Time{}) {
					return
				}
			}
		}
	}()
}

// Get returns an instance.
func (f *Fleet) Get(id string) (*instance.Instance, bool) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	in, ok := f.inst[id]
	return in, ok
}

// List returns all cached summaries sorted by name; it never calls RCON.
func (f *Fleet) List() []instance.Summary {
	f.mu.RLock()
	out := make([]instance.Summary, 0, len(f.inst))
	for _, in := range f.inst {
		out = append(out, in.Summary())
	}
	f.mu.RUnlock()
	sort.Slice(out, func(a, b int) bool {
		x, y := strings.ToLower(out[a].Name), strings.ToLower(out[b].Name)
		if x != y {
			return x < y
		}
		return out[a].ID < out[b].ID
	})
	return out
}

// ServerBuilds implements updates.Source.
func (f *Fleet) ServerBuilds() []updates.ServerBuild {
	f.mu.RLock()
	defer f.mu.RUnlock()
	out := make([]updates.ServerBuild, 0, len(f.inst))
	for id, in := range f.inst {
		out = append(out, updates.ServerBuild{ID: id, Build: in.Build()})
	}
	sort.Slice(out, func(a, b int) bool { return out[a].ID < out[b].ID })
	return out
}

// RecheckAll recomputes every summary (after a new latest build).
func (f *Fleet) RecheckAll() {
	f.mu.RLock()
	all := make([]*instance.Instance, 0, len(f.inst))
	for _, in := range f.inst {
		all = append(all, in)
	}
	f.mu.RUnlock()
	for _, in := range all {
		in.Recheck()
	}
}

// Subscribe returns a stream of changes. If the reader falls behind, the
// channel is closed and the client must reconnect (it then gets a full list).
func (f *Fleet) Subscribe() (initial []instance.Summary, ch <-chan Event, cancel func()) {
	c := make(chan Event, 512)
	f.subMu.Lock()
	f.subs[c] = struct{}{}
	f.subMu.Unlock()
	initial = f.List()
	return initial, c, func() {
		f.subMu.Lock()
		if _, ok := f.subs[c]; ok {
			delete(f.subs, c)
			close(c)
		}
		f.subMu.Unlock()
	}
}

func (f *Fleet) publish(e Event) {
	f.subMu.Lock()
	defer f.subMu.Unlock()
	for c := range f.subs {
		select {
		case c <- e:
		default:
			delete(f.subs, c)
			close(c)
		}
	}
}
