// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Package chatmodtest is a fake chat moderation service for tests: an httptest server that checks what it is sent the
// way the real service does (the limits, the form of the keys and of the author numbers, the marked message at second
// 0, fields it does not know are refused, the same status and error codes) and keeps what it is given in memory. It
// stores nothing on disk and talks to nobody. It does not import internal/chatmod, so the tests of that package and
// of later steps (erasing a person, the API) can all use it. Tests only; invented messages only.
package chatmodtest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// The limits of the service.
const (
	MaxBefore    = 3
	MaxAfter     = 2
	MaxKeys      = 64
	MaxSeconds   = 3600
	MaxTextChars = 4000
	MaxBody      = 1 << 20
)

// Message is one line of a check as the service receives it.
type Message struct {
	Author  string `json:"author"`
	Seconds int    `json:"seconds"`
	Text    string `json:"text"`
	Target  bool   `json:"target,omitempty"`
}

// Check is a request to POST /v1/checks.
type Check struct {
	ID         string              `json:"id"`
	Source     string              `json:"source"`
	Channel    string              `json:"channel"`
	Messages   []Message           `json:"messages"`
	AuthorKeys map[string][]string `json:"author_keys"`
	Language   *string             `json:"language,omitempty"`
}

// Verdict is what the fake answers for a check: scores and why a person should look. Scorer returns it.
type Verdict struct {
	Abuse, Spam                float64
	AbuseThreshold, SpamThresh float64
	Review                     string // "flagged", "borderline", "sample" or ""
	NoSpam                     bool   // the small model answered: spam is null
	Language                   string
	Model                      string
}

// Call is one request the server received.
type Call struct {
	Method, Path, Auth string
	Header             http.Header
	Body               string
}

// Reply replaces the answer of the service to the next request (Server.Enqueue).
type Reply struct {
	Status int
	Header map[string]string
	Body   string
	// Code is the "code" of an error body made for Status when Body is empty ("" = the usual code of the status,
	// "-" = none, as a proxy answers).
	Code string
	// Block holds the request until it is closed (a service that does not answer in time).
	Block <-chan struct{}
}

type stored struct {
	client  string
	check   Check
	digest  string
	answer  Verdict
	verdict string
	keys    []string
}

// Server is the fake service.
type Server struct {
	*httptest.Server

	mu sync.Mutex
	// Keys maps an API key to the name it belongs to (a check belongs to that name).
	keys map[string]string
	// Scorer decides the answer for a new check; the default scores 0.05 and draws no review.
	Scorer func(Check) Verdict
	// ContextReady is what GET /v1/status says.
	ContextReady bool
	// Now is the clock for expires_at; time.Now by default.
	Now func() time.Time

	checks  map[string]*stored // client + "/" + id
	gone    map[string]bool    // client + "/" + id of a check that was deleted: it is refused (410)
	calls   []Call
	replies []Reply
	// ClientName overrides the name in GET /v1/status ("" = the name of the key).
	ClientName string
}

// New starts a fake service that knows the given keys (key -> client name). Close it with Server.Close.
func New(keys map[string]string) *Server {
	s := &Server{keys: keys, ContextReady: true, checks: map[string]*stored{}, gone: map[string]bool{}, Now: time.Now}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	return s
}

// Enqueue makes the next requests (one reply each, in order) answer as told instead of normally.
func (s *Server) Enqueue(r ...Reply) {
	s.mu.Lock()
	s.replies = append(s.replies, r...)
	s.mu.Unlock()
}

// SetKeys replaces the keys the service accepts.
func (s *Server) SetKeys(keys map[string]string) {
	s.mu.Lock()
	s.keys = keys
	s.mu.Unlock()
}

// Calls returns every request received so far.
func (s *Server) Calls() []Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Call(nil), s.calls...)
}

// CallsTo returns the requests of one method and path prefix.
func (s *Server) CallsTo(method, prefix string) []Call {
	var out []Call
	for _, c := range s.Calls() {
		if c.Method == method && strings.HasPrefix(c.Path, prefix) {
			out = append(out, c)
		}
	}
	return out
}

// Stored returns the checks of a client the service holds, by id.
func (s *Server) Stored(client string) map[string]Check {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]Check{}
	for k, c := range s.checks {
		if c.client == client {
			out[strings.TrimPrefix(k, client+"/")] = c.check
		}
	}
	return out
}

// Verdicts returns the verdict a person gave per check id of a client ("" = none yet).
func (s *Server) Verdicts(client string) map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]string{}
	for k, c := range s.checks {
		if c.client == client {
			out[strings.TrimPrefix(k, client+"/")] = c.verdict
		}
	}
	return out
}

// MarkGone makes the service refuse this check id with 410 from now on, as it does for a check that was deleted
// while it was scored.
func (s *Server) MarkGone(client, id string) {
	s.mu.Lock()
	s.gone[client+"/"+id] = true
	s.mu.Unlock()
}

// Problem writes an error body like the service: {"error": text, "code": code}; code "-" leaves the code out.
func Problem(w http.ResponseWriter, status int, text, code string) {
	if code == "" {
		code = CodeOf(status)
	}
	body := map[string]string{"error": text}
	if code != "-" {
		body["code"] = code
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(body)
}

// CodeOf is the code the service gives to a status.
func CodeOf(status int) string {
	switch {
	case status == http.StatusUnauthorized:
		return "unauthorized"
	case status == http.StatusNotFound:
		return "not_found"
	case status == http.StatusConflict:
		return "id_conflict"
	case status == http.StatusGone:
		return "deleted"
	case status == http.StatusRequestEntityTooLarge:
		return "too_large"
	case status == http.StatusServiceUnavailable:
		return "busy"
	case status >= 400 && status < 500:
		return "bad_request"
	}
	return "internal"
}

type problem struct {
	status int
	text   string
	code   string // "" = the usual code of the status, "-" = none
}

func bad(text string) *problem { return &problem{http.StatusUnprocessableEntity, text, ""} }

var (
	uuidRe   = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	sourceRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	authorRe = regexp.MustCompile(`^[0-9]{1,3}$`)
	// KeyRe is the form of an author key.
	KeyRe = regexp.MustCompile(`^k_[0-9a-f]{32,64}$`)
)

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, MaxBody+1))
	s.mu.Lock()
	s.calls = append(s.calls, Call{Method: r.Method, Path: r.URL.Path, Auth: r.Header.Get("Authorization"), Header: r.Header.Clone(), Body: string(body)})
	var canned *Reply
	if len(s.replies) > 0 {
		canned, s.replies = &s.replies[0], s.replies[1:]
	}
	keys := s.keys
	s.mu.Unlock()
	if canned != nil {
		if canned.Block != nil {
			select {
			case <-canned.Block:
			case <-r.Context().Done():
				return
			}
		}
		for k, v := range canned.Header {
			w.Header().Set(k, v)
		}
		if canned.Body != "" {
			if w.Header().Get("Content-Type") == "" {
				w.Header().Set("Content-Type", "application/json")
			}
			w.WriteHeader(canned.Status)
			io.WriteString(w, canned.Body)
			return
		}
		if canned.Status == http.StatusServiceUnavailable && w.Header().Get("Retry-After") == "" {
			w.Header().Set("Retry-After", "5")
		}
		if canned.Status >= 400 {
			Problem(w, canned.Status, "canned", canned.Code)
			return
		}
		w.WriteHeader(canned.Status)
		return
	}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	client, known := keys[token]
	if !ok || !known {
		Problem(w, http.StatusUnauthorized, "the key is not valid", "")
		return
	}
	p := s.route(w, r, client, body)
	if p != nil {
		if p.status == http.StatusServiceUnavailable {
			w.Header().Set("Retry-After", "5")
		}
		Problem(w, p.status, p.text, p.code)
	}
}

func (s *Server) route(w http.ResponseWriter, r *http.Request, client string, body []byte) *problem {
	path := r.URL.Path
	switch {
	case path == "/v1/status" && r.Method == http.MethodGet:
		name := client
		if s.ClientName != "" {
			name = s.ClientName
		}
		writeJSON(w, http.StatusOK, map[string]any{"client": name, "context_ready": s.ContextReady})
		return nil
	case path == "/v1/checks" && r.Method == http.MethodPost:
		return s.postCheck(w, r, client, body)
	case strings.HasPrefix(path, "/v1/checks/") && strings.HasSuffix(path, "/review") && r.Method == http.MethodPut:
		return s.putReview(w, r, client, strings.TrimSuffix(strings.TrimPrefix(path, "/v1/checks/"), "/review"), body)
	case strings.HasPrefix(path, "/v1/checks/") && r.Method == http.MethodDelete:
		id := strings.TrimPrefix(path, "/v1/checks/")
		if !uuidRe.MatchString(strings.ToLower(id)) {
			return bad("the id must be a UUID of version 4")
		}
		id = strings.ToLower(id)
		s.mu.Lock()
		delete(s.checks, client+"/"+id)
		s.gone[client+"/"+id] = true
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
		return nil
	case path == "/v1/authors/delete" && r.Method == http.MethodPost:
		return s.deleteAuthors(w, r, client, body)
	}
	return &problem{http.StatusNotFound, "no such route", "-"} // the answer of an unknown route has no code: it must not look like a check that is gone
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// decode reads a JSON body the way the service does: the content type must be JSON (415), a body that is no JSON is 400,
// one of the wrong shape (a field it does not know, a missing field, the wrong type) 422, one that is too large 413.
func decode(r *http.Request, body []byte, required, optional []string, into any) *problem {
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(strings.ToLower(ct), "application/json") {
		return &problem{http.StatusUnsupportedMediaType, "the content type must be application/json", ""}
	}
	if len(body) > MaxBody {
		return &problem{http.StatusRequestEntityTooLarge, "the body is too large or could not be read", ""}
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		if _, syntax := err.(*json.SyntaxError); syntax {
			return &problem{http.StatusBadRequest, "the body is not valid JSON", ""}
		}
		return bad("wrong fields")
	}
	// serde refuses every name it does not know, in exactly this spelling, and a missing field
	known := map[string]bool{}
	for _, k := range append(append([]string{}, required...), optional...) {
		known[k] = true
	}
	for k := range raw {
		if !known[k] {
			return bad("wrong fields: unknown field " + k)
		}
	}
	for _, k := range required {
		if _, ok := raw[k]; !ok {
			return bad("wrong fields: missing field " + k)
		}
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		return bad("wrong fields")
	}
	return nil
}

func (s *Server) postCheck(w http.ResponseWriter, r *http.Request, client string, body []byte) *problem {
	var c Check
	if p := decode(r, body, []string{"id", "source", "channel", "messages", "author_keys"}, []string{"language"}, &c); p != nil {
		return p
	}
	// the nested objects are as strict as the top one
	var nested struct {
		Messages []map[string]json.RawMessage `json:"messages"`
	}
	json.Unmarshal(body, &nested)
	for _, m := range nested.Messages {
		for k := range m {
			if k != "author" && k != "seconds" && k != "text" && k != "target" {
				return bad("wrong fields: unknown field " + k)
			}
		}
		for _, k := range []string{"author", "seconds", "text"} {
			if _, ok := m[k]; !ok {
				return bad("wrong fields: missing field " + k)
			}
		}
	}
	if c.Language != nil {
		switch *c.Language {
		case "de", "en", "fr", "es", "ru", "unknown":
		default:
			return bad("wrong fields: language")
		}
	}
	c.ID = strings.ToLower(c.ID)
	if !uuidRe.MatchString(c.ID) {
		return bad("the id must be a UUID of version 4")
	}
	if c.Channel != "all" && c.Channel != "team" {
		return bad("wrong fields: channel")
	}
	if !sourceRe.MatchString(c.Source) {
		return bad("source: 1 to 64 letters, digits, - _ .")
	}
	target, n := -1, 0
	for i, m := range c.Messages {
		if m.Target {
			target, n = i, n+1
		}
	}
	if n != 1 {
		return bad("mark exactly one message with `target`: true")
	}
	if target > MaxBefore || len(c.Messages)-target-1 > MaxAfter {
		return &problem{http.StatusRequestEntityTooLarge, "at most 3 messages before the marked one and 2 after it", ""}
	}
	for _, m := range c.Messages {
		if utf8.RuneCountInString(m.Text) > MaxTextChars {
			return &problem{http.StatusRequestEntityTooLarge, "a text may have at most 4000 characters", ""}
		}
	}
	abs := func(x int) int {
		if x < 0 {
			return -x
		}
		return x
	}
	if c.Messages[target].Seconds != 0 {
		return bad("seconds: the distance to the marked message, which has 0; at most an hour")
	}
	for _, m := range c.Messages {
		if abs(m.Seconds) > MaxSeconds {
			return bad("seconds: the distance to the marked message, which has 0; at most an hour")
		}
	}
	authors := map[string]bool{}
	for _, m := range c.Messages {
		if !authorRe.MatchString(m.Author) {
			return bad("author: a number that means something in this request only, never a name or an id")
		}
		authors[m.Author] = true
	}
	if len(authors) != len(c.AuthorKeys) {
		return bad("author_keys: an entry for every author, and no other")
	}
	for a, ks := range c.AuthorKeys {
		if !authors[a] {
			return bad("author_keys: an entry for every author, and no other")
		}
		if len(ks) < 1 || len(ks) > 2 {
			return bad("author_keys: 1 or 2 keys per author, `k_` and 32 to 64 digits 0-9 a-f")
		}
		for _, k := range ks {
			if !KeyRe.MatchString(k) {
				return bad("author_keys: 1 or 2 keys per author, `k_` and 32 to 64 digits 0-9 a-f")
			}
		}
	}
	if t := c.Messages[target].Text; strings.TrimSpace(t) == "" {
		return bad("the text is empty")
	}
	canon, _ := json.Marshal(c)
	key := client + "/" + c.ID
	s.mu.Lock()
	defer s.mu.Unlock()
	if st, ok := s.checks[key]; ok {
		if st.digest != string(canon) {
			return &problem{http.StatusConflict, "this id was here before with other content", ""}
		}
		writeJSON(w, http.StatusOK, answer(st, s.Now()))
		return nil
	}
	if s.gone[key] {
		return &problem{http.StatusGone, "deleted while it was scored", ""}
	}
	v := Verdict{Abuse: 0.05, Spam: 0.01, AbuseThreshold: 0.5, SpamThresh: 0.5, Language: "en", Model: "fake-1"}
	if s.Scorer != nil {
		v = s.Scorer(c)
	}
	st := &stored{client: client, check: c, digest: string(canon), answer: v}
	for _, ks := range c.AuthorKeys {
		st.keys = append(st.keys, ks...)
	}
	s.checks[key] = st
	writeJSON(w, http.StatusCreated, answer(st, s.Now()))
	return nil
}

func answer(st *stored, now time.Time) map[string]any {
	v := st.answer
	rating := func(score, thr float64) map[string]any {
		return map[string]any{"score": score, "threshold": thr, "flagged": score >= thr}
	}
	out := map[string]any{
		"id":           st.check.ID,
		"expires_at":   nil,
		"review":       nil,
		"language":     map[string]any{"code": v.Language, "confidence": 0.9},
		"abuse":        rating(v.Abuse, v.AbuseThreshold),
		"spam":         rating(v.Spam, v.SpamThresh),
		"model":        v.Model,
		"context_used": !v.NoSpam,
	}
	if v.NoSpam {
		out["spam"] = nil
	}
	if v.Review != "" {
		out["review"] = v.Review
	}
	if v.Review != "flagged" {
		out["expires_at"] = now.UTC().Add(30 * 24 * time.Hour).Format(time.RFC3339)
	}
	return out
}

func (s *Server) putReview(w http.ResponseWriter, r *http.Request, client, id string, body []byte) *problem {
	id = strings.ToLower(id)
	if !uuidRe.MatchString(id) {
		return bad("the id must be a UUID of version 4")
	}
	var d struct {
		Verdict string `json:"verdict"`
	}
	if p := decode(r, body, []string{"verdict"}, nil, &d); p != nil {
		return p
	}
	switch d.Verdict {
	case "abuse", "spam", "neither", "unsure":
	default:
		return bad("wrong fields: verdict")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.checks[client+"/"+id]
	if !ok {
		return &problem{http.StatusNotFound, "no such check, or it has expired", ""}
	}
	st.verdict = d.Verdict
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) deleteAuthors(w http.ResponseWriter, r *http.Request, client string, body []byte) *problem {
	var b struct {
		Keys []string `json:"keys"`
	}
	if p := decode(r, body, []string{"keys"}, nil, &b); p != nil {
		return p
	}
	if len(b.Keys) < 1 || len(b.Keys) > MaxKeys {
		return bad("keys: 1 to 64 author keys, `k_` and 32 to 64 digits 0-9 a-f")
	}
	for _, k := range b.Keys {
		if !KeyRe.MatchString(k) {
			return bad("keys: 1 to 64 author keys, `k_` and 32 to 64 digits 0-9 a-f")
		}
	}
	want := map[string]bool{}
	for _, k := range b.Keys {
		want[k] = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	var ids []string
	for k, st := range s.checks {
		if st.client != client {
			continue
		}
		for _, key := range st.keys {
			if want[key] {
				ids = append(ids, k)
				break
			}
		}
	}
	sort.Strings(ids)
	for _, k := range ids {
		delete(s.checks, k)
		n++
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": n})
	return nil
}

// String names the server for test output.
func (s *Server) String() string { return fmt.Sprintf("fake service at %s", s.URL) }
