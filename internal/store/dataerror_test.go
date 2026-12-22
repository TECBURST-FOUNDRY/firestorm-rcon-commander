// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package store

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

// Review 2, F5: only an error that says the data is wrong (SQLSTATE class 22 and 23) is a data error. A database
// that is read-only after a failover (25006), a serialisation failure (40001), a deadlock (40P01) or a full disk
// (53100) is not: the row waits and is written later.
func TestIsDataError(t *testing.T) {
	for code, want := range map[string]bool{
		"22021": true, "22P05": true, "22001": true, "23505": true, "23502": true, "23514": true, "54000": true,
		"25006": false, "40001": false, "40P01": false, "53100": false, "08006": false, "57P01": false, "55P03": false, "42P01": false,
	} {
		err := fmt.Errorf("wrapped: %w", &pgconn.PgError{Code: code})
		if got := IsDataError(err); got != want {
			t.Errorf("SQLSTATE %s: IsDataError = %v, want %v", code, got, want)
		}
	}
	if IsDataError(nil) || IsDataError(errors.New("disk I/O error")) || IsDataError(ErrUnavailable) {
		t.Error("an error that is no data error was taken for one")
	}
}

// On SQLite a violated constraint is a data error.
func TestIsDataErrorOnSQLite(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	st.DB.Exec(`INSERT INTO settings(key,value) VALUES('k','x')`)
	_, err = st.DB.Exec(`INSERT INTO settings(key,value) VALUES('k','y')`)
	if err == nil || !IsDataError(err) {
		t.Errorf("unique violation: %v, IsDataError %v", err, IsDataError(err))
	}
	if _, err := st.DB.Exec(`SELECT * FROM no_such_table`); IsDataError(err) {
		t.Errorf("a wrong statement is no data error: %v", err)
	}
}
