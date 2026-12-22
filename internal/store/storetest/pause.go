// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package storetest

import (
	"sync"
	"testing"
)

var pause struct {
	sync.Mutex
	match func(string) bool
	gate  chan struct{}
	hit   chan struct{}
}

// PauseAfter lets the first query that match accepts run on the database and holds its answer back until release
// is called: the way to test what happens to a read that is under way while something else changes. hit is closed
// when the query has run. One pause at a time, for the whole process (tests that use it do not run in parallel).
func PauseAfter(t testing.TB, match func(query string) bool) (hit <-chan struct{}, release func()) {
	t.Helper()
	pause.Lock()
	pause.match, pause.gate, pause.hit = match, make(chan struct{}), make(chan struct{})
	h, g := pause.hit, pause.gate
	pause.Unlock()
	var once sync.Once
	release = func() { once.Do(func() { close(g) }) }
	t.Cleanup(func() {
		pause.Lock()
		pause.match = nil
		pause.Unlock()
		release()
	})
	return h, release
}

func pauseAfter(q string) {
	pause.Lock()
	if pause.match == nil || !pause.match(q) {
		pause.Unlock()
		return
	}
	pause.match = nil
	g, h := pause.gate, pause.hit
	pause.Unlock()
	close(h)
	<-g
}
