// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package runtime

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

func TestValidUnit(t *testing.T) {
	for s, want := range map[string]bool{
		"firestorm-server": true, "fs@1.service": true, "": false, "-x": false,
		"a b": false, "a;rm": false, "a\nb": false, "$(x)": false,
	} {
		if ValidUnit(s) != want {
			t.Errorf("ValidUnit(%q) != %v", s, want)
		}
	}
}

func TestSystemdArgsAndStatus(t *testing.T) {
	var got []string
	s := &Systemd{Unit: "firestorm-server", User: true, Run: func(_ context.Context, name string, a ...string) (string, error) {
		got = append([]string{name}, a...)
		return "active", nil
	}}
	st, _ := s.Status(context.Background())
	if st != Active {
		t.Fatal(st)
	}
	want := []string{"systemctl", "--user", "is-active", "--", "firestorm-server"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
	s.User = false
	s.Run = func(_ context.Context, name string, a ...string) (string, error) {
		return "inactive", errors.New("exit 3")
	}
	if st, err := s.Status(context.Background()); st != Inactive || err != nil {
		t.Fatal(st, err)
	}
	s.Run = func(context.Context, string, ...string) (string, error) { return "deactivating", errors.New("exit 3") }
	if st, err := s.Status(context.Background()); st != Inactive || !errors.Is(err, ErrDeactivating) {
		t.Fatal(st, err)
	}
}

func TestDo(t *testing.T) {
	s := &Systemd{Unit: "u", Run: func(context.Context, string, ...string) (string, error) { return "boom", errors.New("exit 1") }}
	_, err := s.Do(context.Background(), "restart")
	var ae *ActionError
	if !errors.As(err, &ae) || ae.Output != "boom" {
		t.Fatalf("got %v", err)
	}
	if _, err := s.Do(context.Background(), "mask"); err == nil {
		t.Fatal("unknown action accepted")
	}
	if _, err := (None{}).Do(context.Background(), "start"); !errors.Is(err, ErrUnavailable) {
		t.Fatal("none must be unavailable")
	}
	if _, err := New(Config{Kind: KindSystemd, Unit: "bad unit"}); err == nil {
		t.Fatal("bad unit accepted")
	}
	if _, err := New(Config{Kind: "docker"}); err == nil {
		t.Fatal("docker must be rejected for now")
	}
}
