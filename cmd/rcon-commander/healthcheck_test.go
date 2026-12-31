// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package main

import (
	"context"
	"flag"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/api"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/fleet"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/instance"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

// healthServer serves h on a listener of addr and returns its port.
func healthServer(t *testing.T, addr string, h http.Handler) string {
	t.Helper()
	l, err := net.Listen("tcp", addr)
	if err != nil {
		if strings.Contains(addr, ":") && strings.HasPrefix(addr, "[") {
			t.Skipf("no IPv6 here: %v", err)
		}
		t.Fatal(err)
	}
	srv := &httptest.Server{Listener: l, Config: &http.Server{Handler: h}}
	srv.Start()
	t.Cleanup(srv.Close)
	_, port, err := net.SplitHostPort(l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return port
}

func askHealth(listen, hosts string) (int, string) {
	var errOut strings.Builder
	code := runHealthcheck(listen, hosts, &errOut, 2*time.Second)
	return code, errOut.String()
}

func status(code int) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) })
}

func TestHealthcheckStatus(t *testing.T) {
	port := healthServer(t, "127.0.0.1:0", status(200))
	if code, msg := askHealth("127.0.0.1:"+port, ""); code != 0 || msg != "" {
		t.Fatalf("healthy: %d %q", code, msg)
	}
	port = healthServer(t, "127.0.0.1:0", status(503))
	code, msg := askHealth("127.0.0.1:"+port, "")
	if code != 1 || !strings.Contains(msg, "status 503") || strings.Count(msg, "\n") != 1 {
		t.Fatalf("503: %d %q", code, msg)
	}
}

func TestHealthcheckNothingListening(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	code, msg := askHealth(addr, "")
	if code != 1 || !strings.Contains(msg, addr) || strings.Count(msg, "\n") != 1 {
		t.Fatalf("%d %q", code, msg)
	}
}

func TestHealthcheckAddresses(t *testing.T) {
	for _, c := range []struct{ bind, listen string }{
		{"0.0.0.0:0", "0.0.0.0:"},
		{"0.0.0.0:0", ":"},
		{"[::]:0", "[::]:"},
		{"[::1]:0", "[::1]:"},
		{"127.0.0.1:0", "127.0.0.1:"},
	} {
		t.Run(c.listen, func(t *testing.T) {
			port := healthServer(t, c.bind, status(200))
			if code, msg := askHealth(c.listen+port, ""); code != 0 {
				t.Fatalf("%d %q", code, msg)
			}
		})
	}
}

// The real host check of the API: the request must pass it with the same settings the server reads.
func TestHealthcheckPassesTheHostCheck(t *testing.T) {
	dir := t.TempDir()
	st, err := openDatabase(context.Background(), dir, "", openOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	au, err := setupAuth(st, dir, "", "")
	if err != nil {
		t.Fatal(err)
	}
	rb, err := rbac.New(st)
	if err != nil {
		t.Fatal(err)
	}
	box, err := fleet.NewBox(dir)
	if err != nil {
		t.Fatal(err)
	}
	fl := fleet.New(st, box, instance.Deps{})
	for _, hosts := range []string{"", "*", "localhost,127.0.0.1", "rcon.example.com", "[2001:db8::5]",
		"rcon.example.com:8780,rcon.example.org", "RCON.example.com,127.0.0.1"} {
		t.Run(hosts, func(t *testing.T) {
			allowed := splitList(hosts)
			if len(allowed) == 0 {
				allowed = api.DefaultAllowedHosts("0.0.0.0:8780")
			}
			port := healthServer(t, "127.0.0.1:0", api.New(api.Deps{Auth: au, RBAC: rb, Fleet: fl, AllowedHosts: allowed, Version: "test"}))
			if code, msg := askHealth("0.0.0.0:"+port, hosts); code != 0 {
				t.Fatalf("%d %q", code, msg)
			}
		})
	}
}

func TestHealthcheckTimeout(t *testing.T) {
	release := make(chan struct{})
	port := healthServer(t, "127.0.0.1:0", http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer close(release)
	var errOut strings.Builder
	start := time.Now()
	code := runHealthcheck("127.0.0.1:"+port, "", &errOut, 100*time.Millisecond)
	if code != 1 || time.Since(start) > 2*time.Second {
		t.Fatalf("%d after %s: %q", code, time.Since(start), errOut.String())
	}
	if healthcheckTimeout >= 5*time.Second {
		t.Fatal("the timeout must stay below 5 s")
	}
}

func TestHealthcheckNoRedirectNoProxy(t *testing.T) {
	asked := 0
	port := healthServer(t, "127.0.0.1:0", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		if r.URL.Path == "/api/health" {
			http.Redirect(w, r, "/elsewhere", http.StatusFound)
		}
	}))
	if code, msg := askHealth("127.0.0.1:"+port, ""); code != 1 || !strings.Contains(msg, "status 302") || asked != 1 {
		t.Fatalf("%d %q after %d request(s)", code, msg, asked)
	}
	// loopback is never sent to a proxy by Go, so only the setting itself can be looked at
	if healthcheckClient("192.0.2.1:80", time.Second).Transport.(*http.Transport).Proxy != nil {
		t.Fatal("the check must not use a proxy")
	}
}

// The real command: it exits before anything of a start, so nothing appears on disk. The test binary runs main()
// itself in a second process.
func TestHealthcheckCommandCreatesNothing(t *testing.T) {
	if args := os.Getenv("HEALTHCHECK_TEST_ARGS"); args != "" {
		os.Args = append([]string{"rcon-commander"}, strings.Split(args, "\n")...)
		flag.CommandLine = flag.NewFlagSet(os.Args[0], flag.ExitOnError)
		main()
		os.Exit(0) // not reached: main exits with the result of the check
	}
	port := healthServer(t, "127.0.0.1:0", status(200))
	dir := t.TempDir()
	run := func(args ...string) (string, error) {
		cmd := exec.Command(os.Args[0], "-test.run=^TestHealthcheckCommandCreatesNothing$")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "HEALTHCHECK_TEST_ARGS="+strings.Join(args, "\n"),
			"PANEL_LISTEN=0.0.0.0:"+port, "PANEL_DATA="+filepath.Join(dir, "data"),
			"PANEL_DATABASE_URL_FILE="+filepath.Join(dir, "no-such-file"), "PANEL_SETUP_CODE_FILE="+filepath.Join(dir, "no-such-code"))
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	// PANEL_LISTEN from the environment, then the flag over it
	if out, err := run("-healthcheck"); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if out, err := run("-healthcheck", "-listen", "127.0.0.1:1"); err == nil || !strings.HasPrefix(out, "healthcheck: 127.0.0.1:1: ") {
		t.Fatalf("%v: %q", err, out)
	}
	if left, err := os.ReadDir(dir); err != nil || len(left) != 0 {
		t.Fatalf("files were made: %v %v", left, err)
	}
}
