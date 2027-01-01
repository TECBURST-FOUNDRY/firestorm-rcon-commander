// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/auth"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/fleet"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/idp"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/keyfile"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/privacy"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/secretbox"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

// Timings of the PostgreSQL start (docs/database.md).
var (
	// dbWait is how long the start waits for a database that is not there yet (Compose starts both at once).
	dbWait = 60 * time.Second
	// lockWait is how long the start waits for an old commander to let go of the database.
	lockWait = 30 * time.Second
)

// databaseURL returns the PostgreSQL URL, or "" for SQLite. The URL is a secret: it comes from the environment
// (PANEL_DATABASE_URL) or from a file (-database-url-file, PANEL_DATABASE_URL_FILE), never from a flag (the process
// list shows flags), and no message of this program holds it. Both is an error.
func databaseURL(file string) (string, error) {
	fromEnv := strings.TrimSpace(os.Getenv("PANEL_DATABASE_URL"))
	if fromEnv != "" && file != "" {
		return "", errors.New("PANEL_DATABASE_URL and -database-url-file are both set: use one of them")
	}
	if file == "" {
		return fromEnv, nil
	}
	b, err := os.ReadFile(file)
	if err != nil {
		var pe *os.PathError
		if errors.As(err, &pe) {
			err = pe.Err
		}
		return "", fmt.Errorf("database-url-file %s: %w", file, err)
	}
	u := strings.TrimSpace(string(b))
	if u == "" {
		return "", fmt.Errorf("database-url-file %s is empty", file)
	}
	return u, nil
}

// takeDatabaseURL is databaseURL that also removes PANEL_DATABASE_URL from the environment of the process: the
// commands the commander starts (an update command, systemctl) inherit the environment, and the URL holds a password.
func takeDatabaseURL(file string) (string, error) {
	u, err := databaseURL(file)
	if err == nil {
		_ = os.Unsetenv("PANEL_DATABASE_URL")
	}
	return u, err
}

// keyFiles says per key file what a new key loses and how to tell that the database holds values sealed with it
// (store.KeyGuard, and the copy, which stores the check values of the files it is given).
var keyFiles = map[string]store.KeyInfo{
	auth.MFAKeyFile: {
		Lost:   "every second-factor secret (authenticator apps) becomes unreadable, so those accounts cannot pass their second step and must be reset (-reset-two-factor) and enrol again",
		Sealed: `SELECT CASE WHEN EXISTS (SELECT 1 FROM totp) THEN 1 ELSE 0 END`,
	},
	idp.KeyFile: {
		Lost:   "the client secrets of the login providers become unreadable (enter them again) and so do the stored refresh tokens (people log in again)",
		Sealed: `SELECT CASE WHEN EXISTS (SELECT 1 FROM providers WHERE secret_enc <> '') OR EXISTS (SELECT 1 FROM identities WHERE refresh_enc <> '') THEN 1 ELSE 0 END`,
	},
	fleet.KeyFile: {
		Lost:   "the stored RCON passwords of the game servers become unreadable: those servers stay offline until their password is entered again",
		Sealed: `SELECT CASE WHEN EXISTS (SELECT 1 FROM servers WHERE password_enc <> '') THEN 1 ELSE 0 END`,
	},
	privacy.KeyFile: {
		Lost: "the opaque keys of players change: bans made through such a key and links people hold stop matching",
	},
}

// checkServerPasswordKey refuses a missing key file of the RCON passwords on both databases while passwords are sealed
// with it (SQLite has no key guard); with acceptNew a new one may be made. It runs before any key file is loaded: a
// refused start must not leave new keys, or restoring the file it names would not be enough.
func checkServerPasswordKey(st *store.Store, dataDir string, acceptNew bool) error {
	if err := st.MissingKey(dataDir, fleet.KeyFile, keyFiles); err != nil {
		if km := (*store.KeyMismatchError)(nil); !acceptNew || !errors.As(err, &km) {
			return err
		}
		log.Printf("key file %s: a new key is made (-accept-new-keys); %s", fleet.KeyFile, keyFiles[fleet.KeyFile].Lost)
	}
	return nil
}

type openOptions struct {
	// lock takes the one-commander-per-database lock (the data folder on SQLite, the database on PostgreSQL); the recovery commands do not.
	lock          bool
	acceptNewKeys bool
	lost          func(error)
}

// openDatabase opens the configured database: SQLite in the data directory (url ""), else PostgreSQL. It logs which one.
func openDatabase(ctx context.Context, dataDir, url string, o openOptions) (*store.Store, error) {
	if url == "" {
		open := store.Open
		if o.lock { // one commander per data folder; the recovery commands run beside none
			open = store.OpenLocked
		}
		st, err := open(dataDir)
		if err != nil {
			return nil, err
		}
		log.Printf("database: %s", st.Describe())
		return st, nil
	}
	po := store.PostgresOptions{URL: url, Wait: dbWait}
	if o.lock {
		po.LockWait, po.OnLockLost = lockWait, o.lost
	}
	st, err := store.OpenPostgres(ctx, po)
	if err != nil {
		return nil, err
	}
	// the key files stay in the data directory, which PostgreSQL does not hold: a key that does not fit is refused
	keyfile.Guard = st.KeyGuard(o.acceptNewKeys, keyFiles)
	log.Printf("database: %s", st.Describe())
	return st, nil
}

// openForRecovery opens the database for a command that repairs an install: it never starts a new install. SQLite:
// the file must exist (a wrong -data must not make an empty database).
func openForRecovery(dataDir, dbURL string) (*store.Store, error) {
	if dbURL == "" {
		if fi, err := os.Stat(filepath.Join(dataDir, "panel.db")); err != nil || fi.IsDir() {
			return nil, fmt.Errorf("%s holds no panel.db: pass the data directory of the commander with -data", dataDir)
		}
	}
	return openDatabase(context.Background(), dataDir, dbURL, openOptions{})
}

// closeRecovery closes a database opened by openForRecovery and drops the key guard that went with it.
func closeRecovery(st *store.Store) {
	keyfile.Guard = nil
	st.Close()
}

// copySQLiteToPostgres is -copy-sqlite-to-postgres.
func copySQLiteToPostgres(dataDir, dbURL string, out io.Writer) error {
	if dbURL == "" {
		return errors.New("copy-sqlite-to-postgres needs the PostgreSQL URL: -database-url-file or PANEL_DATABASE_URL")
	}
	path := filepath.Join(dataDir, "panel.db")
	if fi, err := os.Stat(path); err != nil || fi.IsDir() {
		return fmt.Errorf("%s holds no panel.db: pass the data directory of the commander with -data", dataDir)
	}
	// brings the file to the current schema first (the normal migration). With the lock of the data folder: a commander
	// that runs there would go on writing to a database that is being left, and make the same key file
	src, err := store.OpenLocked(dataDir)
	if errors.Is(err, store.ErrDataDirInUse) {
		return fmt.Errorf("%w (%s): stop the commander, then copy again. Nothing was written", store.ErrDataDirInUse, dataDir)
	}
	if err != nil {
		return err
	}
	defer src.Close()
	ctx := context.Background()
	// clear passwords of an older version are sealed here, so that none reaches the target
	if err := fleet.SealPasswords(ctx, src, func() (*secretbox.Box, error) {
		if err := checkServerPasswordKey(src, dataDir, false); err != nil {
			return nil, err
		}
		return fleet.NewBox(dataDir)
	}); err != nil {
		return err
	}
	// the instance lock: a commander that runs on the target would write while the copy checks it is empty
	dst, err := store.OpenPostgres(ctx, store.PostgresOptions{URL: dbURL, Wait: dbWait, LockWait: lockWait,
		OnLockLost: func(err error) { log.Fatalf("copy: %v", err) }})
	if err != nil {
		return err
	}
	defer dst.Close()
	counts, err := src.CopyTo(ctx, dst, store.CopyOptions{KeyDir: dataDir, Keys: keyFiles})
	for _, c := range counts {
		fmt.Fprintf(out, "%-20s SQLite %8d  PostgreSQL %8d\n", c.Table, c.Source, c.To)
		if c.Cleaned > 0 {
			fmt.Fprintf(out, "%-20s %d text value(s) changed: NUL removed or invalid UTF-8 replaced (PostgreSQL cannot store them)\n", "", c.Cleaned)
		}
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "copied %d tables into %s; start the commander with the same data directory and -database-url-file\n", len(counts), dst.Describe())
	return nil
}
