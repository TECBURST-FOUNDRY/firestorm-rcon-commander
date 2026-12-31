// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package fleet

import (
	"os"
	"testing"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/secretbox"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// TestMain migrates one template database; tests copy it instead of migrating their own (storetest).
func TestMain(m *testing.M) { os.Exit(storetest.Run(m)) }

// testBox is the box of the key file in dir (made when it is not there).
func testBox(t testing.TB, dir string) *secretbox.Box {
	t.Helper()
	b, err := NewBox(dir)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
