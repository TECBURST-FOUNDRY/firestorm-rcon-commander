// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package rcon

import (
	"bufio"
	"context"
	"io"
	"net"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// hostile is a game server that logs in correctly and then does what the test says.
type hostile struct {
	addr    string
	accepts atomic.Int32
}

func newHostile(t *testing.T, afterAuth func(c net.Conn, r *bufio.Reader)) *hostile {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	h := &hostile{addr: ln.Addr().String()}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			h.accepts.Add(1)
			go func() {
				defer c.Close()
				c.Write([]byte("v3\x0218775\x02R\n"))
				r := bufio.NewReader(c)
				for {
					l, err := r.ReadString('\n')
					if err != nil {
						return
					}
					if strings.HasPrefix(l, "a") {
						c.Write([]byte("aConn1\n"))
						break
					}
				}
				afterAuth(c, r)
			}()
		}
	}()
	return h
}

func floodClient(t *testing.T, addr string, mod func(*Options)) (*Client, chan State, *atomic.Int32) {
	t.Helper()
	states := make(chan State, 256)
	var lines atomic.Int32
	o := Options{Addr: addr, Password: func() (string, error) { return "x", nil },
		OnLine:         func([]string) { lines.Add(1) },
		OnState:        func(s State, _ Banner) { states <- s },
		CommandTimeout: 5 * time.Second, BackoffMin: 10 * time.Millisecond, BackoffMax: 20 * time.Millisecond,
		Keepalive: time.Hour}
	if mod != nil {
		mod(&o)
	}
	c := New(o)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go c.Run(ctx)
	return c, states, &lines
}

func heap() uint64 {
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapAlloc
}

// A line past the limit ends the connection, and the client then waits the long backoff instead of one second.
func TestOverlongLineDropsConnectionAndBacksOff(t *testing.T) {
	closed := make(chan struct{})
	h := newHostile(t, func(c net.Conn, r *bufio.Reader) {
		c.Write([]byte("l" + strings.Repeat("x", 200<<10) + "\n"))
		io.Copy(io.Discard, r) // returns when the client closes
		close(closed)
	})
	_, _, lines := floodClient(t, h.addr, func(o *Options) { o.ViolationBackoff = 600 * time.Millisecond })
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("a 200 KB line did not end the connection")
	}
	if lines.Load() != 0 {
		t.Fatalf("the oversized line reached OnLine")
	}
	time.Sleep(300 * time.Millisecond)
	if n := h.accepts.Load(); n != 1 {
		t.Fatalf("reconnected %d times within the long backoff", n)
	}
}

// Log lines are cut to MaxLogLine before they are parsed.
func TestLongLogLineIsCut(t *testing.T) {
	h := newHostile(t, func(c net.Conn, r *bufio.Reader) {
		c.Write([]byte("lCHAT\x02" + strings.Repeat("y", 30<<10) + "\n"))
		io.Copy(io.Discard, r)
	})
	got := make(chan int, 1)
	floodClient(t, h.addr, func(o *Options) {
		o.OnLine = func(f []string) {
			n := 0
			for _, s := range f {
				n += len(s)
			}
			select {
			case got <- n:
			default:
			}
		}
	})
	select {
	case n := <-got:
		if n > MaxLogLine {
			t.Fatalf("a log line of %d bytes got through (limit %d)", n, MaxLogLine)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no line")
	}
}

// Every 'a' line used to start a keepalive goroutine.
func TestRepeatedAuthLinesStartOneKeepalive(t *testing.T) {
	h := newHostile(t, func(c net.Conn, r *bufio.Reader) {
		go io.Copy(io.Discard, r)
		for i := 0; i < 3000; i++ {
			c.Write([]byte("aConn1\n"))
		}
	})
	before := runtime.NumGoroutine()
	floodClient(t, h.addr, func(o *Options) { o.Keepalive = time.Hour })
	time.Sleep(700 * time.Millisecond)
	if grown := runtime.NumGoroutine() - before; grown > 30 {
		t.Fatalf("%d goroutines more after 3000 'a' lines", grown)
	}
}

// An answer that never ends used to fill the memory until the command timed out.
func TestEndlessAnswerIsCut(t *testing.T) {
	h := newHostile(t, func(c net.Conn, r *bufio.Reader) {
		for {
			l, err := r.ReadString('\n')
			if err != nil {
				return
			}
			if strings.HasPrefix(l, "c") {
				row := []byte("r" + strings.Repeat("z", 1000) + "\n")
				for i := 0; i < 12000; i++ { // 12 MB, no closing 'c'
					if _, err := c.Write(row); err != nil {
						return
					}
				}
			}
		}
	})
	c, states, _ := floodClient(t, h.addr, func(o *Options) { o.ViolationBackoff = time.Minute })
	waitState(t, states, StateOnline)
	base := heap()
	start := time.Now()
	_, err := c.Exec(context.Background(), "Big")
	if err == nil || time.Since(start) > 3*time.Second {
		t.Fatalf("Exec = %v after %v: the answer was not cut", err, time.Since(start))
	}
	if grown := int64(heap()) - int64(base); grown > 20<<20 {
		t.Fatalf("heap grew by %d MB", grown>>20)
	}
}

// A password with a line break would start a second command on the server's side: nothing is sent.
func TestPasswordWithLineBreakIsNotSent(t *testing.T) {
	for _, pw := range []string{"pw\nCHostSay x", "pw\rx", "pw\x00x"} {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		got := make(chan string, 4)
		go func() {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close()
			c.SetReadDeadline(time.Now().Add(400 * time.Millisecond))
			b, _ := io.ReadAll(c)
			got <- string(b)
		}()
		_, states, _ := floodClient(t, ln.Addr().String(), func(o *Options) {
			o.Password = func() (string, error) { return pw, nil }
			o.AuthRetry = time.Minute
		})
		waitState(t, states, StateAuthFailed)
		select {
		case s := <-got:
			if s != "" {
				t.Fatalf("password %q: the server received %q", pw, s)
			}
		case <-time.After(500 * time.Millisecond): // nobody even connected
		}
		ln.Close()
	}
}
