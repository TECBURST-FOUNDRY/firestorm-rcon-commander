// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"bytes"
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
)

// hangUp sends the request and gives up after wait; the server goes on with it.
func (e *testEnv) hangUp(path string, body string, cookie string, wait time.Duration) {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "POST", e.ts.URL+path, bytes.NewReader([]byte(body)))
	req.Header.Set("X-Panel", "1")
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: CookieName, Value: cookie})
	if r, err := e.cl.Do(req); err == nil {
		r.Body.Close()
		e.t.Fatal("the request was answered in time; the test needs a slower game")
	}
}

// A moderator whose browser hangs up right after sending a kick or a console command: the game may still run the
// command, so the audit log must show it.
func TestKickAndConsoleAreAuditedWhenTheCallerHangsUp(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.login()
	id := e.addServer(c)
	base := e.rcon.CurrentHandler()
	e.rcon.SetHandler(func(cmd string) ([][]string, string) {
		if strings.HasPrefix(cmd, "Kick") || strings.HasPrefix(cmd, "SlowOne") {
			time.Sleep(400 * time.Millisecond)
			return nil, ""
		}
		return base(cmd)
	})
	e.hangUp("/api/servers/"+id+"/actions", `{"action":"kick","playerId":"5"}`, c, 100*time.Millisecond)
	e.hangUp("/api/servers/"+id+"/console", `{"command":"SlowOne now"}`, c, 100*time.Millisecond)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && (len(e.auditRows(audit.PlayerAction)) == 0 || len(e.auditRows(audit.Console)) == 0) {
		time.Sleep(20 * time.Millisecond)
	}
	rows := e.auditRows(audit.PlayerAction)
	if len(rows) != 1 || rows[0].Target != "kick" || !strings.Contains(rows[0].Detail, "5") || !strings.Contains(rows[0].Detail, "may still have run") {
		t.Errorf("kick audit rows %+v", rows)
	}
	rows = e.auditRows(audit.Console)
	if len(rows) != 1 || rows[0].Target != "SlowOne now" || !strings.Contains(rows[0].Detail, "may still have run") {
		t.Errorf("console audit rows %+v", rows)
	}
}
