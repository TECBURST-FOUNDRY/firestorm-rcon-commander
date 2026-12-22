// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package instance

import (
	"runtime"
	"strings"
	"testing"
	"time"
)

// A game server that sends 'MAP | Start;' over and over used to start two goroutines per line.
func TestMapStartFloodRunsOnePollAtATime(t *testing.T) {
	e := setup(t, nil)
	h := e.srv.CurrentHandler()
	e.srv.SetHandler(func(cmd string) ([][]string, string) {
		if cmd == "ServerInfo" {
			time.Sleep(30 * time.Millisecond)
		}
		return h(cmd)
	})
	eventually(t, "online", func() bool { return e.in.Summary().State == "online" })
	before := runtime.NumGoroutine()
	for n := 0; n < 5000; n++ {
		e.in.onLine([]string{"MAP", "Start;", "CNC-Field"})
	}
	if grown := runtime.NumGoroutine() - before; grown > 20 {
		t.Fatalf("%d goroutines more after 5000 map starts", grown)
	}
}

// A flood of log lines of any size stays within the ring, a line is cut, and lines per second are limited.
func TestLogFloodIsBounded(t *testing.T) {
	e := setup(t, nil)
	huge := strings.Repeat("A", 3<<20)
	start := time.Now()
	for n := 0; n < 20000; n++ {
		e.in.onLine([]string{"CHAT", "Say;", huge[:1<<16]})
	}
	e.in.mu.Lock()
	seq, ring := e.in.seq, append([]LogLine(nil), e.in.ring...)
	e.in.mu.Unlock()
	secs := int64(time.Since(start)/time.Second) + 1
	limit := min(int64(MaxLogBurst)+int64(MaxLogLinesPerSecond)*secs, (int64(MaxLogBytesBurst)+int64(MaxLogBytesPerSecond)*secs)/MaxLogText+1)
	if seq > limit {
		t.Fatalf("%d log lines of %d bytes taken in %v (limit %d)", seq, MaxLogText, time.Since(start), limit)
	}
	bytes := 0
	for _, l := range ring {
		bytes += len(l.Text)
	}
	if len(ring) > ringSize || bytes > ringSize*(MaxLogText+64) {
		t.Fatalf("ring holds %d lines, %d bytes", len(ring), bytes)
	}
}
