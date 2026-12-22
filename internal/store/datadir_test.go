// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package store

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/stdlib"
)

// Fixes 1, 2 and 8 of #90: the lock of the data folder, the mode of panel.db, a database newer than the program.

// holderEnv makes the test binary act as a second process that holds the lock of a data folder until it is killed.
const holderEnv = "STORE_TEST_HOLD_DATADIR"

func TestMain(m *testing.M) {
	if dir := os.Getenv(holderEnv); dir != "" {
		st, err := OpenLocked(dir)
		if err != nil {
			fmt.Println("refused:", err)
			os.Exit(3)
		}
		defer st.Close()
		fmt.Println("holding")
		select {}
	}
	os.Exit(m.Run())
}

func TestOpenLockedRefusesASecondOpenAndFreesOnClose(t *testing.T) {
	dir := t.TempDir()
	a, err := OpenLocked(dir)
	if err != nil {
		t.Fatal(err)
	}
	b, err := OpenLocked(dir)
	if err == nil {
		b.Close()
		t.Fatal("two stores hold one data folder")
	}
	if !errors.Is(err, ErrDataDirInUse) || !strings.Contains(err.Error(), "already running with this data folder") {
		t.Errorf("error: %v", err)
	}
	a.Close()
	c, err := OpenLocked(dir)
	if err != nil {
		t.Fatalf("the lock stays after Close: %v", err)
	}
	c.Close()
}

// The lock belongs to the process: it is gone when the process dies, however it died. The holder is a second
// process, so this runs the real operating system call on Linux and on Windows.
func TestLockVanishesWhenTheHoldingProcessDies(t *testing.T) {
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=NONE")
	cmd.Env = append(os.Environ(), holderEnv+"="+dir)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	killed := false
	defer func() {
		if !killed {
			cmd.Process.Kill()
			cmd.Wait()
		}
	}()
	buf := make([]byte, 64)
	n, _ := out.Read(buf)
	if !strings.HasPrefix(string(buf[:n]), "holding") {
		t.Fatalf("the holder did not start: %q", buf[:n])
	}
	if st, err := OpenLocked(dir); err == nil {
		st.Close()
		t.Fatal("opened a data folder that another process holds")
	} else if !errors.Is(err, ErrDataDirInUse) {
		t.Fatalf("error: %v", err)
	}
	cmd.Process.Kill()
	cmd.Wait()
	killed = true
	var st *Store
	for i := 0; i < 50; i++ { // the system frees the lock when it has torn the process down
		if st, err = OpenLocked(dir); err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("the lock outlived the process: %v", err)
	}
	st.Close()
}

func TestOlderProgramRefusesANewerSQLiteDatabase(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	newer := migrationCount() + 3
	if _, err := st.DB.Exec(`INSERT INTO schema_version(version) VALUES (?)`, newer); err != nil {
		t.Fatal(err)
	}
	st.Close()
	st, err = Open(dir)
	if err == nil {
		st.Close()
		t.Fatal("an older program started on a newer database")
	}
	if !errors.Is(err, ErrNewerDatabase) || !strings.Contains(err.Error(), fmt.Sprint(newer)) || !strings.Contains(err.Error(), fmt.Sprint(migrationCount())) {
		t.Errorf("the sentence must name both versions (%d and %d): %v", newer, migrationCount(), err)
	}
}

func TestOlderProgramRefusesANewerPostgreSQLDatabase(t *testing.T) {
	newer := migrationCount() + 2
	f := newFakePG(t, func(q string) fakeReply {
		if strings.Contains(q, "MAX(version)") {
			return fakeReply{cols: []string{"v"}, oids: []uint32{20}, rows: [][]any{{fmt.Sprint(newer)}}}
		}
		return fakeReply{}
	})
	db := sql.OpenDB(&pgConnector{inner: stdlib.GetConnector(*f.config(t)), txLock: `SELECT 1`})
	defer db.Close()
	s := &Store{DB: db, pg: &pgState{}}
	err := s.migratePG()
	if !errors.Is(err, ErrNewerDatabase) || !strings.Contains(err.Error(), fmt.Sprint(newer)) || !strings.Contains(err.Error(), fmt.Sprint(migrationCount())) {
		t.Errorf("the sentence must name both versions (%d and %d): %v", newer, migrationCount(), err)
	}
}
