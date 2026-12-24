// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/chatmod"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

// The optional chat moderation (docs/chat-moderation.md, docs/api.md). The key of the service is written only, never
// returned, logged or audited. The scores and the reason of the service reach a person only with a verdict of a person.

const (
	maxChatURL = 2048
	maxChatKey = 512
)

// chatSettingsBody is what GET and PUT /api/chat-moderation answer.
type chatSettingsBody struct {
	Enabled    bool        `json:"enabled"`
	Address    string      `json:"url"`
	KeySet     bool        `json:"keySet"`
	State      string      `json:"state"`
	StateSince time.Time   `json:"stateSince"`
	Dropped    int64       `json:"dropped"`
	Skipped    int64       `json:"skipped"`
	Waiting    int         `json:"waiting"`
	Open       int         `json:"open"`
	Deletions  chatDelBody `json:"deletions"`
}

type chatDelBody struct {
	Pending int               `json:"pending"`
	Refused []chatmod.Refusal `json:"refused"`
}

func (s *Server) chatSettings(w http.ResponseWriter, r *http.Request) {
	if s.d.Chat == nil {
		writeErr(w, 404, "not_found", nil)
		return
	}
	st, err := s.d.Chat.Status()
	if err != nil {
		writeInternal(w, err)
		return
	}
	refused := st.Refused
	if refused == nil {
		refused = []chatmod.Refusal{}
	}
	writeJSON(w, 200, chatSettingsBody{Enabled: st.Enabled, Address: st.Address(), KeySet: st.KeySet, State: st.State, StateSince: st.Since.UTC(),
		Dropped: st.Dropped, Skipped: st.Skipped, Waiting: st.Waiting, Open: st.Open, Deletions: chatDelBody{Pending: st.Pending, Refused: refused}})
}

// noToken refuses an API token: the settings of chat moderation are for a person at a session.
func (s *Server) noToken(w http.ResponseWriter, r *http.Request) bool {
	if p := s.pr(r); p != nil && p.Token != nil {
		writeErr(w, 403, "forbidden", map[string]string{"reason": "token"})
		return false
	}
	return true
}

// validKey says whether text can be a key: printable ASCII without a space, so that it can travel in a header.
func validKey(k string) bool {
	if len(k) > maxChatKey {
		return false
	}
	for i := 0; i < len(k); i++ {
		if k[i] < 0x21 || k[i] > 0x7e {
			return false
		}
	}
	return true
}

// chatAddress checks an address field and returns it normalised ("" is allowed: none). ok false: the answer is written.
func chatAddress(w http.ResponseWriter, raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", true
	}
	if len(raw) > maxChatURL {
		writeErr(w, 400, "bad_request", map[string]string{"field": "url"})
		return "", false
	}
	u, err := chatmod.ParseURL(raw)
	if err != nil {
		writeErr(w, 400, "bad_request", map[string]string{"field": "url"})
		return "", false
	}
	return u.String(), true
}

// chatKeyField checks a key field (nil: not given) and returns it trimmed.
func chatKeyField(w http.ResponseWriter, k *string) (*string, bool) {
	if k == nil {
		return nil, true
	}
	t := strings.TrimSpace(*k)
	if !validKey(t) {
		writeErr(w, 400, "bad_request", map[string]string{"field": "key"})
		return nil, false
	}
	return &t, true
}

// failChat maps the errors of a save or a test to codes.
func failChat(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, chatmod.ErrURL):
		writeErr(w, 400, "bad_request", map[string]string{"field": "url"})
	case errors.Is(err, chatmod.ErrKeyNeeded):
		writeErr(w, 409, "key_needed", nil)
	case errors.Is(err, chatmod.ErrDeletionsPending):
		writeErr(w, 409, "deletions_pending", nil)
	case errors.Is(err, chatmod.ErrServiceInUse):
		writeErr(w, 409, "service_in_use", nil)
	case errors.Is(err, chatmod.ErrIncomplete):
		writeErr(w, 409, "incomplete", nil)
	default:
		writeInternal(w, err)
	}
}

func (s *Server) chatSave(w http.ResponseWriter, r *http.Request) {
	if s.d.Chat == nil {
		writeErr(w, 404, "not_found", nil)
		return
	}
	if !s.noToken(w, r) {
		return
	}
	var in struct {
		Enabled    *bool   `json:"enabled"`
		Address    *string `json:"url"`
		Key        *string `json:"key"`
		NewService bool    `json:"newService"`
	}
	if !decode(w, r, &in) {
		return
	}
	switch {
	case in.Enabled == nil:
		writeErr(w, 400, "bad_request", map[string]string{"field": "enabled"})
		return
	case in.Address == nil:
		writeErr(w, 400, "bad_request", map[string]string{"field": "url"})
		return
	}
	addr, ok := chatAddress(w, *in.Address)
	if !ok {
		return
	}
	key, ok := chatKeyField(w, in.Key)
	if !ok {
		return
	}
	// whatever the save changes, it takes a fresh login: it decides what is sent where and what a service may keep
	if !s.needFresh(w, r) {
		return
	}
	old, oldKey := s.d.Chat.Settings()
	confirming := s.d.Chat.Confirms(addr, key) // saving the same address without a key accepts a service that answers under another name
	if err := s.d.Chat.Save(chatmod.SaveInput{Enabled: *in.Enabled, URL: addr, Key: key, NewService: in.NewService}); err != nil {
		failChat(w, err)
		return
	}
	s.audit(r, audit.ChatModerationUpdate, "", "", chatChanges(old, oldKey, *in.Enabled, addr, key, confirming))
	s.chatSettings(w, r)
}

// chatChanges says what a save changed, for the audit log: the switch, the host of the address (never the path), and
// only whether the key was set, replaced or removed, never the key.
func chatChanges(old chatmod.Settings, oldKey, enabled bool, addr string, key *string, confirmed bool) string {
	var out []string
	if enabled != old.Enabled {
		out = append(out, fmt.Sprintf("enabled=%t", enabled))
	}
	if addr != old.Address() {
		host := "none"
		if u, err := chatmod.ParseURL(addr); err == nil {
			host = u.Host
		}
		out = append(out, "host="+host)
	}
	if key != nil {
		switch {
		case *key == "":
			out = append(out, "key=removed")
		case oldKey:
			out = append(out, "key=replaced")
		default:
			out = append(out, "key=set")
		}
	}
	if confirmed {
		out = append(out, "confirmed=other_client")
	}
	if len(out) == 0 {
		return "no change"
	}
	return strings.Join(out, " ")
}

// chatTestAnswer is the answer of the connection test: a code, never the text of the service.
type chatTestAnswer struct {
	OK           bool   `json:"ok"`
	ContextReady bool   `json:"contextReady"`
	Error        string `json:"error,omitempty"`
}

func (s *Server) chatTest(w http.ResponseWriter, r *http.Request) {
	if s.d.Chat == nil {
		writeErr(w, 404, "not_found", nil)
		return
	}
	if !s.noToken(w, r) {
		return
	}
	var in struct {
		Address *string `json:"url"`
		Key     *string `json:"key"`
	}
	if !decode(w, r, &in) {
		return
	}
	addr := ""
	if in.Address != nil {
		var ok bool
		if addr, ok = chatAddress(w, *in.Address); !ok {
			return
		}
	}
	key, ok := chatKeyField(w, in.Key)
	if !ok {
		return
	}
	k := ""
	if key != nil {
		k = *key
	}
	// a key typed here goes to the address typed here, and the stored key goes to the stored address only: either way a
	// request leaves for a place of the person's choosing, so it takes a fresh login
	cur, _ := s.d.Chat.Settings()
	if k != "" || addr != "" && addr != cur.Address() {
		if !s.needFresh(w, r) {
			return
		}
	}
	res, err := s.d.Chat.Test(r.Context(), addr, k)
	if err != nil {
		failChat(w, err)
		return
	}
	writeJSON(w, 200, chatTestAnswer{OK: res.OK, ContextReady: res.ContextReady, Error: res.Code})
}

func (s *Server) chatResend(w http.ResponseWriter, r *http.Request) {
	if s.d.Chat == nil {
		writeErr(w, 404, "not_found", nil)
		return
	}
	if !s.noToken(w, r) {
		return
	}
	// either the deletions that went through after a time (the service was restored from a backup), or the refused ones
	var in struct {
		Since   string `json:"since"`
		Refused bool   `json:"refused"`
	}
	if !decode(w, r, &in) {
		return
	}
	var n int
	var err error
	detail := ""
	switch {
	case in.Refused && in.Since != "":
		writeErr(w, 400, "bad_request", map[string]string{"field": "since"})
		return
	case in.Refused:
		n, err = s.d.Chat.ResendRefused()
		detail = fmt.Sprintf("count=%d refused=true", n)
	default:
		since, perr := time.Parse(time.RFC3339, in.Since)
		if perr != nil || since.Year() < 2000 {
			writeErr(w, 400, "bad_request", map[string]string{"field": "since"})
			return
		}
		n, err = s.d.Chat.Resend(since)
		detail = fmt.Sprintf("count=%d since=%s", n, since.UTC().Format(time.RFC3339))
	}
	if err != nil {
		writeInternal(w, err)
		return
	}
	s.audit(r, audit.ChatModerationResend, "", "", detail)
	writeJSON(w, 200, map[string]int{"count": n})
}

func (s *Server) chatDiscard(w http.ResponseWriter, r *http.Request) {
	if s.d.Chat == nil {
		writeErr(w, 404, "not_found", nil)
		return
	}
	if !s.noToken(w, r) {
		return
	}
	n, err := s.d.Chat.Discard()
	if err != nil {
		writeInternal(w, err)
		return
	}
	s.audit(r, audit.ChatModerationDiscard, "", "", fmt.Sprintf("count=%d", n))
	writeJSON(w, 200, map[string]int{"count": n})
}

// ---- the review list ----

// chatMessage is one line of a check as the log shows it (names and texts of players, identifiers already removed).
type chatMessage struct {
	Name    string `json:"name"`
	Team    string `json:"team"`
	Text    string `json:"text"`
	Seconds int    `json:"seconds"`
	Target  bool   `json:"target"`
}

type chatRating struct {
	Score     float64 `json:"score"`
	Threshold float64 `json:"threshold"`
	Flagged   bool    `json:"flagged"`
}

// chatResult is what the service said. It is part of an item only once a person decided: before that, neither the scores nor
// the reason nor the language nor the model leave the server.
type chatResult struct {
	Review   string      `json:"review"`
	Language string      `json:"language"`
	Abuse    *chatRating `json:"abuse"`
	Spam     *chatRating `json:"spam"`
	Model    string      `json:"model"`
}

type chatItem struct {
	ID           string        `json:"id"`
	ServerID     string        `json:"serverId"`
	TS           time.Time     `json:"ts"`
	Channel      string        `json:"channel"`
	Messages     []chatMessage `json:"messages"`
	State        string        `json:"state"`
	Verdict      *string       `json:"verdict"`
	VerdictBy    *string       `json:"verdictBy"`
	VerdictAt    *time.Time    `json:"verdictAt"`
	VerdictState *string       `json:"verdictState"`
	Result       *chatResult   `json:"result"`
}

func ratingOf(r *chatmod.Rating) *chatRating {
	if r == nil {
		return nil
	}
	return &chatRating{Score: r.Score, Threshold: r.Threshold, Flagged: r.Flagged}
}

// chatItemOf makes the item of a check. The result is built only when a verdict exists and the service has answered.
func chatItemOf(c chatmod.Check) chatItem {
	it := chatItem{ID: c.ID, ServerID: c.ServerID, TS: c.TS.UTC(), Channel: c.Channel, State: c.State, Messages: make([]chatMessage, 0, len(c.Messages))}
	for _, m := range c.Messages {
		it.Messages = append(it.Messages, chatMessage{Name: m.Name, Team: m.Team, Text: m.Text, Seconds: m.Seconds, Target: m.Target})
	}
	if c.Verdict == "" {
		return it
	}
	at := c.VerdictAt.UTC()
	it.Verdict, it.VerdictBy, it.VerdictAt = &c.Verdict, &c.VerdictBy, &at
	if c.VerdictState != "" {
		it.VerdictState = &c.VerdictState
	}
	if c.State == chatmod.CheckScored && c.Scores != nil {
		it.Result = &chatResult{Review: c.Review, Language: c.Language, Abuse: ratingOf(c.Scores.Abuse), Spam: ratingOf(c.Scores.Spam), Model: c.Model}
	}
	return it
}

// chatServers returns the servers whose chat the principal may review and see.
func (s *Server) chatServers(r *http.Request) []string {
	vis := s.visible(r)
	out := []string{}
	for _, id := range s.d.RBAC.ServersWith(s.pr(r).Principal, rbac.ChatReview) {
		if vis[id] {
			out = append(out, id)
		}
	}
	return out
}

// intParam reads a whole number between lo and hi from the query; absent is def. ok false: the answer is written.
func intParam(w http.ResponseWriter, r *http.Request, name string, def, lo, hi int) (int, bool) {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return def, true
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < lo || n > hi {
		writeErr(w, 400, "bad_request", map[string]string{"field": name})
		return 0, false
	}
	return n, true
}

func (s *Server) chatReviews(w http.ResponseWriter, r *http.Request) {
	if s.d.Chat == nil {
		writeErr(w, 404, "not_found", nil)
		return
	}
	q := r.URL.Query()
	view := q.Get("view")
	switch view {
	case "":
		view = "open"
	case "open", "other", "done":
	default:
		writeErr(w, 400, "bad_request", map[string]string{"field": "view"})
		return
	}
	limit, ok := intParam(w, r, "limit", 50, 1, 200)
	if !ok {
		return
	}
	offset, ok := intParam(w, r, "offset", 0, 0, 1<<30)
	if !ok {
		return
	}
	servers := s.chatServers(r)
	if id := q.Get("server"); id != "" {
		if _, known := s.d.Fleet.Get(id); !known || !s.can(r, rbac.ServersView, id) {
			writeErr(w, 404, "not_found", nil)
			return
		}
		if !s.can(r, rbac.ChatReview, id) {
			writeErr(w, 403, "forbidden", nil)
			return
		}
		servers = []string{id}
	}
	checks, total, open, err := s.d.Chat.List(chatmod.Filter{View: view, Servers: servers, Limit: limit, Offset: offset})
	if err != nil {
		writeInternal(w, err)
		return
	}
	items := make([]chatItem, 0, len(checks))
	for _, c := range checks {
		items = append(items, chatItemOf(c))
	}
	w.Header().Set("X-Total-Count", strconv.Itoa(total))
	writeJSON(w, 200, map[string]any{"items": items, "total": total, "open": open})
}

var checkID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func (s *Server) chatVerdict(w http.ResponseWriter, r *http.Request) {
	if s.d.Chat == nil {
		writeErr(w, 404, "not_found", nil)
		return
	}
	var in struct {
		Verdict string `json:"verdict"`
	}
	if !decode(w, r, &in) {
		return
	}
	id, check := r.PathValue("id"), r.PathValue("check")
	if !checkID.MatchString(check) { // the ids are made here; anything else is no check (and never goes to the database)
		writeErr(w, 404, "check_not_found", nil)
		return
	}
	c, err := s.d.Chat.SetVerdict(id, check, in.Verdict, s.actor(r))
	switch {
	case errors.Is(err, chatmod.ErrBadVerdict):
		writeErr(w, 400, "bad_request", map[string]string{"field": "verdict"})
		return
	case errors.Is(err, chatmod.ErrNoCheck):
		writeErr(w, 404, "check_not_found", nil)
		return
	case errors.Is(err, chatmod.ErrOff):
		writeErr(w, 409, "off", nil)
		return
	case err != nil:
		writeInternal(w, err)
		return
	}
	s.audit(r, audit.ChatReview, id, c.ID, c.Verdict)
	writeJSON(w, 200, chatItemOf(c))
}
