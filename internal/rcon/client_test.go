// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package rcon

import (
	"bufio"
	"context"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

const stx = "\x02"

// fakeServer is an in-process RCON server.
type fakeServer struct {
	ln       net.Listener
	password string
	mu       sync.Mutex
	conns    []net.Conn
	cmds     []string
}

func newFake(t *testing.T, password string) *fakeServer {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeServer{ln: ln, password: password}
	go f.accept()
	t.Cleanup(func() { ln.Close(); f.dropAll() })
	return f
}

func (f *fakeServer) addr() string { return f.ln.Addr().String() }

func (f *fakeServer) dropAll() {
	f.mu.Lock()
	for _, c := range f.conns {
		c.Close()
	}
	f.conns = nil
	f.mu.Unlock()
}

func (f *fakeServer) accept() {
	for {
		c, err := f.ln.Accept()
		if err != nil {
			return
		}
		f.mu.Lock()
		f.conns = append(f.conns, c)
		f.mu.Unlock()
		go f.serve(c)
	}
}

func (f *fakeServer) serve(c net.Conn) {
	defer c.Close()
	c.Write([]byte("v3" + stx + "18775" + stx + "Release 1.0.1250\n"))
	sc := bufio.NewScanner(c)
	authed := false
	for sc.Scan() {
		l := sc.Text()
		switch {
		case strings.HasPrefix(l, "a"):
			if l[1:] != f.password {
				c.Write([]byte("eAuthentication failed\n"))
				return
			}
			authed = true
			c.Write([]byte("aConn7\n"))
		case l == "s" && authed:
			c.Write([]byte("lPLAYER" + stx + "Enter;" + stx + `GDI,5,Jürgen` + "\n"))
		case strings.HasPrefix(l, "c") && authed:
			cmd := l[1:]
			f.mu.Lock()
			f.cmds = append(f.cmds, cmd)
			f.mu.Unlock()
			switch {
			case cmd == "GameInfo":
				c.Write([]byte("rMap" + stx + "CNC-Field" + stx + "Players" + stx + "2\nc\n"))
			case cmd == "Bad":
				c.Write([]byte("eUnknown command\n"))
			case cmd == "Hang":
			default:
				c.Write([]byte("c\n"))
			}
		}
	}
}

func (f *fakeServer) sawCommand(cmd string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.cmds {
		if c == cmd {
			return true
		}
	}
	return false
}

func startClient(t *testing.T, addr, pw string, lines chan []string) (*Client, chan State) {
	states := make(chan State, 64)
	c := New(Options{
		Addr:           addr,
		Password:       func() (string, error) { return pw, nil },
		OnLine:         func(f []string) { lines <- f },
		OnState:        func(s State, _ Banner) { states <- s },
		CommandTimeout: 300 * time.Millisecond,
		BackoffMin:     20 * time.Millisecond,
		BackoffMax:     50 * time.Millisecond,
		AuthRetry:      50 * time.Millisecond,
		Keepalive:      time.Hour,
	})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go c.Run(ctx)
	return c, states
}

func waitState(t *testing.T, ch chan State, want State) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case s := <-ch:
			if s == want {
				return
			}
		case <-deadline:
			t.Fatalf("never reached state %s", want)
		}
	}
}

func TestAuthExecLogAndBanner(t *testing.T) {
	f := newFake(t, "secret")
	lines := make(chan []string, 8)
	c, states := startClient(t, f.addr(), "secret", lines)
	waitState(t, states, StateOnline)
	st, b := c.State()
	if st != StateOnline || b.Build != 18775 || b.VersionName != "Release 1.0.1250" {
		t.Fatalf("state %s banner %+v", st, b)
	}
	rows, err := c.Exec(context.Background(), "GameInfo")
	if err != nil || len(rows) != 1 || rows[0][1] != "CNC-Field" || rows[0][3] != "2" {
		t.Fatalf("rows %v err %v", rows, err)
	}
	select {
	case l := <-lines:
		if l[2] != "GDI,5,Jürgen" {
			t.Fatalf("log line not unescaped: %q", l)
		}
	case <-time.After(time.Second):
		t.Fatal("no log line")
	}
	_, err = c.Exec(context.Background(), "Bad")
	if ge, ok := err.(*GameError); !ok || ge.Message != "Unknown command" {
		t.Fatalf("want GameError, got %v", err)
	}
	if _, err := c.Exec(context.Background(), "Hang"); err != ErrTimeout {
		t.Fatalf("want timeout, got %v", err)
	}
	// a timeout drops the connection (a late reply could not be told from the
	// next answer); the client reconnects by itself
	waitState(t, states, StateOffline)
	waitState(t, states, StateOnline)
	if _, err := c.Exec(context.Background(), "Ping"); err != nil {
		t.Fatalf("after timeout: %v", err)
	}
	if !f.sawCommand("Ping") {
		t.Fatal("server never saw Ping")
	}
}

func TestAuthFailed(t *testing.T) {
	f := newFake(t, "secret")
	_, states := startClient(t, f.addr(), "wrong", make(chan []string, 8))
	waitState(t, states, StateAuthFailed)
}

func TestReconnect(t *testing.T) {
	f := newFake(t, "pw")
	c, states := startClient(t, f.addr(), "pw", make(chan []string, 8))
	waitState(t, states, StateOnline)
	f.dropAll()
	waitState(t, states, StateOffline)
	waitState(t, states, StateOnline)
	if _, err := c.Exec(context.Background(), "GameInfo"); err != nil {
		t.Fatalf("after reconnect: %v", err)
	}
}

func TestNotConnected(t *testing.T) {
	c := New(Options{Addr: "127.0.0.1:1", Password: func() (string, error) { return "", nil }})
	if _, err := c.Exec(context.Background(), "x"); err != ErrNotConnected {
		t.Fatalf("got %v", err)
	}
}

func TestRejectsNewline(t *testing.T) {
	c := New(Options{Addr: "x", Password: func() (string, error) { return "", nil }})
	if _, err := c.Exec(context.Background(), "a\nb"); err == nil || err == ErrNotConnected {
		t.Fatalf("got %v", err)
	}
}
