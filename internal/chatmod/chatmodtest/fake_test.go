// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package chatmodtest

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

const key = "fake-key"

func k(n string) string { return "k_" + strings.Repeat(n, 32) }

func valid() map[string]any {
	return map[string]any{
		"id": "5f0c1f0e-8a57-4a39-9a55-0f7d6b1f2c11", "source": "s-test", "channel": "all",
		"messages": []map[string]any{
			{"author": "1", "seconds": -9, "text": "invented line"},
			{"author": "2", "seconds": 0, "text": "the marked line", "target": true},
		},
		"author_keys": map[string][]string{"1": {k("a")}, "2": {k("b"), k("c")}},
	}
}

func do(t *testing.T, s *Server, method, path, auth, ct string, body any) (int, map[string]any, http.Header) {
	t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
	default:
		j, _ := json.Marshal(b)
		rd = strings.NewReader(string(j))
	}
	req, _ := http.NewRequest(method, s.URL+path, rd)
	if auth != "" {
		req.Header.Set("Authorization", "Bearer "+auth)
	}
	if ct != "" {
		req.Header.Set("Content-Type", ct)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	b, _ := io.ReadAll(resp.Body)
	json.Unmarshal(b, &out)
	return resp.StatusCode, out, resp.Header
}

// The fake refuses what the real service refuses, with its status and its code.
func TestTheFakeValidatesLikeTheService(t *testing.T) {
	s := New(map[string]string{key: "client-x"})
	defer s.Close()
	type mod = func(m map[string]any)
	msgs := func(m map[string]any) []map[string]any { return m["messages"].([]map[string]any) }
	cases := []struct {
		name   string
		mod    mod
		status int
		code   string
	}{
		{"valid", func(m map[string]any) {}, 201, ""},
		{"an unknown field", func(m map[string]any) { m["extra"] = 1 }, 422, "bad_request"},
		{"an unknown field of a message", func(m map[string]any) { msgs(m)[0]["name"] = "x" }, 422, "bad_request"},
		{"a name of another case", func(m map[string]any) { m["Source"] = m["source"]; delete(m, "source") }, 422, "bad_request"},
		{"no author_keys", func(m map[string]any) { delete(m, "author_keys") }, 422, "bad_request"},
		{"no source", func(m map[string]any) { delete(m, "source") }, 422, "bad_request"},
		{"a bad id", func(m map[string]any) { m["id"] = "not-a-uuid" }, 422, "bad_request"},
		{"an id of version 1", func(m map[string]any) { m["id"] = "5f0c1f0e-8a57-1a39-9a55-0f7d6b1f2c11" }, 422, "bad_request"},
		{"a source with a space", func(m map[string]any) { m["source"] = "s t" }, 422, "bad_request"},
		{"a source of 65 characters", func(m map[string]any) { m["source"] = strings.Repeat("s", 65) }, 422, "bad_request"},
		{"another channel", func(m map[string]any) { m["channel"] = "radio" }, 422, "bad_request"},
		{"no marked message", func(m map[string]any) { delete(msgs(m)[1], "target") }, 422, "bad_request"},
		{"two marked messages", func(m map[string]any) { msgs(m)[0]["target"] = true }, 422, "bad_request"},
		{"the marked message not at second 0", func(m map[string]any) { msgs(m)[1]["seconds"] = 1 }, 422, "bad_request"},
		{"more than an hour away", func(m map[string]any) { msgs(m)[0]["seconds"] = -3601 }, 422, "bad_request"},
		{"a name as author", func(m map[string]any) { msgs(m)[0]["author"] = "Alpha" }, 422, "bad_request"},
		{"an author of four digits", func(m map[string]any) { msgs(m)[0]["author"] = "1234" }, 422, "bad_request"},
		{"an author without keys", func(m map[string]any) { m["author_keys"] = map[string][]string{"2": {k("b")}} }, 422, "bad_request"},
		{"keys of nobody", func(m map[string]any) {
			m["author_keys"] = map[string][]string{"1": {k("a")}, "2": {k("b")}, "3": {k("c")}}
		}, 422, "bad_request"},
		{"three keys", func(m map[string]any) {
			m["author_keys"] = map[string][]string{"1": {k("a")}, "2": {k("b"), k("c"), k("d")}}
		}, 422, "bad_request"},
		{"a key of 31 digits", func(m map[string]any) {
			m["author_keys"] = map[string][]string{"1": {"k_" + strings.Repeat("a", 31)}, "2": {k("b")}}
		}, 422, "bad_request"},
		{"a key of 65 digits", func(m map[string]any) {
			m["author_keys"] = map[string][]string{"1": {"k_" + strings.Repeat("a", 65)}, "2": {k("b")}}
		}, 422, "bad_request"},
		{"a key in capitals", func(m map[string]any) {
			m["author_keys"] = map[string][]string{"1": {"k_" + strings.Repeat("A", 32)}, "2": {k("b")}}
		}, 422, "bad_request"},
		{"a key without k_", func(m map[string]any) {
			m["author_keys"] = map[string][]string{"1": {strings.Repeat("a", 32)}, "2": {k("b")}}
		}, 422, "bad_request"},
		{"an empty marked text", func(m map[string]any) { msgs(m)[1]["text"] = "  " }, 422, "bad_request"},
		{"a text of 4001 characters", func(m map[string]any) { msgs(m)[0]["text"] = strings.Repeat("ü", 4001) }, 413, "too_large"},
		{"a text of 4000 characters", func(m map[string]any) { msgs(m)[0]["text"] = strings.Repeat("ü", 4000) }, 201, ""},
		{"four messages before", func(m map[string]any) {
			var l []map[string]any
			for i := 0; i < 4; i++ {
				l = append(l, map[string]any{"author": "1", "seconds": -10 + i, "text": "x"})
			}
			m["messages"] = append(l, msgs(m)[1])
		}, 413, "too_large"},
		{"three after", func(m map[string]any) {
			l := []map[string]any{msgs(m)[1]}
			for i := 0; i < 3; i++ {
				l = append(l, map[string]any{"author": "1", "seconds": 1 + i, "text": "x"})
			}
			m["messages"] = l
			m["author_keys"] = map[string][]string{"1": {k("a")}, "2": {k("b")}}
		}, 413, "too_large"},
		{"a language the service knows", func(m map[string]any) { m["language"] = "de" }, 201, ""},
		{"a language it does not", func(m map[string]any) { m["language"] = "xx" }, 422, "bad_request"},
	}
	for i, c := range cases {
		m := valid()
		m["id"] = fmt.Sprintf("5f0c1f0e-8a57-4a39-9a55-0f7d6b1f%04x", i)
		c.mod(m)
		status, body, _ := do(t, s, "POST", "/v1/checks", key, "application/json", m)
		if status != c.status || c.code != "" && body["code"] != c.code {
			t.Errorf("%s: %d %v, want %d %s", c.name, status, body, c.status, c.code)
		}
	}
}

func TestTheFakeHasTheStatusesAndCodesOfTheService(t *testing.T) {
	s := New(map[string]string{key: "client-x"})
	defer s.Close()
	check := func(what string, status int, code string, got int, body map[string]any) {
		t.Helper()
		if got != status || (code != "" && code != "-" && body["code"] != code) || (code == "-" && body["code"] != nil) {
			t.Errorf("%s: %d %v, want %d %s", what, got, body, status, code)
		}
	}
	st, b, _ := do(t, s, "POST", "/v1/checks", "", "application/json", valid())
	check("no key", 401, "unauthorized", st, b)
	st, b, _ = do(t, s, "POST", "/v1/checks", "wrong", "application/json", valid())
	check("a wrong key", 401, "unauthorized", st, b)
	st, b, _ = do(t, s, "POST", "/v1/checks", key, "text/plain", valid())
	check("a content type", 415, "bad_request", st, b)
	st, b, _ = do(t, s, "POST", "/v1/checks", key, "application/json", "{not json")
	check("syntax", 400, "bad_request", st, b)
	st, b, _ = do(t, s, "POST", "/v1/checks", key, "application/json", valid())
	check("new", 201, "", st, b)
	if b["expires_at"] == nil || b["review"] != nil || b["id"] != valid()["id"] {
		t.Errorf("%v", b)
	}
	st, b, _ = do(t, s, "POST", "/v1/checks", key, "application/json", valid())
	check("the same again", 200, "", st, b)
	other := valid()
	other["messages"].([]map[string]any)[1]["text"] = "another text"
	st, b, _ = do(t, s, "POST", "/v1/checks", key, "application/json", other)
	check("the same id, other content", 409, "id_conflict", st, b)
	// a check belongs to the name of the key
	s.SetKeys(map[string]string{key: "client-x", "key-y": "client-y"})
	st, b, _ = do(t, s, "PUT", "/v1/checks/5f0c1f0e-8a57-4a39-9a55-0f7d6b1f2c11/review", "key-y", "application/json", map[string]string{"verdict": "spam"})
	check("another name", 404, "not_found", st, b)
	st, _, _ = do(t, s, "PUT", "/v1/checks/5f0c1f0e-8a57-4a39-9a55-0f7d6b1f2c11/review", key, "application/json", map[string]string{"verdict": "spam"})
	if st != 204 {
		t.Errorf("verdict: %d", st)
	}
	st, b, _ = do(t, s, "PUT", "/v1/checks/5f0c1f0e-8a57-4a39-9a55-0f7d6b1f2c11/review", key, "application/json", map[string]string{"verdict": "great"})
	check("a verdict that is none", 422, "bad_request", st, b)
	st, b, _ = do(t, s, "PUT", "/v1/checks/5f0c1f0e-8a57-4a39-9a55-0f7d6b1f2c11/review", key, "application/json", map[string]any{"verdict": "spam", "by": "x"})
	check("an unknown field", 422, "bad_request", st, b)
	// deletion: the keys are validated, the count is told, a deleted id is refused afterwards
	st, b, _ = do(t, s, "POST", "/v1/authors/delete", key, "application/json", map[string]any{"keys": []string{}})
	check("no keys", 422, "bad_request", st, b)
	many := make([]string, 65)
	for i := range many {
		many[i] = k("a")
	}
	st, b, _ = do(t, s, "POST", "/v1/authors/delete", key, "application/json", map[string]any{"keys": many})
	check("65 keys", 422, "bad_request", st, b)
	st, b, _ = do(t, s, "POST", "/v1/authors/delete", key, "application/json", map[string]any{"keys": []string{"k_short"}})
	check("a bad key", 422, "bad_request", st, b)
	st, b, _ = do(t, s, "POST", "/v1/authors/delete", key, "application/json", map[string]any{"keys": []string{k("c")}})
	if st != 200 || b["deleted"] != float64(1) {
		t.Errorf("%d %v", st, b)
	}
	st, b, _ = do(t, s, "POST", "/v1/authors/delete", key, "application/json", map[string]any{"keys": []string{k("c")}})
	if st != 200 || b["deleted"] != float64(0) {
		t.Errorf("%d %v", st, b)
	}
	st, b, _ = do(t, s, "POST", "/v1/checks", key, "application/json", valid())
	check("an id that was deleted", 201, "", st, b) // deleted by author: the id is not remembered, as the service says
	st, _, _ = do(t, s, "DELETE", "/v1/checks/5f0c1f0e-8a57-4a39-9a55-0f7d6b1f2c11", key, "", nil)
	if st != 204 {
		t.Errorf("%d", st)
	}
	st, b, _ = do(t, s, "POST", "/v1/checks", key, "application/json", valid())
	check("an id that was deleted by id", 410, "deleted", st, b)
	st, b, _ = do(t, s, "GET", "/v1/status", key, "", nil)
	if st != 200 || b["client"] != "client-x" || b["context_ready"] != true {
		t.Errorf("%d %v", st, b)
	}
	st, b, _ = do(t, s, "GET", "/v1/nothing", key, "", nil)
	check("no such route", 404, "-", st, b)
	if b["code"] == "not_found" {
		t.Errorf("an unknown route answers with the code of an unknown check: it would look like a verdict that is gone")
	}
}
