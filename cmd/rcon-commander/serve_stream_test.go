// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package main

import (
	"context"
	"net"
	"net/http"
	"testing"
	"time"
)

// A stop does not wait out the five seconds for an open event stream (a browser tab): the streams are told to end
// when the shutdown begins (Deps.Stopping, closed by RegisterOnShutdown as run does it).
func TestStopDoesNotWaitForAnOpenEventStream(t *testing.T) {
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	stopping := make(chan struct{})
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		select {
		case <-stopping:
		case <-r.Context().Done():
		}
	})}
	srv.RegisterOnShutdown(func() { close(stopping) })
	ctx, cancel := context.WithCancel(context.Background())
	ret := make(chan struct{})
	go func() { serve(ctx, []net.Listener{l}, srv); close(ret) }()
	resp, err := http.Get("http://" + l.Addr().String() + "/api/events")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	t0 := time.Now()
	cancel()
	<-ret
	if d := time.Since(t0); d > 3*time.Second {
		t.Errorf("serve returned after %v: an open event stream held the stop", d)
	}
}

// An ordinary request that is under way when the stop begins keeps its context and finishes (a restart of the game
// through the service manager must not be cut in the middle).
func TestStopLeavesAnOrdinaryRequestItsContext(t *testing.T) {
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	res := make(chan error, 1)
	started := make(chan struct{})
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-time.After(2 * time.Second):
			res <- nil
		case <-r.Context().Done():
			res <- r.Context().Err()
		}
		w.WriteHeader(200)
	})}
	ctx, cancel := context.WithCancel(context.Background())
	ret := make(chan struct{})
	go func() { serve(ctx, []net.Listener{l}, srv); close(ret) }()
	go http.Get("http://" + l.Addr().String() + "/api/servers/x/runtime")
	<-started
	cancel()
	if err := <-res; err != nil {
		t.Errorf("the request was cut by the stop: %v", err)
	}
	<-ret
}
