// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package auth

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

// SetupFile is the file name of the one-time setup code in the data directory.
const SetupFile = "setup-code"

// Errors of the first-run setup.
var (
	ErrSetupClosed = errors.New("auth: setup closed")
	ErrSetupCode   = errors.New("auth: wrong setup code")
)

// setupAlphabet has no 0, 1, I, L or O (they are read wrong).
const setupAlphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"

// SetupPath is where the setup code is written.
func (s *Service) SetupPath() string { return filepath.Join(s.dataDir, SetupFile) }

func normalizeCode(c string) string {
	return strings.ToUpper(strings.NewReplacer("-", "", " ", "", "\n", "", "\r", "").Replace(c))
}

func formatCode(c string) string {
	var parts []string
	for len(c) > 5 {
		parts, c = append(parts, c[:5]), c[5:]
	}
	return strings.Join(append(parts, c), "-")
}

// MinChosenCodeLen is the shortest setup code an operator may choose (after normalising: no dashes or spaces, upper
// case). A generated one has 20.
const MinChosenCodeLen = 16

// ErrChosenCodeShort is returned for a chosen setup code that is too short.
var ErrChosenCodeShort = fmt.Errorf("the setup code must have at least %d characters (letters and digits; dashes and spaces do not count)", MinChosenCodeLen)

// MinChosenCodeDistinct is how many different characters a chosen setup code must have (after normalising): a code
// like ABABABABABABABAB has the length and almost no strength.
const MinChosenCodeDistinct = 8

// ErrChosenCodeWeak is returned for a chosen setup code of too few different characters. It is also an
// ErrChosenCodeShort, so a caller that reports the short code reports this one the same way.
var ErrChosenCodeWeak error = weakCodeError{}

type weakCodeError struct{}

func (weakCodeError) Error() string {
	return fmt.Sprintf("the setup code needs at least %d different characters: use a generated one (the program makes one when you give none; or openssl rand -hex 12)", MinChosenCodeDistinct)
}
func (weakCodeError) Is(target error) bool { return target == ErrChosenCodeShort }

func distinctChars(c string) int {
	seen := map[rune]bool{}
	for _, r := range c {
		seen[r] = true
	}
	return len(seen)
}

// SetupCode is the generated code in the form it is read aloud (groups of five), or "" when none is open or the
// operator chose it (it is never written anywhere, so the program does not know a form to show). It is for the
// terminal window of a first start only; it must never reach a log.
func (s *Service) SetupCode() string {
	s.setupMu.Lock()
	defer s.setupMu.Unlock()
	if s.setupCode == "" || s.setupChosen {
		return ""
	}
	return formatCode(s.setupCode)
}

// SetupChosen reports whether the open setup uses a code the operator chose.
func (s *Service) SetupChosen() bool {
	s.setupMu.Lock()
	defer s.setupMu.Unlock()
	return s.setupCode != "" && s.setupChosen
}

// openSetup uses the chosen code if there is one, else reads the code of an earlier start, or makes and writes one
// (mode 600): 20 characters, about 99 bits.
func (s *Service) openSetup(chosen string) error {
	if chosen != "" {
		c := normalizeCode(chosen)
		if len(c) < MinChosenCodeLen {
			return ErrChosenCodeShort
		}
		if distinctChars(c) < MinChosenCodeDistinct {
			return ErrChosenCodeWeak
		}
		s.setupCode, s.setupChosen = c, true
		return nil
	}
	if b, err := os.ReadFile(s.SetupPath()); err == nil {
		if c := normalizeCode(string(b)); len(c) == 20 {
			s.privateSetupFile()
			s.setupCode = c
			return nil
		}
	}
	var raw [20]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return err
	}
	var sb strings.Builder
	for _, b := range raw {
		sb.WriteByte(setupAlphabet[int(b)%len(setupAlphabet)]) // 256 % 31 skews by under 1 bit in 20 chars: fine for a one-time code
	}
	if err := os.WriteFile(s.SetupPath(), []byte(formatCode(sb.String())+"\n"), 0o600); err != nil {
		return err
	}
	s.privateSetupFile()
	s.setupCode = sb.String()
	return nil
}

// privateSetupFile takes the rights of others from a code file that was there before.
func (s *Service) privateSetupFile() {
	if err := os.Chmod(s.SetupPath(), 0o600); err != nil {
		log.Printf("auth: other accounts on this computer may be able to read the setup code: %v", err)
	}
}

// SetupOpen reports whether the first-run setup can still be done: a setup
// code exists and no user does (an account of any kind closes it: an install of an older version that has only
// provider accounts keeps working as before the update; while it is open a provider login is refused).
//
// A database that does not answer reads as "closed": the careful answer (an open setup lets whoever holds the code
// create the first Super admin, which is wrong when users exist that cannot be seen). SetupOpenErr tells the two
// apart, so the API can answer 503.
func (s *Service) SetupOpen() bool {
	open, _ := s.SetupOpenErr()
	return open
}

// SetupOpenErr is SetupOpen with the database error.
func (s *Service) SetupOpenErr() (bool, error) {
	s.setupMu.Lock()
	defer s.setupMu.Unlock()
	return s.setupOpenLocked()
}

func (s *Service) setupOpenLocked() (bool, error) {
	if s.setupCode == "" {
		return false, nil
	}
	var n int
	if err := s.db.DB.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n); err != nil {
		return false, err
	}
	return n == 0, nil
}

// CompleteSetup checks the code and creates the first Super admin (scope all),
// deletes the code and logs the user in. Wrong code, closed setup and
// invalid input leave everything as it was.
func (s *Service) CompleteSetup(code, username, displayName, password string) (LoginResult, error) {
	var res LoginResult
	s.setupMu.Lock()
	defer s.setupMu.Unlock()
	open, err := s.setupOpenLocked()
	if err != nil {
		return res, err
	}
	if !open {
		return res, ErrSetupClosed
	}
	if !ConstantTimeEqual(normalizeCode(code), s.setupCode) {
		return res, ErrSetupCode
	}
	username, displayName = strings.TrimSpace(username), strings.TrimSpace(displayName)
	if err := validUsername(username); err != nil {
		return res, err
	}
	if !validDisplayName(displayName) {
		return res, ErrUsername
	}
	if err := ValidatePassword(password); err != nil {
		return res, err
	}
	hash, err := s.hashPassword(context.Background(), password)
	if err != nil {
		return res, err
	}
	tx, err := s.db.DB.Begin()
	if err != nil {
		return res, err
	}
	defer tx.Rollback()
	u, err := s.insertUser(tx, username, displayName, hash)
	if err != nil {
		return res, err
	}
	if _, err := tx.Exec(`INSERT INTO bindings(role_id,subject,scope_kind,scope_values,created_at) VALUES('super_admin',?,'all','[]',?)`,
		"user:"+u.ID, store.Time(s.Now())); err != nil {
		return res, err
	}
	// the account of the first-run setup is the break-glass account, whatever its name: settings.localLogin: false in
	// the file before any account existed must not lock out the first administrator (issue #91). Written with the
	// account, so a failure leaves no account without the mark and no "done" flag without the id.
	if _, err := tx.Exec(upsertSetting, keyBreakGlass, u.ID); err != nil {
		return res, err
	}
	if _, err := tx.Exec(upsertSetting, keyBreakGlassDone, "1"); err != nil {
		return res, err
	}
	if err := tx.Commit(); err != nil {
		return res, err
	}
	_ = os.Remove(s.SetupPath())
	s.setupCode, s.setupChosen = "", false
	return s.startSession(u, hash, SessionTTL)
}
