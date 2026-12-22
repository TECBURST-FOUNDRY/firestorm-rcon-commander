// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package audit

import (
	"crypto/rand"
	"encoding/base64"
	"testing"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// Review 3, R1: audit(server_id, ts) is indexed, and PostgreSQL refuses an index entry over about 2.7 KB (SQLSTATE
// 54000). Such a row can never be written: it is dropped, and the rows behind it are written. The value is random
// because PostgreSQL compresses first. SQLite stores all of them.
func TestARowTooLongForTheIndexDoesNotStopTheNextOnes(t *testing.T) {
	st, err := storetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	b := make([]byte, 6000)
	rand.Read(b)
	l := New(st)
	l.Add(Entry{Action: "too.long", ServerID: base64.StdEncoding.EncodeToString(b)})
	l.Add(Entry{Action: "later"})
	if n := l.Flush(); n != 0 {
		t.Errorf("%d rows still wait", n)
	}
	es, err := l.List(Filter{Action: "later"})
	if err != nil || len(es) != 1 {
		t.Fatalf("the row behind the refused one was not written: %v, %v", es, err)
	}
}
