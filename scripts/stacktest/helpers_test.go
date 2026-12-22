// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

//go:build stacktest

package stacktest

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"crypto/x509"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// ---- results: every check is one line in the log and one row in the job summary ----

type row struct {
	name, detail string
	took         time.Duration
	ok           bool
}

type report struct {
	t     *testing.T
	title string
	rows  []row
}

func newReport(t *testing.T, title string) *report {
	r := &report{t: t, title: title}
	t.Cleanup(r.summary)
	return r
}

// check runs one check. fn returns what it found (shown in the log and the summary) or an error that fails the test.
func (r *report) check(name string, fn func() (string, error)) {
	r.t.Helper()
	start := time.Now()
	detail, err := fn()
	took := time.Since(start).Round(time.Millisecond)
	if err != nil {
		r.rows = append(r.rows, row{name, err.Error(), took, false})
		r.t.Logf("CHECK FAIL  %-58s %s (%s)", name, err, took)
		r.t.FailNow()
	}
	r.rows = append(r.rows, row{name, detail, took, true})
	r.t.Logf("CHECK ok    %-58s %s (%s)", name, detail, took)
}

func (r *report) summary() {
	path := os.Getenv("GITHUB_STEP_SUMMARY")
	if path == "" || len(r.rows) == 0 {
		return
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "### %s\n\n| Check | Result | What it showed | Time |\n|---|---|---|---|\n", r.title)
	for _, x := range r.rows {
		res := "ok"
		if !x.ok {
			res = "FAILED"
		}
		fmt.Fprintf(f, "| %s | %s | %s | %s |\n", x.name, res, strings.ReplaceAll(x.detail, "|", "/"), x.took)
	}
	fmt.Fprintln(f)
}

// ---- running programs ----

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for d := dir; ; d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, "go.mod")); err == nil {
			return d
		}
		if d == filepath.Dir(d) {
			t.Fatal("go.mod not found above " + dir)
		}
	}
}

// run executes a program and returns its combined output. A failure carries the output (never put a secret on a
// command line: the test values only travel in files and in the environment).
func run(dir string, env []string, timeout time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	if err != nil {
		return out.String(), fmt.Errorf("%s %s: %w\n%s", name, strings.Join(args, " "), err, tail(out.String(), 3000))
	}
	return out.String(), nil
}

func tail(s string, n int) string {
	if len(s) > n {
		return "..." + s[len(s)-n:]
	}
	return s
}

func need(t *testing.T, program string) {
	t.Helper()
	if _, err := exec.LookPath(program); err != nil {
		t.Fatalf("%s is not installed: these tests run on a machine with Docker (CI does)", program)
	}
}

// randHex returns n random bytes as hex: test values made at run time.
func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// poll calls fn every second until it returns true or the time is up.
func poll(timeout time.Duration, fn func() (bool, string)) (string, bool) {
	deadline := time.Now().Add(timeout)
	last := ""
	for {
		ok, msg := fn()
		if ok {
			return msg, true
		}
		last = msg
		if time.Now().After(deadline) {
			return last, false
		}
		time.Sleep(time.Second)
	}
}

// ---- docs: the commands the docs tell the reader to run are the ones the test runs ----

var fence = regexp.MustCompile("(?s)```[a-z]*\n(.*?)```")

// docBlock returns the code block that follows the marker `<!-- stacktest: NAME -->` in a markdown file.
func docBlock(t *testing.T, file, name string) string {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	marker := "<!-- stacktest: " + name + " -->"
	i := strings.Index(s, marker)
	if i < 0 {
		t.Fatalf("%s: no marker %q", file, marker)
	}
	m := fence.FindStringSubmatch(s[i+len(marker):])
	if m == nil {
		t.Fatalf("%s: no code block after %q", file, marker)
	}
	return m[1]
}

// headerBlock returns the commented lines between `# begin: NAME` and `# end: NAME` of a YAML file, uncommented.
func headerBlock(t *testing.T, file, name string) string {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	in := false
	for _, l := range strings.Split(string(b), "\n") {
		switch {
		case l == "# begin: "+name:
			in = true
		case l == "# end: "+name:
			return strings.Join(out, "\n") + "\n"
		case in:
			out = append(out, strings.TrimPrefix(strings.TrimPrefix(l, "#"), "   "))
		}
	}
	t.Fatalf("%s: no block %q", file, name)
	return ""
}

// dropLines removes the lines that contain any of the words.
func dropLines(s string, words ...string) string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		skip := false
		for _, w := range words {
			if strings.Contains(l, w) {
				skip = true
			}
		}
		if !skip {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

// setEnv sets KEY=value in an env file: replaces the line KEY=... or its commented form "# KEY=...", else appends.
func setEnv(t *testing.T, file, key, value string) {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(b), "\n")
	done := false
	for i, l := range lines {
		if strings.HasPrefix(l, key+"=") || strings.HasPrefix(l, "# "+key+"=") {
			lines[i] = key + "=" + value
			done = true
			break
		}
	}
	if !done {
		lines = append(lines, key+"="+value)
	}
	if err := os.WriteFile(file, []byte(strings.Join(lines, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
}

// ---- the commander's API, through the proxy ----

type client struct {
	http    *http.Client
	base    string
	host    string // Host header override, "" for none
	sslPort string
}

// newClient talks to 127.0.0.1 whatever the name in the URL, and trusts the proxy's local CA (root PEM, may be nil
// for plain HTTP).
func newClient(rootPEM []byte, httpsPort, httpPort string) *client {
	jar, _ := cookiejar.New(nil)
	pool := x509.NewCertPool()
	if rootPEM != nil {
		pool.AppendCertsFromPEM(rootPEM)
	}
	d := &net.Dialer{Timeout: 5 * time.Second}
	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			_, port, _ := net.SplitHostPort(addr)
			switch port {
			case "443":
				port = httpsPort
			case "80":
				port = httpPort
			}
			return d.DialContext(ctx, "tcp4", net.JoinHostPort("127.0.0.1", port))
		},
		TLSClientConfig:   &tls.Config{RootCAs: pool},
		DisableKeepAlives: true,
	}
	return &client{http: &http.Client{Jar: jar, Transport: tr, Timeout: 60 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

type reply struct {
	status int
	body   []byte
	header http.Header
	took   time.Duration
}

func (r reply) json(v any) error { return json.Unmarshal(r.body, v) }

func (c *client) do(method, url string, body any, hdr map[string]string) (reply, error) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, rd)
	if err != nil {
		return reply{}, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("X-Panel", "1") // the commander wants it on every request that changes something
	for k, v := range hdr {
		if strings.EqualFold(k, "Host") {
			req.Host = v
		} else {
			req.Header.Set(k, v)
		}
	}
	start := time.Now()
	resp, err := c.http.Do(req)
	if err != nil {
		return reply{took: time.Since(start)}, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return reply{resp.StatusCode, b, resp.Header, time.Since(start)}, nil
}

// totp is RFC 6238 (SHA-1, 6 digits, 30 s) from a base32 secret.
func totp(secret string, at time.Time) string {
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(strings.TrimRight(strings.ReplaceAll(secret, " ", ""), "=")))
	if err != nil {
		return "000000"
	}
	var ctr [8]byte
	binary.BigEndian.PutUint64(ctr[:], uint64(at.Unix()/30))
	m := hmac.New(sha1.New, key)
	m.Write(ctr[:])
	sum := m.Sum(nil)
	off := sum[len(sum)-1] & 0xf
	v := (uint32(sum[off]&0x7f) << 24) | uint32(sum[off+1])<<16 | uint32(sum[off+2])<<8 | uint32(sum[off+3])
	return fmt.Sprintf("%06d", v%1000000)
}

// ---- the mock game server: rcontest on loopback, reachable from containers through a forwarder ----

// forward listens on every address and copies to target; returns the port.
func forward(t *testing.T, target string) int {
	t.Helper()
	ln, err := net.Listen("tcp4", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				u, err := net.Dial("tcp", target)
				if err != nil {
					return
				}
				defer u.Close()
				done := make(chan struct{}, 2)
				go func() { io.Copy(u, c); done <- struct{}{} }()
				go func() { io.Copy(c, u); done <- struct{}{} }()
				<-done
			}()
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

// pullImages pulls what the compose arguments name that is not on the machine yet, and tries again when the registry
// says "too many requests": anonymous pulls from a shared runner address are limited, and a rate limit is not a fault
// of the stack under test. images are the extra references to pull too (the backup tool).
func pullImages(t *testing.T, dir string, env []string, composeArgs []string, extra ...string) {
	t.Helper()
	out, err := run(dir, env, 2*time.Minute, "docker", append(append([]string{"compose"}, composeArgs...), "config", "--images")...)
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range append(strings.Fields(out), extra...) {
		if _, err := run(dir, nil, time.Minute, "docker", "image", "inspect", ref); err == nil {
			continue
		}
		var last error
		for try := 0; try < 6; try++ {
			if _, last = run(dir, nil, 10*time.Minute, "docker", "pull", "-q", ref); last == nil {
				break
			}
			time.Sleep(time.Duration(10*(try+1)) * time.Second)
		}
		if last != nil {
			t.Fatal(last)
		}
	}
}
