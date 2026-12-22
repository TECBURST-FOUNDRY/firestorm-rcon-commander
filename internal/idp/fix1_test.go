// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package idp

import (
	"testing"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// S7: when the identities cannot be read at start, the service is not made: a failed read must not be "nobody was
// refused by the provider".
func TestNewFailsWhenTheIdentitiesCannotBeRead(t *testing.T) {
	dir := t.TempDir()
	db, err := storetest.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	box, err := NewBox(dir)
	if err != nil {
		t.Fatal(err)
	}
	storetest.FailTable(t, db, "identities")
	if svc, err := New(db, box, panelURL); err == nil {
		t.Fatalf("a service was made without its identities: %v", svc)
	}
}
