// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"net/http"
	"os"
	"testing"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// TestMain migrates one template database; tests copy it instead of migrating their own (storetest).
func TestMain(m *testing.M) {
	// httptest.Server.Close closes the idle connections of http.DefaultTransport, which the parallel tests share: a test
	// that ended cut the request of another one. The wrapper has no CloseIdleConnections.
	http.DefaultTransport = struct{ http.RoundTripper }{http.DefaultTransport}
	os.Exit(storetest.Run(m))
}
