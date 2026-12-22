// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"io"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"time"
)

// The limits of the web server, in one place. They protect a small machine (the shipped deployments cap memory at
// 256 MB) from somebody who holds connections open, and they leave room for a household or an office behind one
// address: a browser keeps up to 6 connections to the panel, so 256 per address is about forty browsers at once.
const (
	// maxHeaderBytes is the most a request line and its headers may take (Go's default is 1 MB per connection).
	maxHeaderBytes = 16 << 10
	// maxConns is the open connections in all; with the headers and buffers each one holds, a full table is about
	// 30 MB. A connection over the limit is closed at once.
	maxConns = 1024
	// maxConnsPerClient is the open connections of one address (an IPv6 client counts by its /64). A trusted
	// reverse proxy is only counted in the total: its clients are counted by maxInFlightPerClient.
	maxConnsPerClient = 256
	// maxInFlightPerClient is the requests, event streams included, that one real client may have open behind a
	// trusted proxy.
	maxInFlightPerClient = 256
	// maxStreamsPerAccount is the event streams of one account or token (a tab holds one; a stream that was
	// opened for a log or a detail counts too).
	maxStreamsPerAccount = 32
	// maxStreams is the event streams in all.
	maxStreams = 512
	// publicBodyMax is the largest body of a route that needs no session (login, setup, invite, passkey steps).
	publicBodyMax = 8 << 10
	// maxPublicPerClient and maxPublicInFlight are the requests with a body to routes without a session that one
	// client, and all clients, may have in the handler at once (login, setup, invite, passkey steps). A client that
	// holds its share must not keep everybody else from logging in.
	maxPublicPerClient = 16
	maxPublicInFlight  = 256
)

// sseWriteTimeout is how long one event or ping may take to write: a reader that stopped reading does not hold a
// stream (and its buffers) for ever.
var sseWriteTimeout = 10 * time.Second

// ApplyLimits sets the limits of the http.Server. There is no ReadTimeout and no WriteTimeout here: a request is
// given its read time before its handler runs (Server.admit), and a stream sets its own write time per event.
func ApplyLimits(srv *http.Server) {
	srv.MaxHeaderBytes = maxHeaderBytes
	srv.ReadHeaderTimeout = 10 * time.Second
	srv.IdleTimeout = 2 * time.Minute
}

// LimitListener caps the open connections in all and per client address. trusted says which peers are reverse
// proxies: they are counted in the total only. A connection over a limit is closed before anything is read.
func LimitListener(l net.Listener, trusted []netip.Prefix) net.Listener {
	return newLimitListener(l, trusted, maxConns, maxConnsPerClient)
}

func newLimitListener(l net.Listener, trusted []netip.Prefix, total, per int) net.Listener {
	return &limitListener{Listener: l, trusted: trusted, maxTotal: total, maxPer: per, per: map[netip.Addr]int{}}
}

type limitListener struct {
	net.Listener
	trusted  []netip.Prefix
	maxTotal int
	maxPer   int
	mu       sync.Mutex
	total    int
	per      map[netip.Addr]int
}

// clientKey is the address connections are counted by: IPv4 as it is, IPv6 by its /64.
func clientKey(a netip.Addr) netip.Addr {
	a = a.Unmap()
	if a.Is6() {
		if p, err := a.Prefix(64); err == nil {
			return p.Addr()
		}
	}
	return a
}

func (l *limitListener) isTrusted(a netip.Addr) bool {
	for _, p := range l.trusted {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

func (l *limitListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		var key netip.Addr
		counted := false
		if ap, err := netip.ParseAddrPort(c.RemoteAddr().String()); err == nil {
			a := ap.Addr().Unmap()
			if !l.isTrusted(a) {
				key, counted = clientKey(a), true
			}
		}
		l.mu.Lock()
		if l.total >= l.maxTotal || counted && l.per[key] >= l.maxPer {
			l.mu.Unlock()
			_ = c.Close()
			continue
		}
		l.total++
		if counted {
			l.per[key]++
		}
		l.mu.Unlock()
		return &limitedConn{Conn: c, l: l, key: key, counted: counted}, nil
	}
}

type limitedConn struct {
	net.Conn
	l       *limitListener
	key     netip.Addr
	counted bool
	once    sync.Once
}

func (c *limitedConn) Close() error {
	c.once.Do(func() {
		c.l.mu.Lock()
		c.l.total--
		if c.counted {
			if c.l.per[c.key]--; c.l.per[c.key] <= 0 {
				delete(c.l.per, c.key)
			}
		}
		c.l.mu.Unlock()
	})
	return c.Conn.Close()
}

// limiter counts open things per key and in all.
type limiter struct {
	mu       sync.Mutex
	total    int
	per      map[string]int
	perMax   int
	totalMax int
}

func newLimiter(perMax, totalMax int) *limiter {
	return &limiter{per: map[string]int{}, perMax: perMax, totalMax: totalMax}
}

// take reserves a place for key; the func gives it back.
func (l *limiter) take(key string) (func(), bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.total >= l.totalMax || l.per[key] >= l.perMax {
		return nil, false
	}
	l.total++
	l.per[key]++
	var once sync.Once
	return func() {
		once.Do(func() {
			l.mu.Lock()
			l.total--
			if l.per[key]--; l.per[key] <= 0 {
				delete(l.per, key)
			}
			l.mu.Unlock()
		})
	}, true
}

// admit applies the limits every request meets before its handler runs. It returns the request (its body limited
// and timed) and a func to call when the handler is done; nil when the answer was written.
func (s *Server) admit(w http.ResponseWriter, r *http.Request) (*http.Request, func()) {
	// a GET has no body: one that announces a body is a way to hold the connection
	if (r.Method == http.MethodGet || r.Method == http.MethodHead) && (r.ContentLength > 0 || len(r.TransferEncoding) > 0) {
		w.Header().Set("Connection", "close")
		writeErr(w, http.StatusBadRequest, "bad_request", nil)
		return nil, nil
	}
	// the read time of the request: the body has bodyReadTimeout to arrive, then the deadline is gone (a handler
	// that runs long must not lose its connection to it). A request without a body has nothing left to read.
	rc := http.NewResponseController(w)
	if r.ContentLength == 0 && len(r.TransferEncoding) == 0 || r.Body == nil || r.Body == http.NoBody {
		_ = rc.SetReadDeadline(time.Time{})
	} else {
		_ = rc.SetReadDeadline(time.Now().Add(bodyReadTimeout))
		r.Body = &readDone{ReadCloser: r.Body, left: r.ContentLength, done: func() { _ = rc.SetReadDeadline(time.Time{}) }}
	}
	var dones []func()
	done := func() {
		for _, d := range dones {
			d()
		}
	}
	// behind a trusted proxy every connection is the proxy's: count the real client
	if peer, ok := peerAddr(r); ok && s.trusted(peer) {
		rel, ok := s.inFlight.take(s.clientIP(r))
		if !ok {
			writeErr(w, http.StatusTooManyRequests, "too_many_requests", nil)
			return nil, nil
		}
		dones = append(dones, rel)
	}
	return r, done
}

// readDone calls done once the whole body has been read.
type readDone struct {
	io.ReadCloser
	left int64 // bytes still to come; -1 when the length is not known (chunked): only EOF ends it
	done func()
	fin  bool
}

func (b *readDone) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if b.left > 0 {
		b.left -= int64(n)
	}
	// only a body that arrived whole ends the deadline: after an error the server discards what is left of it
	// before it answers, and that must still be cut by the deadline
	if !b.fin && (err == io.EOF || err == nil && b.left == 0) {
		b.fin = true
		b.done()
	}
	return n, err
}

// streamSlot reserves one of the event streams of the request's account (a token counts as its own account); it
// answers 429 itself and returns nil when there is none left.
func (s *Server) streamSlot(w http.ResponseWriter, r *http.Request) func() {
	key := ""
	if p := s.pr(r); p != nil {
		key = p.User.ID
	}
	rel, ok := s.streams.take(key)
	if !ok {
		w.Header().Set("Retry-After", "10")
		writeErr(w, http.StatusTooManyRequests, "too_many_streams", nil)
		return nil
	}
	return rel
}

// admitPublic is what a route without a session adds: a small body, and a limit of how many are in the handler at
// once, per client and in all. A GET has no body to wait for. It returns what to call when the handler is done; nil
// when the answer was written.
func (s *Server) admitPublic(w http.ResponseWriter, r *http.Request) func() {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return func() {}
	}
	rel, ok := s.publicSlots.take(s.clientIP(r))
	if !ok {
		w.Header().Set("Retry-After", "5")
		writeErr(w, http.StatusTooManyRequests, "too_many_requests", nil)
		return nil
	}
	r.Body = http.MaxBytesReader(w, r.Body, publicBodyMax)
	return rel
}
