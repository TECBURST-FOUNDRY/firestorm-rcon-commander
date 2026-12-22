// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package auth

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

// The recovery commands of the program (-restore-admin, -enable-local-login) act on the database directly: they are
// the way back in when the UI cannot be reached. They never need the running commander and work on both databases.

// RestoreAdmin gives the local account "admin" its Super admin binding (scope all) back if it has none, and
// enables the account. It returns whether a binding was added and whether the account was disabled before.
func RestoreAdmin(db *store.Store, now time.Time) (bindingAdded, wasDisabled bool, err error) {
	tx, err := db.DB.Begin()
	if err != nil {
		return false, false, err
	}
	defer tx.Rollback()
	var id string
	var disabled int
	err = tx.QueryRow(`SELECT id,disabled FROM users WHERE username=? AND provider=?`, AdminUsername, LocalProvider).Scan(&id, &disabled)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, fmt.Errorf("there is no local account named %s: nothing to restore", AdminUsername)
	}
	if err != nil {
		return false, false, err
	}
	subject := "user:" + id
	res, err := tx.Exec(`INSERT INTO bindings(role_id,subject,scope_kind,scope_values,created_at)
		SELECT 'super_admin',?,'all','[]',? WHERE NOT EXISTS (SELECT 1 FROM bindings WHERE role_id='super_admin' AND subject=? AND scope_kind='all')`,
		subject, store.Time(now), subject)
	if err != nil {
		return false, false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, false, err
	}
	if _, err := tx.Exec(`UPDATE users SET disabled=0 WHERE id=?`, id); err != nil {
		return false, false, err
	}
	return n == 1, disabled != 0, tx.Commit()
}

// EnableLocalLogin switches password login back on (the setting the UI and the config file also write).
func EnableLocalLogin(db *store.Store) error { return db.SetSetting(keyLocalOff, "0") }
