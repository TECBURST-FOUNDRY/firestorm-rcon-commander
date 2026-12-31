// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package fleet

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/instance"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rcon/rcontest"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/secretbox"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

func columns(t *testing.T, st *store.Store, id string) (clear, sealed string) {
	t.Helper()
	if err := st.DB.QueryRow(`SELECT password,password_enc FROM servers WHERE id=?`, id).Scan(&clear, &sealed); err != nil {
		t.Fatal(err)
	}
	return
}

// oldServer stores a server the way a version before schema 14 did.
func oldServer(t *testing.T, st *store.Store, id string, port int, password string) {
	t.Helper()
	if _, err := st.DB.Exec(`INSERT INTO servers(id,name,host,rcon_port,password,created_at) VALUES(?,?,'127.0.0.1',?,?,'2026-01-01T00:00:00Z')`, id, id, port, password); err != nil {
		t.Fatal(err)
	}
}

// loaded is a second fleet on the same database, like the next start.
func loaded(t *testing.T, st *store.Store, keyDir string) *Fleet {
	t.Helper()
	f := New(st, testBox(t, keyDir), instance.Deps{NoJitter: true, PlayerEvery: time.Hour, GameEvery: time.Hour, InfoEvery: time.Hour, ServiceEvery: time.Hour})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); f.Shutdown() })
	if err := f.Load(ctx); err != nil {
		t.Fatal(err)
	}
	return f
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("timeout: %s", what)
		}
	}
}

func online(t *testing.T, f *Fleet, id string) {
	t.Helper()
	waitFor(t, id+" is online", func() bool { in, ok := f.Get(id); return ok && in.Summary().State == "online" })
}

// inFiles says whether the SQLite files hold the text.
func inFiles(t *testing.T, dir, text string) bool {
	t.Helper()
	for _, n := range []string{"panel.db", "panel.db-wal"} {
		b, err := os.ReadFile(filepath.Join(dir, n))
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if bytes.Contains(b, []byte(text)) {
			return true
		}
	}
	return false
}

func TestAStoredPasswordIsSealed(t *testing.T) {
	f, st, dir := newFleet(t)
	const first, second = "first-clear-password", "second-clear-password"
	in := input("One", rcontest.New(t, second).Port())
	in.Password = first
	sum, err := f.Add(in)
	if err != nil {
		t.Fatal(err)
	}
	clear, sealed := columns(t, st, sum.ID)
	if clear != "" || sealed == "" || strings.Contains(sealed, first) {
		t.Fatalf("after adding: password %q, password_enc %q", clear, sealed)
	}
	pw := second
	if _, err := f.Update(sum.ID, Patch{Password: &pw}); err != nil {
		t.Fatal(err)
	}
	clear, changed := columns(t, st, sum.ID)
	if clear != "" || changed == "" || changed == sealed || strings.Contains(changed, second) {
		t.Fatalf("after the change: password %q, password_enc %q", clear, changed)
	}
	if !storetest.OnPostgres() && (inFiles(t, dir, first) || inFiles(t, dir, second)) {
		t.Error("the database files hold a clear password")
	}
	online(t, loaded(t, st, dir), sum.ID) // the next start opens it
	// the value belongs to its server: in the row of another one it does not open
	oldServer(t, st, "other", 1, "")
	if _, err := st.DB.Exec(`UPDATE servers SET password_enc=? WHERE id='other'`, changed); err != nil {
		t.Fatal(err)
	}
	if o, _ := loaded(t, st, dir).Get("other"); !o.Config().PasswordUnreadable || o.Config().Password != "" {
		t.Error("a sealed password was opened for another server")
	}
}

func TestOldPasswordsAreSealedAtTheStartAndStillWork(t *testing.T) {
	dir := t.TempDir()
	st, err := storetest.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	const plain, gone = "an-old-clear-password", "password-of-a-deleted-server"
	// a clear password that is what the box itself would store for this server
	twin, err := testBox(t, dir).Seal("inner", passwordAAD("twin"))
	if err != nil {
		t.Fatal(err)
	}
	oldServer(t, st, "plain", rcontest.New(t, plain).Port(), plain)
	oldServer(t, st, "twin", rcontest.New(t, twin).Port(), twin)
	for i := range 100 { // enough to give whole pages back when they are deleted
		oldServer(t, st, "gone"+itoa(i), 1, gone)
	}
	old, err := st.DB.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !storetest.OnPostgres() { // like the older version, which left deleted values in the free space
		old.ExecContext(t.Context(), `PRAGMA secure_delete=OFF`)
	}
	if _, err := old.ExecContext(t.Context(), `DELETE FROM servers WHERE id LIKE 'gone%'`); err != nil {
		t.Fatal(err)
	}
	old.Close()
	if !storetest.OnPostgres() && (!inFiles(t, dir, plain) || !inFiles(t, dir, gone)) {
		t.Fatal("the test does not see the clear passwords in the files")
	}
	filenode := func() (n int64) {
		if storetest.OnPostgres() {
			if err := st.DB.QueryRow(`SELECT CAST(pg_relation_filenode('servers') AS BIGINT)`).Scan(&n); err != nil {
				t.Fatal(err)
			}
		}
		return
	}
	before := filenode()
	inStats := func() (n int) {
		if err := st.DB.QueryRow(`SELECT COUNT(*) FROM pg_stats WHERE schemaname=current_schema() AND tablename='servers' AND attname='password'
			AND (COALESCE(CAST(most_common_vals AS TEXT),'') LIKE ? OR COALESCE(CAST(histogram_bounds AS TEXT),'') LIKE ?)`, "%"+plain+"%", "%"+plain+"%").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return
	}
	if storetest.OnPostgres() {
		if _, err := st.DB.Exec(`ANALYZE servers`); err != nil {
			t.Fatal(err)
		}
		if inStats() == 0 {
			t.Fatal("the test does not see the clear password in the statistics")
		}
	}

	f := loaded(t, st, dir)
	online(t, f, "plain")
	online(t, f, "twin")
	for _, id := range []string{"plain", "twin"} {
		if clear, sealed := columns(t, st, id); clear != "" || sealed == "" || sealed == twin {
			t.Errorf("%s: password %q, password_enc %q", id, clear, sealed)
		}
	}
	if storetest.OnPostgres() {
		if filenode() == before {
			t.Error("the table was not rewritten: its file still holds the old rows")
		}
		if inStats() != 0 {
			t.Error("the statistics still hold a clear password")
		}
	} else {
		for _, pw := range []string{plain, twin, gone} {
			if inFiles(t, dir, pw) {
				t.Errorf("the database files still hold %q", pw)
			}
		}
	}
	if _, pending, err := st.SettingErr("erase-clear-passwords"); err != nil || pending {
		t.Errorf("the clean-up is still pending: %v %v", pending, err)
	}
	_, once := columns(t, st, "plain")
	online(t, loaded(t, st, dir), "plain")
	if _, again := columns(t, st, "plain"); again != once {
		t.Error("a second start sealed the value again")
	}
}

func TestInterruptedSealingIsAllOrNothingAndRepeated(t *testing.T) {
	for name, fail := range map[string]func(*testing.T, *store.Store){
		"the second row": func(t *testing.T, st *store.Store) {
			storetest.FailNth(t, st, 2, func(q string) bool { return strings.Contains(q, "SET password_enc") })
		},
		"the answer of the commit": func(t *testing.T, st *store.Store) { storetest.FailCommit(t, st) },
	} {
		t.Run(name, func(t *testing.T) {
			f, st, dir := newFleet(t)
			oldServer(t, st, "a", rcontest.New(t, "pw-a").Port(), "pw-a")
			oldServer(t, st, "b", rcontest.New(t, "pw-b").Port(), "pw-b")
			fail(t, st)
			if err := f.Load(context.Background()); err == nil {
				t.Fatal("started although the passwords could not be sealed")
			}
			storetest.Heal(st)
			ca, sa := columns(t, st, "a")
			cb, sb := columns(t, st, "b")
			if (ca == "") != (cb == "") || (sa == "") != (sb == "") || (ca == "") == (sa == "") {
				t.Fatalf("half sealed: a %q %q, b %q %q", ca, sa, cb, sb)
			}
			g := loaded(t, st, dir)
			online(t, g, "a")
			online(t, g, "b")
		})
	}
}

// A clean-up that fails does not stop the start, and the next one repeats it.
func TestAFailedCleanUpIsRepeated(t *testing.T) {
	_, st, dir := newFleet(t)
	oldServer(t, st, "a", rcontest.New(t, "pw-a").Port(), "pw-a")
	storetest.Fail(t, st, func(q string) bool { return strings.HasPrefix(q, "VACUUM") })
	online(t, loaded(t, st, dir), "a")
	if _, pending, _ := st.SettingErr("erase-clear-passwords"); !pending {
		t.Fatal("a failed clean-up counts as done")
	}
	storetest.Heal(st)
	loaded(t, st, dir)
	if _, pending, _ := st.SettingErr("erase-clear-passwords"); pending {
		t.Fatal("the next start did not repeat the clean-up")
	}
}

func TestAPasswordThatCannotBeOpenedIsNeverSent(t *testing.T) {
	f, st, dir := newFleet(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0") // the game server: it must not even see a connection
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	calls := make(chan struct{}, 100)
	oldServer(t, st, "lost", ln.Addr().(*net.TCPAddr).Port, "pw")
	pwFile := filepath.Join(t.TempDir(), "rcon.pw")
	os.WriteFile(pwFile, []byte("pw\n"), 0o600)
	fromFile := input("File", rcontest.New(t, "pw").Port())
	fromFile.Password, fromFile.PasswordFile = "", pwFile
	if _, err := f.Seed(fromFile); err != nil {
		t.Fatal(err)
	}
	if err := SealPasswords(context.Background(), st, func() (*secretbox.Box, error) { return testBox(t, dir), nil }); err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
			calls <- struct{}{}
		}
	}()
	_, sealed := columns(t, st, "lost")

	g := loaded(t, st, t.TempDir()) // another key
	online(t, g, "file")
	in, _ := g.Get("lost")
	waitFor(t, "the reason is known", func() bool { return in.Problem() == "password_unreadable" })
	if s := in.Summary().State; s != "offline" && s != "connecting" {
		t.Errorf("state %q", s)
	}
	if !in.Detail().Config.PasswordSet {
		t.Error("the server is shown as one without a password")
	}
	if len(calls) != 0 {
		t.Error("the game server was contacted")
	}
	// a change of something else keeps the stored value: the right key file may come back
	name := "Renamed"
	if _, err := g.Update("lost", Patch{Name: &name}); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if _, now := columns(t, st, "lost"); now != sealed {
		t.Fatal("a rename changed the stored password")
	}
	if h, _ := loaded(t, st, dir).Get("lost"); h.Config().Password != "pw" {
		t.Error("the right key file does not open the password any more")
	}
	// a password file instead: nothing sealed stays behind
	g.Policy.PasswordDir = filepath.Dir(pwFile)
	if _, err := g.Update("lost", Patch{PasswordFile: &pwFile}); err != nil {
		t.Fatal(err)
	}
	if _, now := columns(t, st, "lost"); now != "" {
		t.Error("the sealed password stayed beside the password file")
	}
	if n, _ := g.Get("lost"); n.Config().PasswordUnreadable {
		t.Error("still marked as unreadable")
	}
	if _, err := st.DB.Exec(`UPDATE servers SET password_enc=?, password_file='' WHERE id='lost'`, sealed); err != nil {
		t.Fatal(err)
	}
	g = loaded(t, st, t.TempDir())
	// entering it again is the other way out
	ln.Close()
	port, pw := rcontest.New(t, "new").Port(), "new"
	if _, err := g.Update("lost", Patch{RconPort: &port, Password: &pw}); err != nil {
		t.Fatal(err)
	}
	online(t, g, "lost")
}
