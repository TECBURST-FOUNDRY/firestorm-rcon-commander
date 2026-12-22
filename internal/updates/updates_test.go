// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package updates

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

type src []ServerBuild

func (s src) ServerBuilds() []ServerBuild { return s }

func ip(n int) *int { return &n }

func TestParseManifest(t *testing.T) {
	b, n, err := ParseManifest([]byte(`{"game":{"version_number":18775,"version_name":"Release 1.0.1250"},"x":1}`))
	if err != nil || b != 18775 || n != "Release 1.0.1250" {
		t.Fatalf("%d %q %v", b, n, err)
	}
	if b, _, err := ParseManifest([]byte(`{"game":{"version_number":"18776"}}`)); err != nil || b != 18776 {
		t.Fatal("string number")
	}
	if _, _, err := ParseManifest([]byte(`{"game":{}}`)); err == nil {
		t.Fatal("missing number accepted")
	}
}

func TestCheckAndCompare(t *testing.T) {
	hits := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.Write([]byte(`{"game":{"version_number":18775,"version_name":"Release 1.0.1250"}}`))
	}))
	defer ts.Close()
	changed := 0
	s := New(ts.URL, src{{"a", ip(18775)}, {"b", ip(18700)}, {"c", nil}})
	s.OnChange = func() { changed++ }
	st := s.Check(context.Background())
	if st.Latest == nil || st.Latest.Build != 18775 || st.Error != nil {
		t.Fatalf("%+v", st)
	}
	want := map[string]bool{"a": false, "b": true, "c": false}
	for _, x := range st.Servers {
		if x.Outdated != want[x.ID] {
			t.Errorf("%s outdated=%v", x.ID, x.Outdated)
		}
	}
	s.Check(context.Background())
	if changed != 1 || s.LatestBuild() != 18775 {
		t.Fatalf("OnChange %d", changed)
	}
}

func TestCheckError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) }))
	defer ts.Close()
	s := New(ts.URL, nil)
	st := s.Check(context.Background())
	if st.Error == nil || st.Latest != nil || len(st.Servers) != 0 {
		t.Fatalf("%+v", st)
	}
}
