// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestParseListen(t *testing.T) {
	t.Parallel()
	got, err := parseListen(" 127.0.0.1:8780 , 192.168.1.50:8780")
	if err != nil || len(got) != 2 || got[0] != "127.0.0.1:8780" || got[1] != "192.168.1.50:8780" {
		t.Fatalf("%v %v", got, err)
	}
	if got, err := parseListen("127.0.0.1:8790"); err != nil || len(got) != 1 {
		t.Fatalf("%v %v", got, err)
	}
	for _, bad := range []string{"", " ", "127.0.0.1:1,,127.0.0.1:2", "127.0.0.1:1,", "127.0.0.1:1,127.0.0.1:1", "127.0.0.1", "127.0.0.1:x"} {
		if got, err := parseListen(bad); err == nil {
			t.Errorf("%q accepted: %v", bad, got)
		}
	}
}

func TestPlainHTTPWarnings(t *testing.T) {
	t.Parallel()
	if w := plainHTTPWarnings([]string{"127.0.0.1:1", "[::1]:2", "localhost:3"}); len(w) != 0 {
		t.Fatalf("loopback warned: %v", w)
	}
	w := plainHTTPWarnings([]string{"127.0.0.1:8780", "192.168.1.50:8780", "0.0.0.0:9"})
	if len(w) != 2 || !strings.Contains(w[0], "serving plain HTTP on 192.168.1.50:8780: passwords cross the network unencrypted") {
		t.Fatalf("%v", w)
	}
}

func TestServeAnswersOnEveryListener(t *testing.T) {
	ls, err := listenAll([]string{"127.0.0.1:0", "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "ok") })
	srv := &http.Server{Handler: mux}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, ls, srv) }()
	for _, l := range ls {
		resp, err := http.Get("http://" + l.Addr().String() + "/api/health")
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("%s: %d", l.Addr(), resp.StatusCode)
		}
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serve did not return after shutdown")
	}
	for _, l := range ls {
		if c, err := net.DialTimeout("tcp", l.Addr().String(), time.Second); err == nil {
			c.Close()
			t.Errorf("%s still open after shutdown", l.Addr())
		}
	}
}

func TestListenAllBindFailureClosesTheFirst(t *testing.T) {
	t.Parallel()
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	// reserve a port, free it, and expect the first listener to give it back after the failure
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	first := probe.Addr().String()
	probe.Close()
	_, err = listenAll([]string{first, taken.Addr().String()})
	if err == nil || !strings.Contains(err.Error(), taken.Addr().String()) {
		t.Fatalf("want an error naming %s, got %v", taken.Addr(), err)
	}
	again, err := net.Listen("tcp", first)
	if err != nil {
		t.Fatalf("first listener was left open: %v", err)
	}
	again.Close()
}
