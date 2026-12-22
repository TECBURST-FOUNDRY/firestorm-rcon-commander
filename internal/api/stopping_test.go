// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Every event stream ends at once when the panel begins to stop (Deps.Stopping), while the client is still there.
func TestAllEventStreamsEndWhenThePanelStops(t *testing.T) {
	t.Parallel()
	stopping := make(chan struct{})
	e := setup(t, func(d *Deps) { d.Stopping = stopping })
	c := e.login()
	id := e.addServer(c)
	ends := make(chan string, 3)
	for _, path := range []string{"/api/events", "/api/servers/" + id + "/stream", "/api/servers/" + id + "/log"} {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		req, _ := http.NewRequestWithContext(ctx, "GET", e.ts.URL+path, nil)
		req.AddCookie(&http.Cookie{Name: CookieName, Value: c})
		r, err := http.DefaultClient.Do(req)
		if err != nil || r.StatusCode != 200 || !strings.HasPrefix(r.Header.Get("Content-Type"), "text/event-stream") {
			t.Fatalf("%s: %v %+v", path, err, r)
		}
		defer r.Body.Close()
		go func() {
			buf := make([]byte, 4096)
			for {
				if _, err := r.Body.Read(buf); err != nil {
					ends <- path
					return
				}
			}
		}()
	}
	time.Sleep(300 * time.Millisecond) // let each stream settle in its loop
	close(stopping)
	for k := 0; k < 3; k++ {
		select {
		case <-ends:
		case <-time.After(3 * time.Second):
			t.Fatalf("only %d of 3 streams ended after the stop began", k)
		}
	}
}
