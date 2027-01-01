// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/instance"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

type sseWriter struct {
	w  http.ResponseWriter
	rc *http.ResponseController
}

func newSSE(w http.ResponseWriter) *sseWriter {
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	s := &sseWriter{w: w, rc: http.NewResponseController(w)}
	s.deadline()
	w.WriteHeader(200)
	_ = s.rc.Flush() // a client that is gone ends the request
	return s
}

// deadline gives the next write sseWriteTimeout: a reader that stopped reading ends the stream instead of holding it.
func (s *sseWriter) deadline() { _ = s.rc.SetWriteDeadline(time.Now().Add(sseWriteTimeout)) }

func (s *sseWriter) event(name string, data any) error { return s.eventID(name, "", data) }

// eventID writes an event with an id; the browser sends the last one back as
// Last-Event-ID when it reconnects by itself.
func (s *sseWriter) eventID(name, id string, data any) error {
	b, err := json.Marshal(data)
	if err != nil {
		return err
	}
	s.deadline()
	if id != "" {
		if _, err := fmt.Fprintf(s.w, "id: %s\n", id); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(s.w, "event: %s\ndata: %s\n\n", name, b); err != nil {
		return err
	}
	return s.rc.Flush()
}

func (s *sseWriter) ping() error {
	s.deadline()
	if _, err := fmt.Fprint(s.w, ": ping\n\n"); err != nil {
		return err
	}
	return s.rc.Flush()
}

// pingEvery is the keep-alive interval; every tick also re-checks the session and whether the principal still
// holds the grants the stream began with (a group that lapsed or moved at the provider ends the stream within one
// tick, whatever the refresher does; the browser reconnects with its current access).
var pingEvery = 20 * time.Second

// sinceOf is the log resume cursor: ?since= or Last-Event-ID, the larger wins
// (an automatic reconnect still carries the old since in the URL). Line numbers
// belong to one instance run (Instance.Epoch): a client that names another one
// (?epoch=) saw lines of a replaced instance or an earlier run of the panel, so
// nothing of what it saw counts and the log starts over.
func sinceOf(r *http.Request, epoch string) int64 {
	if e := r.URL.Query().Get("epoch"); e != "" && e != epoch {
		return 0
	}
	since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
	if last, err := strconv.ParseInt(r.Header.Get("Last-Event-ID"), 10, 64); err == nil && last > since {
		since = last
	}
	return since
}

// replacedBy reports whether the fleet holds another instance than `old` for server id: its connection settings changed
// and a new one runs. The stream of the old one then ends and the browser opens it again against the new one. False
// while the fleet is between the two (Update stops the old instance, then starts the new one: the `server` event that
// follows says so) and when the server is gone (its stream stays for the fleet events; a reconnect would meet 404).
func (s *Server) replacedBy(id string, old *instance.Instance) bool {
	cur, ok := s.d.Fleet.Get(id)
	return ok && cur != old
}

// epochEvent tells the client which run of the instance the line numbers belong to; a client that knew another one
// clears its lines and starts over.
func (s *sseWriter) epoch(in *instance.Instance) error {
	return s.event("epoch", map[string]string{"epoch": in.Epoch()})
}

// lineFor renders a log line for the principal: identifiers become tags
// unless players.view_identifiers holds on the server.
func (s *Server) lineFor(l instance.LogLine, ident bool) instance.LogLine {
	if ident {
		return l
	}
	return l.Redacted(s.d.Keys)
}

func (s *Server) detailFor(r *http.Request, in *instance.Instance) instance.Detail {
	d := in.Detail()
	if !s.seesIdentifiers(r, in.Config().ID) {
		d = d.Redacted(s.d.Keys)
	}
	if !s.pr(r).Can(rbac.ServersUpdateCommand, "", nil) {
		d = d.WithoutUpdateCommand()
	}
	return d
}

// events is the one stream a tab needs: fleet changes (servers, server,
// removed) of the servers the principal may see and, with
// ?server=<id>[&since=<seq>], that server's detail and log lines too. Every
// subscriber is filtered and redacted on its own: nothing is shared between
// principals.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	release := s.streamSlot(w, r)
	if release == nil {
		return
	}
	defer release()
	var in *instance.Instance
	var sid string
	logOK := false
	if id := r.URL.Query().Get("server"); id != "" {
		var ok bool
		if in, ok = s.d.Fleet.Get(id); !ok || !s.can(r, rbac.ServersView, id) {
			writeErr(w, 404, "not_found", nil)
			return
		}
		sid = id
		logOK = s.can(r, rbac.LogView, id)
	}
	initial, ch, cancel := s.d.Fleet.Subscribe()
	defer cancel()
	// A nil channel blocks forever in select: no server selected, no case.
	var changed <-chan struct{}
	var live <-chan instance.LogLine
	var backlog []instance.LogLine
	if in != nil {
		var c1, c2 func()
		changed, c1 = in.SubscribeDetail()
		defer c1()
		if logOK {
			backlog, live, c2 = in.SubscribeLog(sinceOf(r, in.Epoch()))
			defer c2()
		}
	}
	// the servers this subscriber has been told about; `removed` goes only to those
	seen := map[string]bool{}
	list := []instance.Summary{}
	for _, sum := range initial {
		if s.can(r, rbac.ServersView, sum.ID) {
			list = append(list, sum)
			seen[sum.ID] = true
		}
	}
	sse := newSSE(w)
	if sse.event("servers", list) != nil {
		return
	}
	if in != nil {
		d := s.detailFor(r, in)
		if s.seesIdentifiers(r, sid) && hasIdentifiers(in.Detail()) {
			s.openedIdentifiers(r, sid, "events")
		}
		if logOK && sse.epoch(in) != nil {
			return
		}
		if sse.event("detail", d) != nil {
			return
		}
		ident := s.seesIdentifiers(r, sid)
		for _, l := range backlog {
			if sse.eventID("line", strconv.FormatInt(l.Seq, 10), s.lineFor(l, ident)) != nil {
				return
			}
		}
	}
	tick := time.NewTicker(pingEvery)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.d.Stopping: // the panel stops: every stream ends at once
			return
		case e, ok := <-ch:
			if !ok { // fell behind: the client reconnects and gets a fresh list
				return
			}
			switch e.Name {
			case "server":
				sum, _ := e.Data.(instance.Summary)
				if !s.can(r, rbac.ServersView, sum.ID) {
					continue
				}
				seen[sum.ID] = true
			case "removed":
				id, _ := e.Data.(map[string]string)["id"]
				if !seen[id] {
					continue
				}
				delete(seen, id)
			}
			if sse.event(e.Name, e.Data) != nil {
				return
			}
			// the new instance of this stream's server is running (its old one ended while the fleet was between the two)
			if in != nil && e.Name == "server" && s.replacedBy(sid, in) {
				return
			}
		case _, ok := <-changed:
			if !ok { // the instance ended: replaced (end the stream, the client reconnects) or the server was removed
				if s.replacedBy(sid, in) {
					return
				}
				changed, live = nil, nil
				continue
			}
			if sse.event("detail", s.detailFor(r, in)) != nil {
				return
			}
		case l, ok := <-live:
			if !ok {
				if s.replacedBy(sid, in) {
					return
				}
				changed, live = nil, nil
				continue
			}
			if sse.eventID("line", strconv.FormatInt(l.Seq, 10), s.lineFor(l, s.seesIdentifiers(r, sid))) != nil {
				return
			}
		case <-tick.C:
			if !s.streamLive(r) || sse.ping() != nil {
				return
			}
		}
	}
}

// detailStream pushes one server's ServerDetail: once on connect, then on every change.
func (s *Server) detailStream(w http.ResponseWriter, r *http.Request, in *instance.Instance) {
	release := s.streamSlot(w, r)
	if release == nil {
		return
	}
	defer release()
	changed, cancel := in.SubscribeDetail()
	defer cancel()
	sid := in.Config().ID
	sse := newSSE(w)
	if s.seesIdentifiers(r, sid) && hasIdentifiers(in.Detail()) {
		s.openedIdentifiers(r, sid, "stream")
	}
	if sse.event("detail", s.detailFor(r, in)) != nil {
		return
	}
	tick := time.NewTicker(pingEvery)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.d.Stopping: // the panel stops: every stream ends at once
			return
		case _, ok := <-changed:
			if !ok { // the server was removed or the panel stops
				return
			}
			if sse.event("detail", s.detailFor(r, in)) != nil {
				return
			}
		case <-tick.C:
			if !s.streamLive(r) || sse.ping() != nil {
				return
			}
		}
	}
}

// logStream streams one server's log: the ring first, then live lines.
func (s *Server) logStream(w http.ResponseWriter, r *http.Request, in *instance.Instance) {
	release := s.streamSlot(w, r)
	if release == nil {
		return
	}
	defer release()
	backlog, live, cancel := in.SubscribeLog(sinceOf(r, in.Epoch()))
	defer cancel()
	sid := in.Config().ID
	if s.seesIdentifiers(r, sid) {
		s.openedIdentifiers(r, sid, "log")
	}
	sse := newSSE(w)
	for _, l := range backlog {
		if sse.eventID("line", strconv.FormatInt(l.Seq, 10), s.lineFor(l, s.seesIdentifiers(r, sid))) != nil {
			return
		}
	}
	tick := time.NewTicker(pingEvery)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.d.Stopping: // the panel stops: every stream ends at once
			return
		case l, ok := <-live:
			if !ok {
				return
			}
			if sse.eventID("line", strconv.FormatInt(l.Seq, 10), s.lineFor(l, s.seesIdentifiers(r, sid))) != nil {
				return
			}
		case <-tick.C:
			if !s.streamLive(r) || sse.ping() != nil {
				return
			}
		}
	}
}
