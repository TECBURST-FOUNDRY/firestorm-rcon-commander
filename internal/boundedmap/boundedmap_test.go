// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package boundedmap

import (
	"strconv"
	"testing"
	"time"
)

func TestExpiryAndCap(t *testing.T) {
	now := time.Unix(1000, 0)
	m := New[int](100, time.Minute)
	*m.Put("a", now) = 1
	if v, ok := m.Get("a", now.Add(59*time.Second)); !ok || *v != 1 {
		t.Fatal("entry must live for the ttl")
	}
	if _, ok := m.Get("a", now.Add(61*time.Second)); ok {
		t.Fatal("entry must expire after the ttl")
	}
	if m.Len() != 0 {
		t.Fatalf("expired entry must be dropped: %d", m.Len())
	}
	for i := 0; i < 1000; i++ {
		*m.Put("k"+strconv.Itoa(i), now) = i
	}
	if m.Len() != 100 {
		t.Fatalf("the map must stay at its cap: %d", m.Len())
	}
	if _, ok := m.Get("k0", now); ok {
		t.Fatal("the oldest entry is evicted first")
	}
	if v, ok := m.Get("k999", now); !ok || *v != 999 {
		t.Fatal("the newest entry stays")
	}
	m.Delete("k999")
	if _, ok := m.Get("k999", now); ok {
		t.Fatal("deleted")
	}
	// Put on an existing live key returns the same value, not a new one
	*m.Put("x", now) = 7
	if *m.Put("x", now) != 7 {
		t.Fatal("Put keeps a live entry")
	}
}

func TestPutIsAmortisedConstant(t *testing.T) {
	now := time.Unix(1000, 0)
	m := New[int](1000, time.Hour)
	start := time.Now()
	for i := 0; i < 500000; i++ {
		m.Put("k"+strconv.Itoa(i), now)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("500k puts took %v: not constant time", d)
	}
	if m.Len() != 1000 {
		t.Fatal(m.Len())
	}
}
