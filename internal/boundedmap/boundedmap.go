// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Package boundedmap is a string-keyed map whose entries expire a fixed time
// after they were created and whose size has a cap: when it is full the
// oldest entry goes. Every operation is O(1) or amortised O(1); nothing scans
// the whole map. It is not safe for concurrent use; callers lock.
package boundedmap

import (
	"container/list"
	"time"
)

type entry[V any] struct {
	key string
	at  time.Time
	v   V
}

// Map is the bounded, expiring map.
type Map[V any] struct {
	cap int
	ttl time.Duration
	m   map[string]*list.Element
	l   *list.List // oldest first
}

// New returns a map holding at most max entries, each living ttl.
func New[V any](max int, ttl time.Duration) *Map[V] {
	return &Map[V]{cap: max, ttl: ttl, m: map[string]*list.Element{}, l: list.New()}
}

// Len is the number of stored entries (some may be expired but not yet
// dropped).
func (m *Map[V]) Len() int { return len(m.m) }

func (m *Map[V]) expired(e *entry[V], now time.Time) bool { return now.Sub(e.at) > m.ttl }

// Get returns the live entry of key.
func (m *Map[V]) Get(key string, now time.Time) (*V, bool) {
	el := m.m[key]
	if el == nil {
		return nil, false
	}
	e := el.Value.(*entry[V])
	if m.expired(e, now) {
		m.remove(el)
		return nil, false
	}
	return &e.v, true
}

// Put returns the live entry of key, creating a zero one (and dropping
// expired and surplus old entries) when there is none.
func (m *Map[V]) Put(key string, now time.Time) *V {
	if v, ok := m.Get(key, now); ok {
		return v
	}
	for el := m.l.Front(); el != nil; el = m.l.Front() {
		if !m.expired(el.Value.(*entry[V]), now) && len(m.m) < m.cap {
			break
		}
		m.remove(el)
	}
	e := &entry[V]{key: key, at: now}
	m.m[key] = m.l.PushBack(e)
	return &e.v
}

// Live drops the expired entries and returns the number of live ones.
func (m *Map[V]) Live(now time.Time) int {
	for el := m.l.Front(); el != nil; el = m.l.Front() {
		if !m.expired(el.Value.(*entry[V]), now) {
			break
		}
		m.remove(el)
	}
	return len(m.m)
}

// Delete removes key.
func (m *Map[V]) Delete(key string) {
	if el := m.m[key]; el != nil {
		m.remove(el)
	}
}

func (m *Map[V]) remove(el *list.Element) {
	delete(m.m, el.Value.(*entry[V]).key)
	m.l.Remove(el)
}
