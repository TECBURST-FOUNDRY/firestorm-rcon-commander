// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Package rcontest is an in-process fake RCON server for tests of the
// packages that talk to a game server, and of the game server of the browser
// test (scripts/browsertest). (internal/rcon's own tests carry a
// smaller copy to avoid an import cycle in test code.)
package rcontest

import (
	"bufio"
	"net"
	"strings"
	"sync"
	"testing"
)

const stx = "\x02"

// Server is a fake game server.
type Server struct {
	Password string
	Build    string
	// Handler answers a command: rows (fields joined with STX) or an error text.
	Handler func(cmd string) (rows [][]string, errText string)

	ln    net.Listener
	mu    sync.Mutex
	conns []net.Conn
	cmds  []string
}

// New starts the server on a random local port.
func New(t testing.TB, password string) *Server {
	s, err := Listen("127.0.0.1:0", password)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.ln.Close(); s.DropAll() })
	return s
}

// Listen starts the server on an address, for a program of its own.
func Listen(addr, password string) (*Server, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	s := &Server{Password: password, Build: "18775", ln: ln,
		Handler: func(string) ([][]string, string) { return nil, "" }}
	go s.accept()
	return s, nil
}

// SetHandler replaces the handler while clients are connected.
func (s *Server) SetHandler(h func(cmd string) ([][]string, string)) {
	s.mu.Lock()
	s.Handler = h
	s.mu.Unlock()
}

// CurrentHandler returns the handler in use.
func (s *Server) CurrentHandler() func(cmd string) ([][]string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Handler
}

// Addr is host:port.
func (s *Server) Addr() string { return s.ln.Addr().String() }

// Port is the TCP port.
func (s *Server) Port() int { return s.ln.Addr().(*net.TCPAddr).Port }

// DropAll closes all client connections.
func (s *Server) DropAll() {
	s.mu.Lock()
	for _, c := range s.conns {
		c.Close()
	}
	s.conns = nil
	s.mu.Unlock()
}

// Commands returns the commands received so far.
func (s *Server) Commands() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.cmds...)
}

// Emit sends a log line (fields joined with STX) to all connections.
func (s *Server) Emit(fields ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.conns {
		c.Write([]byte("l" + strings.Join(fields, stx) + "\n"))
	}
}

func (s *Server) accept() {
	for {
		c, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		s.conns = append(s.conns, c)
		s.mu.Unlock()
		go s.serve(c)
	}
}

func (s *Server) serve(c net.Conn) {
	defer c.Close()
	c.Write([]byte("v3" + stx + s.Build + stx + "Release 1.0.1250\n"))
	sc := bufio.NewScanner(c)
	authed := false
	for sc.Scan() {
		l := sc.Text()
		switch {
		case strings.HasPrefix(l, "a"):
			if l[1:] != s.Password {
				c.Write([]byte("eAuthentication failed\n"))
				return
			}
			authed = true
			c.Write([]byte("aConn7\n"))
		case strings.HasPrefix(l, "c") && authed:
			cmd := l[1:]
			s.mu.Lock()
			s.cmds = append(s.cmds, cmd)
			h := s.Handler
			s.mu.Unlock()
			rows, e := h(cmd)
			if e != "" {
				c.Write([]byte("e" + e + "\n"))
				continue
			}
			for _, r := range rows {
				c.Write([]byte("r" + strings.Join(r, stx) + "\n"))
			}
			c.Write([]byte("c\n"))
		}
	}
}
