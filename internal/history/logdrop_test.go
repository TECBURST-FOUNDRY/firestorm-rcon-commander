// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package history

import (
	"bytes"
	"log"
	"strings"
	"testing"
	"time"
)

// A moderation log line that does not fit into the full queue is counted and the count is logged; it is not lost
// without a trace.
func TestFullModerationQueueCountsAndReportsDroppedLines(t *testing.T) {
	var buf bytes.Buffer
	old := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(old)
	r := &Recorder{logCh: make(chan LogEntry, 2)} // no writer: the queue stays full
	for i := 0; i < 5; i++ {
		r.Log("s1", time.Now(), "chat", "hello", "")
	}
	if n := r.droppedLog.Load(); n != 3 {
		t.Fatalf("%d lines counted as dropped, want 3", n)
	}
	r.reportDroppedLog()
	if !strings.Contains(buf.String(), "3 moderation log line(s) dropped") {
		t.Errorf("program log: %q", buf.String())
	}
	if r.droppedLog.Load() != 0 {
		t.Error("the count was not reset")
	}
}
