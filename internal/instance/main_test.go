// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package instance

import (
	"os"
	"testing"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// TestMain migrates one template database; tests copy it instead of migrating their own (storetest).
func TestMain(m *testing.M) { os.Exit(storetest.Run(m)) }
