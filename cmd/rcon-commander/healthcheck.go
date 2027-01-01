// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package main

// -healthcheck: the container image has no shell, curl or wget, so the program asks its own /api/health. It reads
// the listen address and the allowed Host names like a start does and nothing else: no database, no data folder, no
// key files.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"
)

// healthcheckTimeout stays below the timeout of the container runtime (Dockerfile, deploy/: 5 s).
const healthcheckTimeout = 3 * time.Second

// runHealthcheck returns the exit status: 0 when /api/health answers 200, else 1 with one line on stderr.
func runHealthcheck(listen, hosts string, stderr io.Writer, timeout time.Duration) int {
	if err := healthcheck(listen, splitList(hosts), timeout); err != nil {
		fmt.Fprintln(stderr, "healthcheck:", strings.ReplaceAll(err.Error(), "\n", " "))
		return 1
	}
	return 0
}

// healthcheck asks the first listen address; one is enough, a start fails unless every address can be opened.
func healthcheck(listen string, allowed []string, timeout time.Duration) error {
	addrs, err := parseListen(listen)
	if err != nil {
		return err
	}
	host, port, err := net.SplitHostPort(addrs[0])
	if err != nil {
		return err
	}
	// a wildcard address is asked on loopback: its Go listener takes IPv4 too
	if ip, err := netip.ParseAddr(host); host == "" || (err == nil && ip.IsUnspecified()) {
		host = "127.0.0.1"
	}
	addr := net.JoinHostPort(host, port)
	// the URL's host is made up: the client dials addr and sends the Host set below
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://healthcheck/api/health", nil)
	if err != nil {
		return err
	}
	req.Host = net.JoinHostPort(healthcheckHost(host, allowed), port)
	resp, err := healthcheckClient(addr, timeout).Do(req)
	if err != nil {
		var ue *url.Error // its text names the made-up URL, not the address
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("%s: %w", addr, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: status %d", addr, resp.StatusCode)
	}
	return nil
}

// healthcheckClient connects to addr whatever the URL says, never through a proxy, and follows no redirect.
func healthcheckClient(addr string, timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy:             nil,
			DisableKeepAlives: true,
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, addr)
			},
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// healthcheckHost is a Host name the server answers to. allowed is -allowed-hosts: when it is empty the server
// takes its default list, which holds localhost and the listen host. The host of -public-url is only ever added to
// the list, so it is not needed here.
func healthcheckHost(dialHost string, allowed []string) string {
	// entries as the server reads them; one with a port never matches a request there
	var names []string
	for _, h := range allowed {
		h = strings.Trim(h, "[]")
		if _, _, err := net.SplitHostPort(h); err != nil {
			names = append(names, h)
		}
	}
	is := func(want string) func(string) bool {
		return func(h string) bool { return strings.EqualFold(h, want) }
	}
	switch {
	case len(allowed) == 0 || slices.Contains(names, "*"):
		return "localhost"
	case slices.ContainsFunc(names, is(dialHost)):
		return dialHost
	case slices.ContainsFunc(names, is("localhost")) || len(names) == 0:
		return "localhost"
	}
	return names[0]
}
