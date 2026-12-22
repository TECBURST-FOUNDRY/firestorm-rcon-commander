// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package auth

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/textsafe"
)

// Status of an account in the user list.
const (
	StatusActive   = "active"
	StatusDisabled = "disabled"
	StatusInvited  = "invited" // no password yet
)

// MaxDisplayName is the longest display name in characters.
const MaxDisplayName = 64

// UserInfo is a row of the user list.
type UserInfo struct {
	User
	Status        string
	Provider      string
	CreatedAt     time.Time
	LastLoginAt   time.Time // zero = never
	PendingInvite *Invite
}

// ValidatePassword applies the one password rule: 12 to 72 bytes.
func ValidatePassword(pw string) error {
	switch {
	case len(pw) < MinPasswordLen:
		return ErrWeak
	case len(pw) > MaxPasswordLen:
		return ErrTooLong
	}
	return nil
}

func validDisplayName(n string) bool {
	return utf8.RuneCountInString(n) <= MaxDisplayName && textsafe.Plain(n)
}

// CheckDisplayName says whether a display name is acceptable (empty: the user
// name is used), so a request can be validated before anything is applied.
func CheckDisplayName(n string) error {
	if !validDisplayName(strings.TrimSpace(n)) {
		return ErrUsername
	}
	return nil
}

// hashPassword hashes a password within the bcrypt slots (a burst cannot use
// all CPUs); the wait ends with ctx.
func (s *Service) hashPassword(ctx context.Context, pw string) (string, error) {
	select {
	case s.slots <- struct{}{}:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	defer func() { <-s.slots }()
	h, err := bcrypt.GenerateFromPassword([]byte(pw), s.Cost)
	return string(h), err
}

// CreateInvitedUser adds a local account without a password: it cannot log
// in until an invite is accepted.
func (s *Service) CreateInvitedUser(username, displayName string) (User, error) {
	username = strings.TrimSpace(username)
	displayName = strings.TrimSpace(displayName)
	if !validDisplayName(displayName) || IsAdminName(username) {
		return User{}, ErrUsername
	}
	return s.insertUser(s.db.DB, username, displayName, "")
}

// ListUsers returns every account, ordered by name.
func (s *Service) ListUsers() ([]UserInfo, error) {
	pending, err := s.pendingInvites()
	if err != nil {
		return nil, err
	}
	rows, err := s.db.DB.Query(`SELECT id,username,display_name,disabled,CASE WHEN password_hash='' THEN 1 ELSE 0 END,provider,created_at,last_login_at FROM users ORDER BY username COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []UserInfo{}
	for rows.Next() {
		var u UserInfo
		var dis, nohash int
		var created, last string
		if err := rows.Scan(&u.ID, &u.Username, &u.DisplayName, &dis, &nohash, &u.Provider, &created, &last); err != nil {
			return nil, err
		}
		u.Disabled = dis != 0
		u.CreatedAt, u.LastLoginAt = store.ParseTime(created), store.ParseTime(last)
		switch {
		case u.Disabled:
			u.Status = StatusDisabled
		case nohash != 0 && u.Provider == "local":
			u.Status = StatusInvited
		default:
			u.Status = StatusActive
		}
		if inv, ok := pending[u.ID]; ok {
			u.PendingInvite = &inv
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// Rename changes the display name.
func (s *Service) Rename(id, displayName string) error {
	displayName = strings.TrimSpace(displayName)
	if !validDisplayName(displayName) {
		return ErrUsername
	}
	u, ok, err := s.UserByIDErr(id)
	if err != nil {
		return err
	}
	if !ok {
		return ErrUsername
	}
	if displayName == "" {
		displayName = u.Username
	}
	_, err = s.db.DB.Exec(`UPDATE users SET display_name=? WHERE id=?`, displayName, id)
	return err
}

// DeleteUser removes an account with its sessions and invites (its bindings
// belong to rbac). Audit rows and ban records keep the name as text.
func (s *Service) DeleteUser(id string) error {
	if _, ok, err := s.UserByIDErr(id); err != nil {
		return err
	} else if !ok {
		return ErrUsername
	}
	if err := s.RevokeUsers(id); err != nil {
		return err
	}
	if err := s.revokeTokensOfOwner(id); err != nil {
		return err
	}
	if err := s.RevokeInvitesBy(id); err != nil { // links it made die with it
		return err
	}
	tx, err := s.db.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{`DELETE FROM invites WHERE user_id=?`, `DELETE FROM identities WHERE user_id=?`, `DELETE FROM totp WHERE user_id=?`,
		`DELETE FROM recovery_codes WHERE user_id=?`, `DELETE FROM passkeys WHERE user_id=?`, `DELETE FROM users WHERE id=?`} {
		if _, err := tx.Exec(q, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}
