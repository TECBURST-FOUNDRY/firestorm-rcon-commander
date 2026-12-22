// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package rcon

import (
	"bufio"
	"context"
	"errors"
	"net"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// scriptServer accepts any number of connections; handler writes the reply
// to one command.
func scriptServer(t *testing.T, handler func(c net.Conn, cmd string)) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				c.Write([]byte("v3\x0218775\x02R\n"))
				sc := bufio.NewScanner(c)
				for sc.Scan() {
					l := sc.Text()
					switch {
					case strings.HasPrefix(l, "a"):
						c.Write([]byte("aConn1\n"))
					case strings.HasPrefix(l, "c"):
						go handler(c, l[1:])
					}
				}
			}()
		}
	}()
	return ln.Addr().String()
}

func runClient(t *testing.T, addr string) (*Client, context.Context) {
	t.Helper()
	cl := New(Options{Addr: addr, Password: func() (string, error) { return "x", nil },
		CommandTimeout: 100 * time.Millisecond, BackoffMin: 10 * time.Millisecond, BackoffMax: 20 * time.Millisecond, Keepalive: time.Hour})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go cl.Run(ctx)
	for i := 0; i < 100; i++ {
		if s, _ := cl.State(); s == StateOnline {
			return cl, ctx
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("never online")
	return nil, nil
}

// C1: a reply that arrives after a timeout must never be taken for the
// answer to the next command.
func TestLateReplyNeverAnswersNextCommand(t *testing.T) {
	addr := scriptServer(t, func(c net.Conn, cmd string) {
		if cmd == "Slow" {
			time.Sleep(150 * time.Millisecond) // answers after the 100ms timeout
		} else {
			time.Sleep(80 * time.Millisecond) // the next command is still in flight then
		}
		c.Write([]byte("r" + cmd + "-answer\nc\n"))
	})
	cl, ctx := runClient(t, addr)
	if _, err := cl.Exec(ctx, "Slow"); !errors.Is(err, ErrTimeout) {
		t.Fatalf("Slow: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	got := false
	for time.Now().Before(deadline) {
		rows, err := cl.Exec(ctx, "GameInfo")
		if err == nil {
			if len(rows) != 1 || rows[0][0] != "GameInfo-answer" {
				t.Fatalf("GameInfo got %v", rows)
			}
			got = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !got {
		t.Fatal("client never recovered")
	}
	time.Sleep(300 * time.Millisecond) // the late Slow reply would land now
	rows, err := cl.Exec(ctx, "ClientVarList")
	if err != nil || len(rows) != 1 || rows[0][0] != "ClientVarList-answer" {
		t.Fatalf("ClientVarList got %v %v", rows, err)
	}
}

// A caller who gives up gets his answer at once, but the command keeps its place: the connection stays, and the
// next command is not answered with the reply of the one given up.
func TestCancelledCommandKeepsConnectionUntilItsReply(t *testing.T) {
	addr := scriptServer(t, func(c net.Conn, cmd string) {
		if cmd == "Slow" {
			time.Sleep(60 * time.Millisecond) // inside the 100 ms command timeout
		}
		c.Write([]byte("r" + cmd + "-answer\nc\n"))
	})
	cl, ctx := runClient(t, addr)
	cctx, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	t0 := time.Now()
	if _, err := cl.Exec(cctx, "Slow"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Slow: %v", err)
	}
	if d := time.Since(t0); d > 50*time.Millisecond {
		t.Errorf("the caller waited %v after his context ended", d)
	}
	rows, err := cl.Exec(ctx, "Next")
	if err != nil || len(rows) != 1 || rows[0][0] != "Next-answer" {
		t.Fatalf("Next got %v %v (the reply of the abandoned command must not answer it)", rows, err)
	}
	if s, _ := cl.State(); s != StateOnline {
		t.Errorf("state %s: the connection was dropped", s)
	}
	if n := cl.dials.Load(); n != 1 {
		t.Errorf("%d connections made, want 1", n)
	}
}

// When the reply of an abandoned command never comes, the timeout drops the connection and nothing stays behind.
func TestAbandonedCommandWithoutReplyIsDroppedAtTimeout(t *testing.T) {
	addr := scriptServer(t, func(c net.Conn, cmd string) {
		if cmd == "Hang" {
			return
		}
		c.Write([]byte("r" + cmd + "-answer\nc\n"))
	})
	cl, ctx := runClient(t, addr)
	before := runtime.NumGoroutine()
	cctx, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	if _, err := cl.Exec(cctx, "Hang"); err == nil {
		t.Fatal("expected cancel error")
	}
	for i := 0; i < 100; i++ {
		rows, err := cl.Exec(ctx, "Next")
		if err == nil {
			if rows[0][0] != "Next-answer" {
				t.Fatalf("got %v", rows)
			}
			break
		}
		if i == 99 {
			t.Fatal("no recovery")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if n := cl.dials.Load(); n < 2 {
		t.Errorf("%d connections: the timeout did not drop the silent one", n)
	}
	for i := 0; i < 100 && runtime.NumGoroutine() > before+2; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n > before+2 {
		t.Errorf("%d goroutines, %d before: one outlived the connection", n, before)
	}
}

// The connection ends while a command nobody waits for is out: its goroutine goes with the connection, long
// before CommandTimeout, and the slot is free again.
func TestAbandonedCommandEndsWithTheConnection(t *testing.T) {
	var cn atomic.Value
	addr := scriptServer(t, func(c net.Conn, cmd string) {
		cn.Store(c)
	})
	cl := New(Options{Addr: addr, Password: func() (string, error) { return "x", nil },
		CommandTimeout: time.Hour, BackoffMin: time.Hour, Keepalive: time.Hour})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go cl.Run(ctx)
	for i := 0; i < 100; i++ {
		if s, _ := cl.State(); s == StateOnline {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cctx, ccancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer ccancel()
	cl.Exec(cctx, "Hang")
	for cn.Load() == nil {
		time.Sleep(5 * time.Millisecond)
	}
	cn.Load().(net.Conn).Close() // the game goes away
	deadline := time.Now().Add(2 * time.Second)
	for len(cl.sem) != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if len(cl.sem) != 0 {
		t.Fatal("the slot is still held after the connection ended")
	}
}

func TestExecWaitingForSlotHonoursContext(t *testing.T) {
	addr := scriptServer(t, func(c net.Conn, cmd string) {
		time.Sleep(time.Hour)
	})
	cl, ctx := runClient(t, addr)
	cl.opt.CommandTimeout = 2 * time.Second
	go cl.Exec(ctx, "Hang")
	time.Sleep(50 * time.Millisecond)
	cctx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := cl.Exec(cctx, "Queued")
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > time.Second {
		t.Fatalf("%v after %v", err, time.Since(start))
	}
}

// A stray 'c' after an error row must not complete the next command.
func TestStrayCompletionAfterErrorRow(t *testing.T) {
	addr := scriptServer(t, func(c net.Conn, cmd string) {
		switch cmd {
		case "Bad":
			c.Write([]byte("eUnknown command\n"))
			time.Sleep(30 * time.Millisecond)
			c.Write([]byte("c\n"))
		default:
			time.Sleep(60 * time.Millisecond)
			c.Write([]byte("r" + cmd + "-answer\nc\n"))
		}
	})
	cl, ctx := runClient(t, addr)
	var ge *GameError
	if _, err := cl.Exec(ctx, "Bad"); !errors.As(err, &ge) {
		t.Fatalf("Bad: %v", err)
	}
	rows, err := cl.Exec(ctx, "Next")
	if err != nil || len(rows) != 1 || rows[0][0] != "Next-answer" {
		t.Fatalf("Next got %v %v", rows, err)
	}
}
