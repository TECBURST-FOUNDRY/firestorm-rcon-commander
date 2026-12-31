// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package fleet

import (
	"context"
	"log"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/secretbox"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

// The RCON password of a server is stored sealed in servers.password_enc. servers.password is the clear value of
// versions before schema 14: SealPasswords empties it, and nothing else reads or writes it. Two columns, so that an
// old password that looks like a sealed one is never mistaken for it.

// KeyFile is the key file of the RCON passwords in the data directory (mode 0600); no other secret uses it.
const KeyFile = "server-password-key"

// NewBox loads or creates the key in dir.
func NewBox(dir string) (*secretbox.Box, error) { return secretbox.New(dir, KeyFile) }

func passwordAAD(serverID string) string { return "server:" + serverID + ":rcon_password" }

// sealPassword is the value of password_enc ("" for a server with a password file).
func sealPassword(box *secretbox.Box, id, password string) (string, error) {
	if password == "" {
		return "", nil
	}
	return box.Seal(password, passwordAAD(id))
}

// SealPasswords seals the clear passwords an older version left, all of them in one transaction, and then has the
// database file forget them. It does nothing once that is done, and picks up where an interrupted start left off. box
// is asked for the key only when there is something to seal.
func SealPasswords(ctx context.Context, st *store.Store, box func() (*secretbox.Box, error)) error {
	var clear int
	if err := st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM servers WHERE password <> ''`).Scan(&clear); err != nil {
		return err
	}
	if clear > 0 {
		b, err := box()
		if err != nil {
			return err
		}
		n, err := sealAll(ctx, st, b)
		if err != nil {
			return err
		}
		log.Printf("fleet: sealed the stored RCON passwords of %d server(s) with the key file %s; older backups still hold them in clear text (docs/database.md)", n, KeyFile)
	}
	st.EraseOldPasswords(ctx)
	return nil
}

func sealAll(ctx context.Context, st *store.Store, box *secretbox.Box) (int, error) {
	tx, err := st.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT id,password FROM servers WHERE password <> ''`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	old := map[string]string{}
	for rows.Next() {
		var id, pw string
		if err := rows.Scan(&id, &pw); err != nil {
			return 0, err
		}
		old[id] = pw
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	rows.Close() // PostgreSQL runs one statement at a time on a connection
	for id, pw := range old {
		enc, err := sealPassword(box, id, pw)
		if err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE servers SET password_enc=?, password='' WHERE id=?`, enc, id); err != nil {
			return 0, err
		}
	}
	if err := store.MarkOldPasswords(ctx, tx); err != nil {
		return 0, err
	}
	return len(old), tx.Commit()
}
