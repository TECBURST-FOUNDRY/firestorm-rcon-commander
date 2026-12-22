// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Package auth implements local accounts: bcrypt passwords, server-side
// sessions per user in SQLite, and login throttling per client and per
// username.
package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/boundedmap"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/keyfile"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/secretbox"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

// Errors.
var (
	ErrInvalid   = errors.New("auth: invalid password")
	ErrUsername  = errors.New("auth: invalid username")
	ErrUserTaken = errors.New("auth: username taken")
	ErrThrottled = errors.New("auth: too many attempts")
	ErrWeak      = errors.New("auth: new password too short")
	ErrTooLong   = errors.New("auth: new password too long")
	// ErrAccountDisabled and ErrNoPasswordLogin: a password reset by the host cannot be used (the account is
	// disabled; password login is off and the account is not the break-glass one).
	ErrAccountDisabled = errors.New("auth: the account is disabled")
	// ErrNoUsers: a recovery command found a database without users (it repairs an install, it never makes one).
	ErrNoUsers         = errors.New("auth: the database holds no users")
	ErrNoPasswordLogin = errors.New("auth: the account cannot log in with a password")
)

// MaxPasswordLen is the longest password bcrypt takes (it reads 72 bytes).
const MaxPasswordLen = 72

// maxParallelChecks bounds concurrent bcrypt work, so a burst of logins
// cannot use all CPUs. maxTrustedChecks is a separate allowance for logins
// that present a valid device token, so strangers queueing for the general
// slots cannot queue the owner out.
const (
	maxParallelChecks = 4
	maxTrustedChecks  = 2
)

// MinPasswordLen is the minimum length of a new password.
const MinPasswordLen = 12

// SessionTTL is how long a session lasts.
const SessionTTL = 7 * 24 * time.Hour

// ShortSessionTTL is the session of a provider login that has no refresh token: nothing asks the provider whether
// the person is still allowed in, so the session is short and the person logs in again.
const ShortSessionTTL = 8 * time.Hour

// AdminUsername is the break-glass account every install has.
const AdminUsername = "admin"

// upsertSetting writes a setting inside a transaction (the setup of the first account and the generated admin).
const upsertSetting = `INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`

// MaxSessionsPerAccount is how many sessions an account keeps: a login beyond it ends the oldest one.
const MaxSessionsPerAccount = 50

// MaxLoginsPerMinute is how many sessions of one stage an account may start within a minute. Only logins that
// proved their credentials count (a wrong password counts nowhere here), so a stranger cannot use the limit to lock
// anybody out; a person who has the password only (the enrolment stage) has a count of their own.
const MaxLoginsPerMinute = 30

const (
	keyInitial = "admin_password_initial"
	// InitialFile is the file name of the generated first password.
	InitialFile = "initial-admin-password"
)

// Service is the auth service.
type Service struct {
	db      *store.Store
	dataDir string
	Now     func() time.Time
	Cost    int

	// Login throttling. Nothing here sleeps; a refused attempt gets
	// ErrThrottled at once. Attempts are counted, before the password is
	// checked, in fixed-size counter tables (see counters) per class:
	//   - per (username, client) pair: MaxFails failures within Window lock the
	//     pair for the rest of the window. A client is an IPv4 address or an
	//     IPv6 /64 (IPv4-mapped IPv6 counts as IPv4).
	//   - per client: ClientMaxFails failures within Window lock the client
	//     (spraying many usernames from one address).
	//   - per username (all clients): after UserFreeFails failures an attempt
	//     is only accepted after a "not before" time, BaseDelay after the last
	//     failure, doubling per further failure up to MaxDelay.
	// A browser that presents the device token set at its last successful login
	// for that user (OWASP "device cookie") skips the username gate, the client
	// limit and the pair lock; its failures count per device, MaxFails per
	// Window, so a shared address cannot lock the owner out. Device and
	// password-change counters (d:, w:) exist only after a successful
	// authentication and live in a separate bounded map that strangers cannot
	// fill.
	MaxFails       int
	ClientMaxFails int
	Window         time.Duration
	UserFreeFails  int
	BaseDelay      time.Duration
	MaxDelay       time.Duration

	deviceKey []byte

	// dummyHash is compared with the password of an unknown user, so the time does not tell whether the name exists;
	// made at the cost of this service.
	dummyOnce sync.Once
	dummyHash []byte

	// ProviderUsable says whether logins through a provider work now (it
	// exists, is enabled, the public URL is set); set by the wiring. A provider
	// user counts for the lockout rule only then.
	ProviderUsable func(providerID string) bool
	// IdentityRefused says whether the provider ended a provider user's identity (the person left the guild,
	// the refresh token was revoked) and it has not logged in since; set by the wiring.
	IdentityRefused func(userID string) bool

	// TwoFactorRequired says whether an account must have a second factor (a role it holds requires one; set by the
	// wiring). A login of such an account without one gets an enrolment-only session. An error is the database not
	// answering: the login stops (it never reads as "not required").
	TwoFactorRequired func(userID string) (bool, error)

	// second factor secrets (see twofactor.go): the box and the key of the recovery-code hashes come from the key
	// file mfa-secret-key, which no other secret uses
	mfaBox  *secretbox.Box
	mfaKey  []byte
	pmu     sync.Mutex
	pending *pendingTable // tickets of logins between the password and the second step
	// pendingBy lists the live tickets of each client (oldest first): a client holds at most MaxPendingPerClient, and
	// a new one evicts only its own oldest, so one person cannot push out everyone else's second step
	pendingBy map[string][]string
	// OnTokensRevoked is told which tokens were revoked behind the API's back (an account was disabled or deleted), so
	// the bindings of those tokens can go too; set by the wiring.
	OnTokensRevoked func(ids []string)
	// OnSecondLocked is told once when an account reaches SecondFactorCap wrong TOTP or recovery answers (audit row);
	// set by the wiring.
	OnSecondLocked func(userID string)

	// first-run setup (see setup.go)
	setupMu   sync.Mutex
	setupCode string
	// setupChosen: the code came from the operator, not from the program (it is not in a file and is not shown).
	setupChosen bool

	mu     sync.Mutex
	client *counters // c:, user:, pair: shared slot tables, never evicted
	user   *counters
	pair   *counters
	second map[string]*secondEntry // wrong second-factor answers per user id, window SecondFactorWindow (see secondlock.go)
	// secondSweep is the table size at which entries whose window ended are swept
	secondSweep int
	devices     *boundedmap.Map[failState] // d: and w:, authenticated keys only
	lmu         sync.Mutex
	logins      map[string][]time.Time // account and stage -> the starts of its sessions within the last minute
	slots       chan struct{}
	tslots      chan struct{} // bcrypt slots of trusted (device token) logins

	// watchers are the request contexts of live sessions, by token hash;
	// revoking a session cancels them (open SSE streams end at once).
	wmu      sync.Mutex
	watchers map[string]map[*watcher]struct{}
}

type watcher struct {
	cancel context.CancelFunc
	user   string
	owner  string // a token's owner: its stream ends with the owner's access too
}

// MaxTracked bounds the map of device and password-change counters.
const MaxTracked = 50000

// SlotsPerClass is the number of counter slots of each throttle class
// (client, pair, username). A slot is 24 bytes, so the three tables take 3 * 65,536 * 24 bytes = 4.5 MiB, fixed,
// whatever strangers send. The second-factor cap is not hashed: it is an exact table by user id (secondlock.go).
const SlotsPerClass = 1 << 16

type failState struct {
	n        int
	notified bool // the lock was reported (LoginResult.Locks)
}

// slot is one counter: the window start (unix nanos, 0 = empty), the count in
// the window and, for the username class, the "not before" time.
type slot struct {
	start     int64
	notBefore int64
	n         uint32
	notified  bool
}

// counters is a fixed-size table of slots indexed by HMAC(secret, key) mod
// len. Nothing is ever evicted: a key that shares a slot with others counts
// their attempts too, so a collision can only make a limit stricter, never
// reset it. The secret is random per process, so nobody can aim at a slot, and
// known and unknown names behave the same. A slot restarts when its window
// (fixed, from the first count in it) ends.
type counters struct {
	key   [32]byte
	slots []slot
}

func newCounters(n int) *counters {
	c := &counters{slots: make([]slot, n)}
	if _, err := rand.Read(c.key[:]); err != nil {
		panic(err)
	}
	return c
}

// at returns the live slot of key (an expired one is cleared).
func (c *counters) at(key string, now time.Time, window time.Duration) *slot {
	m := hmac.New(sha256.New, c.key[:])
	m.Write([]byte(key))
	sl := &c.slots[binary.BigEndian.Uint64(m.Sum(nil)[:8])%uint64(len(c.slots))]
	if sl.start != 0 && now.UnixNano()-sl.start > int64(window) {
		*sl = slot{}
	}
	return sl
}

func (sl *slot) count(now time.Time) {
	if sl.start == 0 {
		sl.start = now.UnixNano()
	}
	sl.n++
}

func newFails(max int, window time.Duration) *boundedmap.Map[failState] {
	return boundedmap.New[failState](max, window)
}

// useSlotCount replaces the counter tables with tables of n slots (tests).
func (s *Service) useSlotCount(n int) {
	s.mu.Lock()
	s.client, s.user, s.pair = newCounters(n), newCounters(n), newCounters(n)
	s.mu.Unlock()
}

// slotCount is the number of slots of one class (tests).
func (s *Service) slotCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.client.slots)
}

// New prepares the auth service; on first start it creates user "admin"
// (Super admin, all servers) with a generated password and writes it to
// <dataDir>/initial-admin-password (0600). created reports whether it did so.
func New(db *store.Store, dataDir string) (s *Service, created bool, err error) {
	return NewWithOptions(db, dataDir, Options{})
}

// Options are start-up settings of the auth service.
type Options struct {
	// InitialPasswordFile, if set, holds the first admin password. It is read
	// only on a fresh install (no user yet): the admin then gets that
	// password, nothing is written to <dataDir>/initial-admin-password and the
	// "initial password" flag stays off, because the operator chose it. A
	// missing, unreadable, empty or invalid file is an error, never a
	// fallback to a generated password. With users present it is not read.
	InitialPasswordFile string
	// Setup: on a fresh install without InitialPasswordFile, no admin is
	// created. A one-time setup code is written to <dataDir>/setup-code and
	// the UI creates the first Super admin (CompleteSetup). Without it (tests,
	// library use) a generated admin password is written instead.
	Setup bool
	// SetupCode, with Setup, is a one-time code the operator chose (PANEL_SETUP_CODE, -setup-code-file) instead of a
	// generated one: nothing is written to <dataDir>/setup-code and the code is kept in memory only, so it is
	// compared and never stored. At least MinChosenCodeLen characters once normalised, else the start fails. It is
	// used only while no user exists; once one does it is ignored, whatever it holds.
	SetupCode string
	// Recovery: a recovery command of the command line (-reset-password, -reset-two-factor). It repairs an install
	// and never makes one (a database without users is an error), and it never deletes the setup code: that file
	// belongs to the start of the commander.
	Recovery bool
	// Cost is the bcrypt cost of new password hashes, the initial admin's included (0 = bcrypt.DefaultCost). Tests
	// pass bcrypt.MinCost; production never sets it.
	Cost int
}

// NewWithOptions is New with Options.
func NewWithOptions(db *store.Store, dataDir string, opt Options) (s *Service, created bool, err error) {
	cost := opt.Cost
	if cost == 0 {
		cost = bcrypt.DefaultCost
	}
	s = &Service{db: db, dataDir: dataDir, Now: time.Now, Cost: cost,
		MaxFails: 5, ClientMaxFails: 10, Window: 10 * time.Minute, UserFreeFails: 5, BaseDelay: time.Second, MaxDelay: 30 * time.Second,
		client: newCounters(SlotsPerClass), user: newCounters(SlotsPerClass), pair: newCounters(SlotsPerClass), second: map[string]*secondEntry{}, secondSweep: secondSweepMin,
		devices: newFails(MaxTracked, 10*time.Minute),
		slots:   make(chan struct{}, maxParallelChecks), tslots: make(chan struct{}, maxTrustedChecks), watchers: map[string]map[*watcher]struct{}{}}
	if s.deviceKey, err = deviceKeyOf(db); err != nil {
		return nil, false, err
	}
	s.pending = boundedmap.New[pendingLogin](maxPending, PendingTTL)
	s.pendingBy = map[string][]string{}
	raw, err := keyfile.Load(dataDir, MFAKeyFile)
	if err != nil {
		return nil, false, err
	}
	if s.mfaBox, err = secretbox.NewFromKey(raw); err != nil {
		return nil, false, err
	}
	// the recovery-code hashes use a subkey: the raw key is the AES key of the secret box
	km := hmac.New(sha256.New, raw)
	km.Write([]byte("recovery-codes"))
	s.mfaKey = km.Sum(nil)
	var n int
	if err := db.DB.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n); err != nil {
		return nil, false, err
	}
	if opt.Recovery && n == 0 {
		return nil, false, ErrNoUsers
	}
	if n > 0 {
		if !opt.Recovery {
			os.Remove(s.SetupPath()) // a code left from before the first user is no use
		}
		s.backfillBreakGlass()
		return s, false, nil
	}
	var pw string
	chosen := opt.InitialPasswordFile != ""
	if opt.Setup && !chosen {
		if err := s.openSetup(opt.SetupCode); err != nil {
			return nil, false, err
		}
		return s, false, nil
	}
	if chosen {
		if pw, err = ReadPasswordFile(opt.InitialPasswordFile); err != nil {
			return nil, false, fmt.Errorf("initial-admin-password-file: %w", err)
		}
	} else {
		if pw, err = randomString(18); err != nil {
			return nil, false, err
		}
		if err := os.WriteFile(s.InitialPath(), []byte(pw+"\n"), 0o600); err != nil {
			return nil, false, err
		}
	}
	// the account, the break-glass setting and the Super admin binding are one transaction: a failure between them
	// would leave an admin without rights
	if err := validUsername(AdminUsername); err != nil {
		return nil, false, err
	}
	if len(pw) > MaxPasswordLen {
		return nil, false, ErrTooLong
	}
	h, err := bcrypt.GenerateFromPassword([]byte(pw), s.Cost)
	if err != nil {
		return nil, false, err
	}
	tx, err := db.DB.Begin()
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()
	u, err := s.insertUser(tx, AdminUsername, AdminUsername, string(h))
	if err != nil {
		return nil, false, err
	}
	const upsert = upsertSetting
	if _, err := tx.Exec(upsert, keyBreakGlass, u.ID); err != nil {
		return nil, false, err
	}
	if _, err := tx.Exec(upsert, keyBreakGlassDone, "1"); err != nil {
		return nil, false, err
	}
	if _, err := tx.Exec(`INSERT INTO bindings(role_id,subject,scope_kind,scope_values,created_at) VALUES('super_admin',?,'all','[]',?)`,
		"user:"+u.ID, store.Time(s.Now())); err != nil {
		return nil, false, err
	}
	if !chosen {
		if _, err := tx.Exec(upsert, keyInitial, "1"); err != nil {
			return nil, false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	return s, true, nil
}

// ReadPasswordFile reads a password from a file (a mounted secret). One
// trailing line ending ("\n" or "\r\n", as Kubernetes Secrets and echo add)
// is removed, all other whitespace is kept. The result must be a valid new
// password. Errors name the file, never the value.
func ReadPasswordFile(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	pw := string(b)
	if t, ok := strings.CutSuffix(pw, "\n"); ok {
		pw = strings.TrimSuffix(t, "\r")
	}
	switch {
	case pw == "":
		return "", fmt.Errorf("%s is empty", path)
	case len(pw) < MinPasswordLen:
		return "", fmt.Errorf("%s: %w (minimum %d characters)", path, ErrWeak, MinPasswordLen)
	case len(pw) > MaxPasswordLen:
		return "", fmt.Errorf("%s: %w (maximum %d bytes)", path, ErrTooLong, MaxPasswordLen)
	}
	return pw, nil
}

// InitialPath is where the generated password is written.
func (s *Service) InitialPath() string { return filepath.Join(s.dataDir, InitialFile) }

// InitialPassword is true while the generated password is still in use.
func (s *Service) InitialPassword() bool { return s.db.Setting(keyInitial) == "1" }

func randomString(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func hashToken(t string) string {
	h := sha256.Sum256([]byte(t))
	return hex.EncodeToString(h[:])
}

// ClientKey is the client a throttle counts: an IPv4 address, or the /64 of
// an IPv6 address (addresses are free inside a /64); anything else as is.
func ClientKey(client string) string {
	a, err := netip.ParseAddr(client)
	if err != nil {
		return client
	}
	if a = a.Unmap(); a.Is6() {
		if p, err := a.Prefix(64); err == nil {
			return p.String()
		}
	}
	return a.String()
}

// attemptKeys are the throttle keys of one login attempt. device is set for a
// trusted browser (then only it counts); otherwise client, pair and user do.
type attemptKeys struct{ client, pair, user, device string }

// reservation is what one attempt counted, so a right password can take the
// attempt back exactly (never more: a slot shared with other keys keeps their
// counts).
type reservation struct {
	slots       []*slot
	user        *slot
	priorBefore int64
	userBefore  int64
}

// attempt checks and counts one attempt in one step, so parallel requests
// cannot all pass before the first failure is recorded. ok is false when a
// limit refuses it; retry is when the username gate opens (zero if that is
// not what refused it).
func (s *Service) attempt(k attemptKeys) (res reservation, ok bool, retry time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.Now()
	if k.device != "" {
		if f, _ := s.devices.Get(k.device, now); f != nil && f.n >= s.MaxFails {
			return res, false, 0
		}
		s.devices.Put(k.device, now).n++
		return res, true, 0
	}
	var cs, ps, us *slot
	if k.client != "" {
		cs = s.client.at(k.client, now, s.Window)
	}
	if k.pair != "" {
		ps = s.pair.at(k.pair, now, s.Window)
	}
	if k.user != "" {
		us = s.user.at(k.user, now, s.Window)
	}
	if cs != nil && int(cs.n) >= s.ClientMaxFails || ps != nil && int(ps.n) >= s.MaxFails {
		return res, false, 0
	}
	if us != nil && now.UnixNano() < us.notBefore {
		return res, false, time.Duration(us.notBefore - now.UnixNano())
	}
	for _, sl := range []*slot{cs, ps} {
		if sl != nil {
			sl.count(now)
			res.slots = append(res.slots, sl)
		}
	}
	if us != nil {
		res.user, res.priorBefore = us, us.notBefore
		us.count(now)
		if int(us.n) >= s.UserFreeFails {
			d := s.BaseDelay
			for i := s.UserFreeFails; i < int(us.n) && d < s.MaxDelay; i++ {
				d *= 2
			}
			us.notBefore = now.Add(min(d, s.MaxDelay)).UnixNano()
		}
		res.userBefore = us.notBefore
	}
	return res, true, 0
}

// Lock is a limit that a failure just reached and the failures it took.
type Lock struct {
	Kind  string // "pair", "client" or "device"
	Fails int
}

// failed reports which limits the failure that was just counted reached,
// once per limit; none if it reached no new one.
func (s *Service) failed(k attemptKeys) []Lock {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.Now()
	var out []Lock
	if k.device != "" {
		if f, _ := s.devices.Get(k.device, now); f != nil && f.n >= s.MaxFails && !f.notified {
			f.notified = true
			out = append(out, Lock{"device", f.n})
		}
		return out
	}
	for _, c := range []struct {
		kind string
		tab  *counters
		key  string
		max  int
	}{{"pair", s.pair, k.pair, s.MaxFails}, {"client", s.client, k.client, s.ClientMaxFails}} {
		if c.key == "" {
			continue
		}
		if sl := c.tab.at(c.key, now, s.Window); int(sl.n) >= c.max && !sl.notified {
			sl.notified = true
			out = append(out, Lock{c.kind, int(sl.n)})
		}
	}
	return out
}

// succeeded takes back the attempt a right password proves was not a guess:
// the counts it added, nothing else. The device count of a trusted browser is
// its own and is cleared.
func (s *Service) succeeded(k attemptKeys, r reservation) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if k.device != "" {
		s.devices.Delete(k.device)
		return
	}
	for _, sl := range r.slots {
		if sl.n > 0 {
			sl.n--
		}
	}
	if u := r.user; u != nil {
		if u.n > 0 {
			u.n--
		}
		if u.notBefore == r.userBefore { // not raised by another attempt since
			u.notBefore = r.priorBefore
		}
	}
}

// refund takes back the attempt that a failed database made impossible to judge: it was neither a right nor a wrong
// answer, so it must not count towards a limit (five logins that met a database outage would lock the person out
// after it). Unlike succeeded it leaves the device count of a trusted browser as it was, minus this attempt.
func (s *Service) refund(k attemptKeys, r reservation) {
	if k.device != "" {
		s.mu.Lock()
		if f, _ := s.devices.Get(k.device, s.Now()); f != nil && f.n > 0 {
			f.n--
		}
		s.mu.Unlock()
		return
	}
	s.succeeded(k, r)
}

func (s *Service) forget(keys ...string) {
	s.mu.Lock()
	for _, k := range keys {
		s.devices.Delete(k)
	}
	s.mu.Unlock()
}

// deviceKeyOf loads the secret that signs device tokens, or creates it.
func deviceKeyOf(db *store.Store) ([]byte, error) {
	stored, _, err := db.SettingErr("device_key") // an unreadable key must not be replaced by a new one
	if err != nil {
		return nil, err
	}
	if v, err := hex.DecodeString(stored); err == nil && len(v) == 32 {
		return v, nil
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	return b, db.SetSetting("device_key", hex.EncodeToString(b))
}

// deviceToken is "nonce.mac": the mac binds the nonce to the user and to the
// current password hash, so a password change retires every device token.
func (s *Service) deviceToken(userID, hash, nonce string) string {
	m := hmac.New(sha256.New, s.deviceKey)
	m.Write([]byte(userID + "\x00" + hash + "\x00" + nonce))
	return nonce + "." + hex.EncodeToString(m.Sum(nil))
}

func (s *Service) validDevice(userID, hash, token string) bool {
	nonce, _, ok := strings.Cut(token, ".")
	return ok && nonce != "" && ConstantTimeEqual(s.deviceToken(userID, hash, nonce), token)
}

// check compares a password with a hash; an unknown user is compared with a
// dummy hash so the time does not tell whether the name exists.
// The wait for a free bcrypt slot ends with ctx; trusted attempts (a valid
// device token, or a live session) wait for their own slots.
func (s *Service) check(ctx context.Context, hash, password string, trusted bool) (bool, error) {
	slots := s.slots
	if trusted {
		slots = s.tslots
	}
	select {
	case slots <- struct{}{}:
	case <-ctx.Done():
		return false, ctx.Err()
	}
	defer func() { <-slots }()
	if hash == "" {
		s.dummyOnce.Do(func() { s.dummyHash, _ = bcrypt.GenerateFromPassword([]byte("dummy"), s.Cost) })
		bcrypt.CompareHashAndPassword(s.dummyHash, []byte(password))
		return false, nil
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil, nil
}

// User is an account.
type User struct {
	ID          string
	Username    string
	DisplayName string
	Disabled    bool
}

const userCols = `id,username,display_name,disabled`

func scanUser(r interface{ Scan(...any) error }) (User, error) {
	var u User
	var d int
	err := r.Scan(&u.ID, &u.Username, &u.DisplayName, &d)
	u.Disabled = d != 0
	return u, err
}

// Username limits in characters.
const (
	MinUsername = 3
	MaxUsername = 32
)

// validUsername is the rule for the login name of a NEW account: ASCII
// letters, digits, dot, dash and underscore, 3 to 32 characters. Anything
// wider (Cyrillic look-alikes, zero-width or bidi characters, escapes) would
// let an account pass for another one in the audit and moderation logs.
// Accounts that exist keep their names; logging in does not use this rule.
// Names are unique case-insensitively (the column is COLLATE NOCASE).
func validUsername(username string) error {
	if len(username) < MinUsername || len(username) > MaxUsername {
		return ErrUsername
	}
	for i := 0; i < len(username); i++ {
		c := username[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '-' || c == '_') {
			return ErrUsername
		}
	}
	return nil
}

// execer is a database or a transaction.
type execer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

// insertUser adds a local account with the given password hash ("" = invited,
// cannot log in until a password is set).
func (s *Service) insertUser(x execer, username, displayName, hash string) (User, error) {
	if err := validUsername(username); err != nil {
		return User{}, err
	}
	id, err := randomString(9)
	if err != nil {
		return User{}, err
	}
	id = "u_" + id
	if displayName == "" {
		displayName = username
	}
	if _, err := x.Exec(`INSERT INTO users(id,username,display_name,password_hash,provider,created_at) VALUES(?,?,?,?,'local',?)`,
		id, username, displayName, hash, store.Time(s.Now())); err != nil {
		if store.IsUnique(err) {
			return User{}, ErrUserTaken
		}
		return User{}, err
	}
	return User{ID: id, Username: username, DisplayName: displayName}, nil
}

// CreateUser adds a local account. Only the upper length limit of the
// password is checked here; invites, setup and password changes use
// ValidatePassword.
func (s *Service) CreateUser(username, displayName, password string) (User, error) {
	username = strings.TrimSpace(username)
	if err := validUsername(username); err != nil || IsAdminName(username) {
		return User{}, ErrUsername
	}
	return s.createLocal(username, displayName, password)
}

// createLocal adds a local account without the reserved-name check (the install makes the admin with it).
func (s *Service) createLocal(username, displayName, password string) (User, error) {
	if err := validUsername(username); err != nil {
		return User{}, err
	}
	if len(password) > MaxPasswordLen {
		return User{}, ErrTooLong
	}
	h, err := bcrypt.GenerateFromPassword([]byte(password), s.Cost)
	if err != nil {
		return User{}, err
	}
	return s.insertUser(s.db.DB, username, displayName, string(h))
}

// UserByID returns an account. A database that does not answer reads as "not found": use it where "not found"
// refuses or only hides something (a name in a list); UserByIDErr where the answer decides.
func (s *Service) UserByID(id string) (User, bool) {
	u, ok, _ := s.UserByIDErr(id)
	return u, ok
}

// UserByIDErr is UserByID that tells a missing account from a database that did not answer.
func (s *Service) UserByIDErr(id string) (User, bool, error) {
	u, err := scanUser(s.db.DB.QueryRow(`SELECT `+userCols+` FROM users WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, false, nil
	}
	return u, err == nil, err
}

// passwordHash reads the password hash of an account ("" = it has none).
func (s *Service) passwordHash(id string) (string, error) {
	var h string
	err := s.db.DB.QueryRow(`SELECT password_hash FROM users WHERE id=?`, id).Scan(&h)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return h, err
}

// SetDisabled disables or enables an account; disabling ends its sessions, API tokens, pending invites (those for it
// and those it made) and open streams. All of it is one transaction, so a failure leaves the account as it was; and
// disabling an account that is disabled already does the rest of the work again (an earlier call may have failed
// after the flag), so a retry always ends in the whole state.
func (s *Service) SetDisabled(id string, disabled bool) error {
	tx, err := s.db.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE users SET disabled=? WHERE id=?`, boolInt(disabled), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrUsername
	}
	var tokenIDs []string
	if disabled {
		// a disabled account's pending invites stay dead when it is enabled
		// again, and so do the invites it made (it may not make any now)
		now := store.Time(s.Now())
		if _, err := tx.Exec(`UPDATE invites SET revoked_at=? WHERE user_id=? AND used_at IS NULL AND revoked_at IS NULL`, now, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE invites SET revoked_at=? WHERE created_by_id=? AND used_at IS NULL AND revoked_at IS NULL`, now, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM auth_sessions WHERE user_id=?`, id); err != nil {
			return err
		}
		// the tokens must not come back when the account is enabled again
		rows, err := tx.Query(`SELECT id FROM api_tokens WHERE owner_id=? AND revoked_at IS NULL`, id)
		if err != nil {
			return err
		}
		for rows.Next() {
			var tid string
			if err := rows.Scan(&tid); err != nil {
				rows.Close()
				return err
			}
			tokenIDs = append(tokenIDs, tid)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE api_tokens SET revoked_at=? WHERE owner_id=? AND revoked_at IS NULL`, now, id); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if disabled {
		users := []string{id}
		for _, t := range tokenIDs {
			users = append(users, "token:"+t)
		}
		s.cancelUsers(users)
		if len(tokenIDs) > 0 && s.OnTokensRevoked != nil {
			s.OnTokensRevoked(tokenIDs)
		}
	}
	return nil
}

// CanLogIn reports whether an account can start a session: it exists, is not
// disabled and has a way in. A local account needs its password and, while
// local login is off, to be the break-glass admin; a provider account needs
// its linked identity and a usable provider. The lockout rule of rbac counts
// a Super admin only if this holds.
//
// A database that does not answer reads as "cannot": the callers (the lockout rule, tokens) then refuse. CanLogInErr
// tells the two apart.
func (s *Service) CanLogIn(id string) bool {
	ok, _ := s.CanLogInErr(id)
	return ok
}

// CanLogInErr is CanLogIn with the database error.
func (s *Service) CanLogInErr(id string) (bool, error) {
	var disabled int
	var hash, provider, ext, username string
	if err := s.db.DB.QueryRow(`SELECT disabled,password_hash,provider,external_id,username FROM users WHERE id=?`, id).Scan(&disabled, &hash, &provider, &ext, &username); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	if disabled != 0 {
		return false, nil
	}
	if provider == LocalProvider {
		if hash == "" {
			return false, nil
		}
		return s.localAllowed(id)
	}
	return ext != "" && s.ProviderUsable != nil && s.ProviderUsable(provider) && !(s.IdentityRefused != nil && s.IdentityRefused(id)), nil
}

// clearInitialPassword forgets the generated admin password: the flag that
// shows the banner and the file on disk.
func (s *Service) clearInitialPassword(u User) {
	if strings.EqualFold(u.Username, AdminUsername) {
		if err := s.db.SetSetting(keyInitial, "0"); err != nil { // only the banner stays: the password itself was replaced
			log.Printf("auth: cannot clear the initial-password flag: %v", err)
		}
		os.Remove(s.InitialPath())
	}
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// sameName says whether a typed name is the stored name as SQLite's NOCASE sees it: the same bytes, ASCII letters
// folded. The database's own collation may be wider (PostgreSQL: ICU level 2), and every decision made on a name
// (login, throttle keys, who is asked for a second factor) must see one rule on both.
func sameName(typed, stored string) bool {
	return asciiLower(typed) == asciiLower(stored)
}

func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

// LoginResult is the outcome of LoginWith. Device is the token the browser
// should keep (set after a success). Locks are the limits ("pair", "client",
// "device") that the failure just reached, each once per window, with the
// failures it took; the caller writes one audit row per lock. LockStarted
// names them, comma separated. RetryAfter is set when the username gate
// refused the attempt.
type LoginResult struct {
	Token       string
	User        User
	Device      string
	Locks       []Lock
	LockStarted string
	// Pending is the ticket of a login that still needs its second step (no session yet).
	Pending string
	// Stage is the stage of the new session (StageEnrol: only enrolment of a second factor is allowed).
	Stage      string
	RetryAfter time.Duration
}

// Login is LoginWith without a request context and without a device token.
func (s *Service) Login(client, username, password string) (string, User, error) {
	r, err := s.LoginWith(context.Background(), client, username, password, "")
	return r.Token, r.User, err
}

// LoginWith checks username and password for a client (an IP; IPv6 counts per
// /64) and returns a session token and the user. device is the device token
// the browser sent, if any. See Service for the throttling.
func (s *Service) LoginWith(ctx context.Context, client, username, password, device string) (LoginResult, error) {
	username = strings.TrimSpace(username)
	lower := strings.ToLower(username)
	var hash string
	var dis int
	var u User
	// One read: the account and its hash. A database that does not answer stops the login (503), it is neither a
	// wrong password nor counted against the client.
	var d int
	err := sql.ErrNoRows // a name the database cannot hold (NUL, invalid UTF-8) is an unknown name; it is not asked
	if store.Storable(username) {
		err = s.db.DB.QueryRow(`SELECT `+userCols+`,password_hash FROM users WHERE username=?`, username).Scan(&u.ID, &u.Username, &u.DisplayName, &d, &hash)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return LoginResult{}, err
	}
	if err == nil && !sameName(username, u.Username) {
		// PostgreSQL's nocase collation also equates invisible characters and full-width letters; SQLite's folds
		// ASCII only. A name that only the database takes for the account is not the account: the throttle keys
		// (from the typed name) would never meet the real name's counters.
		u, hash, err = User{}, "", sql.ErrNoRows
	}
	if err == nil {
		u.Disabled = d != 0
		dis = boolInt(u.Disabled)
	}
	trusted := err == nil && device != "" && s.validDevice(u.ID, hash, device)
	cl := ClientKey(client)
	keys := attemptKeys{client: "c:" + cl, pair: "p:" + lower + "\x00" + cl, user: "u:" + lower}
	if trusted {
		nonce, _, _ := strings.Cut(device, ".")
		keys = attemptKeys{device: "d:" + u.ID + "\x00" + nonce}
	}
	var res LoginResult
	rsv, ok, retry := s.attempt(keys)
	if !ok {
		res.RetryAfter = retry
		return res, ErrThrottled
	}
	good, err2 := s.check(ctx, hash, password, trusted)
	if err2 != nil {
		return res, err2
	}
	if good {
		allowed, err := s.localAllowed(u.ID)
		if err != nil { // local_login_off could not be read: the password is not enough, and nothing is counted
			s.refund(keys, rsv)
			return res, err
		}
		if !allowed {
			good = false // local login is off: the same answer as a wrong password
		}
	}
	if !good || dis != 0 {
		res.Locks = s.failed(keys)
		var kinds []string
		for _, l := range res.Locks {
			kinds = append(kinds, l.Kind)
		}
		res.LockStarted = strings.Join(kinds, ",")
		return res, ErrInvalid
	}
	s.succeeded(keys, rsv)
	has, err := s.HasSecondFactorErr(u.ID)
	if err != nil { // unknown is not "none": no session without knowing whether a second step is due
		return res, err
	}
	if has {
		// the password alone opens nothing: no session, no device token, no login time; the second step does
		res.User, res.Pending = u, s.newPending(u.ID, u.Username, hash, client)
		return res, nil
	}
	r, err := s.startSession(u, hash, SessionTTL)
	if errors.Is(err, ErrThrottled) { // the password was right: the account is starting sessions too fast
		res.RetryAfter = time.Minute
	}
	if err != nil {
		return res, err
	}
	res.Token, res.User, res.Device, res.Stage = r.Token, r.User, r.Device, r.Stage
	if trusted {
		res.Device = device // a trusted browser keeps its token
	}
	return res, nil
}

// takeLogin counts one session start of key (account and stage) and says whether it is within MaxLoginsPerMinute.
func (s *Service) takeLogin(key string, now time.Time) bool {
	s.lmu.Lock()
	defer s.lmu.Unlock()
	if s.logins == nil {
		s.logins = map[string][]time.Time{}
	}
	if len(s.logins) > MaxTracked { // every key's list is within a minute: drop the idle ones
		for k, l := range s.logins {
			if now.Sub(l[len(l)-1]) > time.Minute {
				delete(s.logins, k)
			}
		}
	}
	l := s.logins[key]
	for len(l) > 0 && now.Sub(l[0]) >= time.Minute {
		l = l[1:]
	}
	if len(l) >= MaxLoginsPerMinute {
		s.logins[key] = l
		return false
	}
	s.logins[key] = append(l, now)
	return true
}

// startSession opens a session for u (whose current password hash is hash),
// records the login time and makes a device token bound to that hash. An
// account that must have a second factor and has none gets an enrolment-only
// session (and no device token).
func (s *Service) startSession(u User, hash string, ttl time.Duration) (LoginResult, error) {
	stage := StageFull
	if s.TwoFactorRequired != nil {
		req, err := s.TwoFactorRequired(u.ID)
		if err != nil {
			return LoginResult{}, err
		}
		if req {
			has, err := s.HasSecondFactorErr(u.ID)
			if err != nil {
				return LoginResult{}, err
			}
			if !has {
				stage = StageEnrol
			}
		}
	}
	method := "password"
	if hash == "" {
		method = "provider"
	}
	return s.startSessionChecked(u, hash, ttl, method, stage, needNoSecond)
}

// startSessionStage is a session whose caller checks nothing about the second factors (a test, a hand-made
// session): see startSessionChecked. A second step, a promotion and a passkey login use startSessionChecked with the
// factor they used.
func (s *Service) startSessionStage(u User, hash string, ttl time.Duration, method, stage string) (LoginResult, error) {
	return s.startSessionChecked(u, hash, ttl, method, stage, needNothing)
}

// sessionNeed is what the account must still have when a session is inserted.
type sessionNeed int

const (
	needNothing      sessionNeed = iota // no condition on the second factors
	needNoSecond                        // a login without a second step: no confirmed second factor
	needAnySecond                       // a second step or a promotion: an authenticator app or a passkey
	needTOTP                            // the second step was an authenticator code
	needPasskey                         // the second step was a passkey
	needPasskeyLogin                    // a login with a passkey alone: passkey login on and a passkey
)

// secondNeedOf is the factor a second step used, read from its method ("password+totp", "password+recovery",
// "password+passkey"). A recovery code belongs to whichever factor the account has.
func secondNeedOf(method string) sessionNeed {
	switch {
	case strings.HasSuffix(method, "+totp"):
		return needTOTP
	case strings.HasSuffix(method, "+passkey"):
		return needPasskey
	}
	return needAnySecond
}

// startSessionChecked inserts the session only while the account is still what the caller checked: enabled, with
// the password hash that was compared (a provider account has none), and still with (need) or without (a login that
// had no second step) the second factor the login used. Else the credentials changed while the login ran (a password
// change, a reset, a two-factor reset or enrolment), and it is refused like a wrong password (ErrInvalid).
//
// It is one statement, so on SQLite, which runs one writer at a time, nothing can change in between. On PostgreSQL
// (READ COMMITTED) the conditions see the database as it was when the statement began, and the statement takes no
// lock on the user row: a change that commits within the statement's own run (milliseconds) can still slip through,
// and the session it leaves is one the change's own "end all sessions" may have missed. Closing that needs a row lock
// (SELECT ... FOR UPDATE on the user, which SQLite does not have) in this insert and in every change of a credential;
// it is not built (see the report of the access package, round 2).
func (s *Service) startSessionChecked(u User, hash string, ttl time.Duration, method, stage string, need sessionNeed) (LoginResult, error) {
	var res LoginResult
	if !s.takeLogin(u.ID+"\x00"+stage, s.Now()) {
		return res, ErrThrottled
	}
	tok, err := randomString(32)
	if err != nil {
		return res, err
	}
	nonce, err := randomString(12)
	if err != nil {
		return res, err
	}
	sid, err := randomString(9)
	if err != nil {
		return res, err
	}
	if stage == StageEnrol && ttl > EnrolTTL {
		ttl = EnrolTTL
	}
	now := s.Now()
	fresh := store.Time(now)                                                        // every login proves the person just now: a password, a second factor, a passkey or the provider
	s.db.DB.Exec(`DELETE FROM auth_sessions WHERE expires_at < ?`, store.Time(now)) // housekeeping: expired rows are never read as live
	q := `INSERT INTO auth_sessions(token_hash, created_at, expires_at, user_id, stage, fresh_at, sid, method)
		SELECT CAST(? AS TEXT), CAST(? AS TEXT), CAST(? AS TEXT), CAST(? AS TEXT), CAST(? AS TEXT), CAST(? AS TEXT), CAST(? AS TEXT), CAST(? AS TEXT)
		WHERE EXISTS (SELECT 1 FROM users WHERE id=? AND password_hash=? AND disabled=0)`
	args := []any{hashToken(tok), store.Time(now), store.Time(now.Add(ttl)), u.ID, stage, fresh, sid, method, u.ID, hash}
	const hasTOTP, hasPasskey = `EXISTS (SELECT 1 FROM totp WHERE user_id=? AND confirmed=1)`, `EXISTS (SELECT 1 FROM passkeys WHERE user_id=?)`
	switch need {
	case needNoSecond:
		q += ` AND NOT ` + hasTOTP + ` AND NOT ` + hasPasskey
		args = append(args, u.ID, u.ID)
	case needAnySecond:
		q += ` AND (` + hasTOTP + ` OR ` + hasPasskey + `)`
		args = append(args, u.ID, u.ID)
	case needTOTP:
		q += ` AND ` + hasTOTP
		args = append(args, u.ID)
	case needPasskey:
		q += ` AND ` + hasPasskey
		args = append(args, u.ID)
	case needPasskeyLogin:
		q += ` AND ` + hasPasskey + ` AND EXISTS (SELECT 1 FROM users WHERE id=? AND passkey_login=1)`
		args = append(args, u.ID, u.ID)
	}
	ins, err := s.db.DB.Exec(q, args...)
	if err != nil {
		return res, err
	}
	if n, err := ins.RowsAffected(); err == nil && n != 1 {
		return res, ErrInvalid
	}
	// at most MaxSessionsPerAccount live sessions of a stage: the oldest end, the one just made never does. Counted per
	// stage, so logins that know only the password never push out a session that passed everything.
	if _, err := s.db.DB.Exec(`DELETE FROM auth_sessions WHERE user_id=? AND stage=? AND token_hash<>? AND token_hash NOT IN
		(SELECT token_hash FROM auth_sessions WHERE user_id=? AND stage=? AND token_hash<>? ORDER BY created_at DESC, token_hash LIMIT ?)`,
		u.ID, stage, hashToken(tok), u.ID, stage, hashToken(tok), MaxSessionsPerAccount-1); err != nil {
		log.Printf("auth: cannot end the oldest sessions of an account: %v", err)
	}
	s.db.DB.Exec(`UPDATE users SET last_login_at=? WHERE id=?`, store.Time(now), u.ID) // shown in the user list only
	res.Token, res.User, res.Stage = tok, u, stage
	if stage == StageFull {
		res.Device = s.deviceToken(u.ID, hash, nonce)
	}
	return res, nil
}

// UserOf returns the user of a live session token. A database that does not answer reads as "no session" (the
// request is refused); the API uses UserOfErr to answer 503 instead of 401, so the UI does not log the person out.
func (s *Service) UserOf(token string) (User, bool) {
	u, ok, _ := s.UserOfErr(token)
	return u, ok
}

// UserOfErr is UserOf that tells a missing session from a database that did not answer.
func (s *Service) UserOfErr(token string) (User, bool, error) {
	if token == "" {
		return User{}, false, nil
	}
	var u User
	var d int
	var provider string
	err := s.db.DB.QueryRow(`SELECT u.id,u.username,u.display_name,u.disabled,u.provider FROM auth_sessions a JOIN users u ON u.id=a.user_id
		WHERE a.token_hash=? AND a.expires_at>? AND u.disabled=0`, hashToken(token), store.Time(s.Now())).Scan(&u.ID, &u.Username, &u.DisplayName, &d, &provider)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return User{}, false, nil
		}
		return User{}, false, err
	}
	// a provider account counts only while its provider is usable: a session minted in a race with disabling or
	// deleting the provider, or after the public URL was removed, does not work
	if provider != LocalProvider && (s.ProviderUsable == nil || !s.ProviderUsable(provider)) {
		return User{}, false, nil
	}
	return u, true, nil
}

// Valid reports whether a session token is live (and its user enabled).
func (s *Service) Valid(token string) bool {
	_, ok := s.UserOf(token)
	return ok
}

// Watch is WatchErr without the error: a database that does not answer reads as "not a live session".
func (s *Service) Watch(parent context.Context, token string) (ctx context.Context, release func(), ok bool) {
	ctx, release, ok, _ = s.WatchErr(parent, token)
	return ctx, release, ok
}

// WatchErr returns a context derived from parent that is cancelled when the
// session is revoked (Logout, ChangePassword ending other sessions) or
// reaches its expiry. ok is false when the token is not a live session; err is
// the database not answering (then ok is false too, and the session may be fine). The
// caller must call release when the request is done.
func (s *Service) WatchErr(parent context.Context, token string) (ctx context.Context, release func(), ok bool, err error) {
	if token == "" {
		return parent, func() {}, false, nil
	}
	h := hashToken(token)
	var exp, uid string
	if err := s.db.DB.QueryRow(`SELECT expires_at,user_id FROM auth_sessions WHERE token_hash=?`, h).Scan(&exp, &uid); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			err = nil
		}
		return parent, func() {}, false, err
	}
	deadline := store.ParseTime(exp)
	if !deadline.After(s.Now()) {
		return parent, func() {}, false, nil
	}
	ctx, cancel := context.WithCancel(parent)
	w := &watcher{cancel: cancel, user: uid}
	s.wmu.Lock()
	if s.watchers[h] == nil {
		s.watchers[h] = map[*watcher]struct{}{}
	}
	s.watchers[h][w] = struct{}{}
	s.wmu.Unlock()
	timer := time.AfterFunc(deadline.Sub(s.Now()), cancel)
	release = func() {
		timer.Stop()
		s.wmu.Lock()
		delete(s.watchers[h], w)
		if len(s.watchers[h]) == 0 {
			delete(s.watchers, h)
		}
		s.wmu.Unlock()
		cancel()
	}
	// A revoke between the lookup and the registration must not be missed.
	_, valid, err := s.UserOfErr(token)
	if err != nil {
		release()
		return parent, func() {}, false, err
	}
	if !valid {
		cancel()
		return ctx, release, false, nil
	}
	return ctx, release, true, nil
}

// revoke cancels the watchers of every session except keep ("" = none; one
// token hash).
func (s *Service) revoke(except string) {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	for h, ws := range s.watchers {
		if h == except {
			continue
		}
		for w := range ws {
			w.cancel()
		}
	}
}

// RevokeUsers ends every session of the given users and cancels their open
// streams (disabled, roles or bindings changed, a tag they depend on moved).
//
// The open streams are cancelled whatever the database does; if a session row could not be deleted the first error
// comes back, and the caller must not report the sessions as ended.
func (s *Service) RevokeUsers(ids ...string) error {
	var first error
	for _, id := range ids {
		if _, err := s.db.DB.Exec(`DELETE FROM auth_sessions WHERE user_id=?`, id); err != nil && first == nil {
			first = err
		}
	}
	s.cancelUsers(ids)
	return first
}

// cancelUsers cancels the open streams of the given users (the session rows are deleted by the caller).
func (s *Service) cancelUsers(ids []string) {
	set := map[string]bool{}
	for _, id := range ids {
		set[id] = true
	}
	s.wmu.Lock()
	for _, ws := range s.watchers {
		for w := range ws {
			if set[w.user] || w.owner != "" && set[w.owner] {
				w.cancel()
			}
		}
	}
	s.wmu.Unlock()
}

// Logout ends a session. The error is the database not answering: the session then still lives, and the caller
// says so.
func (s *Service) Logout(token string) error {
	_, err := s.db.DB.Exec(`DELETE FROM auth_sessions WHERE token_hash=?`, hashToken(token))
	s.wmu.Lock()
	for w := range s.watchers[hashToken(token)] {
		w.cancel()
	}
	s.wmu.Unlock()
	return err
}

// ChangePassword sets a new password for the session's user if current is
// right, ends the user's other sessions and, for the admin, removes the
// initial password file. The new password retires every device token, so it
// returns a fresh one for the caller's browser (the handler sets it): the
// owner stays trusted. The user's API tokens end too (ChangePasswordCounted says how many).
func (s *Service) ChangePassword(token, current, next string) (device string, err error) {
	device, _, err = s.ChangePasswordCounted(token, current, next)
	return device, err
}

// ChangePasswordCounted is ChangePassword that also returns how many API tokens of the user it revoked.
func (s *Service) ChangePasswordCounted(token, current, next string) (device string, revoked int, err error) {
	if len(next) < MinPasswordLen {
		return "", 0, ErrWeak
	}
	if len(next) > MaxPasswordLen {
		return "", 0, ErrTooLong
	}
	u, ok := s.UserOf(token)
	if !ok {
		return "", 0, ErrInvalid
	}
	if cur, found, err := s.userProviderErr(u.ID); err != nil {
		return "", 0, err
	} else if !found || cur != LocalProvider {
		return "", 0, ErrProviderUser
	}
	// guessing the current password with a stolen cookie is limited like a login
	guess := "w:" + u.ID
	if _, ok, _ := s.attempt(attemptKeys{device: guess}); !ok {
		return "", 0, ErrThrottled
	}
	hash, err := s.passwordHash(u.ID)
	if err != nil {
		return "", 0, err
	}
	if good, err := s.check(context.Background(), hash, current, true); err != nil {
		return "", 0, err
	} else if !good {
		return "", 0, ErrInvalid
	}
	s.forget(guess)
	h, err := bcrypt.GenerateFromPassword([]byte(next), s.Cost)
	if err != nil {
		return "", 0, err
	}
	// only against the hash that was compared: a reset link, an administrator or another change that got in between
	// wins, and this change then does nothing (no session or token is ended, no device token is made)
	res, err := s.db.DB.Exec(`UPDATE users SET password_hash=? WHERE id=? AND password_hash=?`, string(h), u.ID, hash)
	if err != nil {
		return "", 0, err
	}
	if n, err := res.RowsAffected(); err == nil && n != 1 {
		return "", 0, ErrInvalid
	}
	nonce, err := randomString(12)
	if err != nil {
		return "", 0, err
	}
	device = s.deviceToken(u.ID, string(h), nonce)
	_, delErr := s.db.DB.Exec(`DELETE FROM auth_sessions WHERE user_id=? AND token_hash<>?`, u.ID, hashToken(token))
	keep := hashToken(token)
	s.wmu.Lock()
	for hh, ws := range s.watchers {
		if hh == keep {
			continue
		}
		for w := range ws {
			if w.user == u.ID {
				w.cancel()
			}
		}
	}
	s.wmu.Unlock()
	s.clearInitialPassword(u)
	// the API tokens were made with the old password's trust: they end too, and the answer says how many
	n, tokErr := s.revokeTokensOfOwnerN(u.ID)
	// the password is changed; if the other sessions or tokens could not be ended the person is told, and ends them from the lists
	if delErr == nil {
		delErr = tokErr
	}
	return device, n, delErr
}

// ConstantTimeEqual compares two strings in constant time.
func ConstantTimeEqual(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func (s *Service) userProvider(id string) (string, bool) {
	p, found, _ := s.userProviderErr(id)
	return p, found
}

// userProviderErr is userProvider that tells a missing account from a database that did not answer.
func (s *Service) userProviderErr(id string) (string, bool, error) {
	var p string
	err := s.db.DB.QueryRow(`SELECT provider FROM users WHERE id=?`, id).Scan(&p)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return p, err == nil, err
}
