// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package store

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
)

// fakeReply is what the fake server answers to one statement: rows of text values (the first row's length decides
// the columns), an error (SQLSTATE and message), or a bare command tag.
type fakeReply struct {
	cols []string
	oids []uint32 // per column; 25 (text) when missing
	rows [][]any  // string, or nil for NULL
	err  [2]string
	hang bool // no answer at all
	drop bool // the server closes the connection instead of answering
}

// fakePG is a PostgreSQL server that speaks just enough of the protocol (start-up, the simple query protocol) to
// show which statements a connection sends and to answer them from a script. Tests that need the real server's
// behaviour run on PANEL_TEST_DATABASE_URL; this one makes the statements and the decisions around them testable
// without it.
type fakePG struct {
	host, port string
	script     func(q string) fakeReply

	mu      sync.Mutex
	queries []string
	conns   int
	open    []net.Conn
}

// dropConns closes every connection from the server's side: the machine died, the network was cut.
func (f *fakePG) dropConns() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.open {
		c.Close()
	}
	f.open = nil
}

func newFakePG(t *testing.T, script func(q string) fakeReply) *fakePG {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakePG{script: script}
	f.host, f.port, _ = net.SplitHostPort(ln.Addr().String())
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { c.Close() })
			f.mu.Lock()
			f.conns++
			f.open = append(f.open, c)
			f.mu.Unlock()
			go f.serve(c)
		}
	}()
	return f
}

// config is the connection configuration of a client of this server: only the simple query protocol (the fake
// answers nothing else).
func (f *fakePG) config(t *testing.T) *pgx.ConnConfig {
	t.Helper()
	cfg, err := parsePGConfig("postgres://u:pw@" + f.host + ":" + f.port + "/d?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	cfg.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	return cfg
}

// seen returns the statements received so far.
func (f *fakePG) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.queries...)
}

// saw reports whether a statement containing all the parts was received.
func (f *fakePG) saw(parts ...string) bool {
	for _, q := range f.seen() {
		ok := true
		for _, p := range parts {
			if !strings.Contains(q, p) {
				ok = false
			}
		}
		if ok {
			return true
		}
	}
	return false
}

func msg(typ byte, body ...[]byte) []byte {
	n := 4
	for _, b := range body {
		n += len(b)
	}
	out := []byte{typ, 0, 0, 0, 0}
	binary.BigEndian.PutUint32(out[1:], uint32(n))
	for _, b := range body {
		out = append(out, b...)
	}
	return out
}

func cstr(s string) []byte { return append([]byte(s), 0) }

func i16(n int) []byte { return []byte{byte(n >> 8), byte(n)} }

func i32(n int) []byte {
	b := make([]byte, 4)
	binary.BigEndian.PutUint32(b, uint32(n))
	return b
}

func (f *fakePG) serve(c net.Conn) {
	defer c.Close()
	for { // the start-up: an SSL request is refused, then the start-up message
		var n [4]byte
		if _, err := io.ReadFull(c, n[:]); err != nil {
			return
		}
		body := make([]byte, binary.BigEndian.Uint32(n[:])-4)
		if _, err := io.ReadFull(c, body); err != nil {
			return
		}
		if binary.BigEndian.Uint32(body) == 80877103 {
			c.Write([]byte{'N'})
			continue
		}
		break
	}
	c.Write(msg('R', i32(0)))
	for _, kv := range [][2]string{{"server_version", "18.0"}, {"client_encoding", "UTF8"}, {"standard_conforming_strings", "on"}, {"integer_datetimes", "on"}} {
		c.Write(msg('S', cstr(kv[0]), cstr(kv[1])))
	}
	c.Write(msg('K', i32(4242), i32(7)))
	c.Write(msg('Z', []byte{'I'}))
	status := byte('I')
	for {
		var h [5]byte
		if _, err := io.ReadFull(c, h[:]); err != nil {
			return
		}
		body := make([]byte, binary.BigEndian.Uint32(h[1:])-4)
		if _, err := io.ReadFull(c, body); err != nil {
			return
		}
		switch h[0] {
		case 'X':
			return
		case 'Q':
			q := strings.TrimRight(string(body), "\x00")
			f.mu.Lock()
			f.queries = append(f.queries, q)
			f.mu.Unlock()
			if strings.TrimSpace(q) == ";" {
				c.Write(msg('I'))
				c.Write(msg('Z', []byte{status}))
				continue
			}
			r := fakeReply{}
			if f.script != nil {
				r = f.script(q)
			}
			switch {
			case r.drop:
				return
			case r.hang:
				io.Copy(io.Discard, c)
				return
			}
			lq := strings.ToLower(strings.TrimSpace(q))
			switch {
			case strings.HasPrefix(lq, "begin"):
				status = 'T'
			case strings.HasPrefix(lq, "commit"), strings.HasPrefix(lq, "rollback"):
				status = 'I'
			}
			switch {
			case r.err[0] != "":
				c.Write(msg('E', []byte{'S'}, cstr("ERROR"), []byte{'C'}, cstr(r.err[0]), []byte{'M'}, cstr(r.err[1]), []byte{0}))
			case len(r.cols) > 0:
				rd := i16(len(r.cols))
				for i, name := range r.cols {
					oid := uint32(25)
					if i < len(r.oids) {
						oid = r.oids[i]
					}
					rd = append(rd, cstr(name)...)
					rd = append(rd, i32(0)...)
					rd = append(rd, i16(0)...)
					rd = append(rd, i32(int(oid))...)
					rd = append(rd, i16(-1)...)
					rd = append(rd, i32(-1)...)
					rd = append(rd, i16(0)...)
				}
				c.Write(msg('T', rd))
				for _, row := range r.rows {
					dr := i16(len(row))
					for _, v := range row {
						if s, ok := v.(string); ok {
							dr = append(dr, i32(len(s))...)
							dr = append(dr, s...)
						} else {
							dr = append(dr, i32(-1)...)
						}
					}
					c.Write(msg('D', dr))
				}
				c.Write(msg('C', cstr("SELECT")))
			default:
				c.Write(msg('C', cstr("OK")))
			}
			c.Write(msg('Z', []byte{status}))
		}
	}
}

// The fake server answers what the tests below rely on.
func TestFakePGAnswersAScript(t *testing.T) {
	f := newFakePG(t, func(q string) fakeReply {
		return fakeReply{cols: []string{"a", "b"}, oids: []uint32{16, 25}, rows: [][]any{{"t", "x"}, {"f", nil}}}
	})
	c, err := pgx.ConnectConfig(context.Background(), f.config(t))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(context.Background())
	rows, err := c.Query(context.Background(), `SELECT a, b`)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for rows.Next() {
		var a bool
		var b *string
		if err := rows.Scan(&a, &b); err != nil {
			t.Fatal(err)
		}
		if b == nil {
			got = append(got, "null")
		} else {
			got = append(got, *b)
		}
	}
	if rows.Err() != nil || len(got) != 2 || got[0] != "x" || got[1] != "null" {
		t.Fatalf("%v %v", got, rows.Err())
	}
	if err := c.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
}
