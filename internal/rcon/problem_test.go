// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package rcon

import (
	"bufio"
	"context"
	"errors"
	"net"
	"sync"
	"testing"
	"time"
)

type problems struct {
	mu sync.Mutex
	c  []Cause
	e  []error
}

func (p *problems) add(c Cause, e error) {
	p.mu.Lock()
	p.c, p.e = append(p.c, c), append(p.e, e)
	p.mu.Unlock()
}

func (p *problems) get() []Cause {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]Cause(nil), p.c...)
}

// hangUpServer accepts the login and closes the connection after hold; it counts the connections.
func hangUpServer(t *testing.T, hold time.Duration) (addr string, count func() int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	var mu sync.Mutex
	n := 0
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			n++
			mu.Unlock()
			go func() {
				defer c.Close()
				c.Write([]byte("v3\x0218775\x02R\n"))
				bufio.NewReader(c).ReadString('\n')
				c.Write([]byte("aConn1\n"))
				time.Sleep(hold)
			}()
		}
	}()
	return ln.Addr().String(), func() int { mu.Lock(); defer mu.Unlock(); return n }
}

func runFor(t *testing.T, opt Options, d time.Duration) {
	t.Helper()
	cl := New(opt)
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	cl.Run(ctx)
}

// A server that accepts the login and hangs up at once must not be contacted every BackoffMin for ever.
func TestBackoffGrowsWhenTheServerHangsUpAfterLogin(t *testing.T) {
	addr, count := hangUpServer(t, 0)
	runFor(t, Options{Addr: addr, Password: func() (string, error) { return "x", nil },
		BackoffMin: 20 * time.Millisecond, BackoffMax: 400 * time.Millisecond, StableAfter: time.Hour}, 700*time.Millisecond)
	// waits of 40, 80, 160, 320 ms: about 5 connections; a reset after every login would make about 30
	if n := count(); n > 8 {
		t.Errorf("%d connections in 700 ms: the backoff was reset by a connection that lasted no time", n)
	}
}

// A connection that stayed online long enough starts the backoff again.
func TestBackoffResetsAfterAStableConnection(t *testing.T) {
	addr, count := hangUpServer(t, 60*time.Millisecond)
	runFor(t, Options{Addr: addr, Password: func() (string, error) { return "x", nil },
		BackoffMin: 20 * time.Millisecond, BackoffMax: time.Second, StableAfter: 40 * time.Millisecond}, 700*time.Millisecond)
	// 60 ms online + 20 ms wait: about 8 connections; a growing wait would give about 4
	if n := count(); n < 6 {
		t.Errorf("%d connections in 700 ms: the backoff kept growing after stable connections", n)
	}
}

func TestOfflineCauseIsReportedOncePerChange(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().String()
	ln.Close() // nothing listens there
	var p problems
	runFor(t, Options{Addr: addr, Password: func() (string, error) { return "x", nil }, OnProblem: p.add,
		BackoffMin: 5 * time.Millisecond, BackoffMax: 10 * time.Millisecond}, 300*time.Millisecond)
	got := p.get() // the end of the run can add a last "timeout" of the cancelled dial
	if len(got) < 1 || got[0] != CauseRefused || len(got) > 1 && got[1] == CauseRefused {
		t.Errorf("causes %v, want refused once", got)
	}
}

func TestOfflineCauseUnreadablePasswordCarriesDetailButNoPassword(t *testing.T) {
	var p problems
	runFor(t, Options{Addr: "127.0.0.1:1", Password: func() (string, error) { return "", errors.New("open /secret/dir/rcon.pw: no such file") },
		OnProblem: p.add, BackoffMin: 5 * time.Millisecond, BackoffMax: 10 * time.Millisecond}, 100*time.Millisecond)
	got := p.get()
	if len(got) != 1 || got[0] != CausePassword {
		t.Fatalf("causes %v", got)
	}
	if p.e[0] == nil {
		t.Error("no detail for the program log")
	}
}

func TestOfflineCauseNameLookupAndHangUp(t *testing.T) {
	var p problems
	runFor(t, Options{Addr: "no-such-host.invalid:7777", Password: func() (string, error) { return "x", nil }, OnProblem: p.add,
		BackoffMin: 5 * time.Millisecond, BackoffMax: 10 * time.Millisecond}, 400*time.Millisecond)
	if got := p.get(); len(got) < 1 || got[0] != CauseResolve {
		t.Errorf("causes %v, want name_lookup first", got)
	}
	addr, _ := hangUpServer(t, 0)
	var q problems
	runFor(t, Options{Addr: addr, Password: func() (string, error) { return "x", nil }, OnProblem: q.add,
		BackoffMin: 5 * time.Millisecond, BackoffMax: 10 * time.Millisecond}, 300*time.Millisecond)
	if got := q.get(); len(got) < 1 || got[0] != CauseLost || len(got) > 1 && got[1] == CauseLost {
		t.Errorf("causes %v, want [connection_lost] once", got)
	}
}

// A connection we drop ourselves (a command ran out of time) is no fault of the server: the wait before the next
// connection does not grow with every such drop.
func TestOwnTimeoutsDoNotGrowTheBackoff(t *testing.T) {
	addr := scriptServer(t, func(c net.Conn, cmd string) {
		if cmd == "Hang" {
			return
		}
		c.Write([]byte("r" + cmd + "\nc\n"))
	})
	cl := New(Options{Addr: addr, Password: func() (string, error) { return "x", nil },
		CommandTimeout: 30 * time.Millisecond, BackoffMin: 20 * time.Millisecond, BackoffMax: 2 * time.Second, Keepalive: time.Hour})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go cl.Run(ctx)
	waitState := func(online bool) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
			if s, _ := cl.State(); (s == StateOnline) == online {
				return
			}
		}
		t.Fatalf("state never became online=%v", online)
	}
	var last time.Duration
	for i := 0; i < 7; i++ {
		waitState(true)
		if _, err := cl.Exec(ctx, "Hang"); !errors.Is(err, ErrTimeout) {
			t.Fatalf("cycle %d: %v", i, err)
		}
		start := time.Now()
		waitState(false)
		waitState(true)
		last = time.Since(start)
	}
	if last > 300*time.Millisecond { // grown, it would be 20ms * 2^6
		t.Errorf("after 7 drops of our own the client waited %v to reconnect", last)
	}
}
