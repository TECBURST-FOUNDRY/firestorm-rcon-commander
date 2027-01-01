// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

//go:build stacktest

package stacktest

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rcon/rcontest"
)

// the commander names the key file it wants back
var keySentence = regexp.MustCompile(`the key file \S+ [^:]+`)
var keyRefusal = regexp.MustCompile(`Restore \S+ from your backup`)

// the image the backup and restore commands of the docs run
const busybox = "public.ecr.aws/docker/library/busybox:1.37.0-musl@sha256:ab3c17bffe320906cb217e1ef8d840a2c188a4a133b53216f6f10acb6360981d"

const (
	adminUser  = "stackadmin"
	hostName   = "localhost"
	edgePrefix = "10.190.77"
)

// image returns name and tag of the commander image: STACKTEST_IMAGE (name:tag) or one built from this checkout.
func image(t *testing.T, root string) (string, string) {
	t.Helper()
	ref := os.Getenv("STACKTEST_IMAGE")
	if ref == "" {
		ref = "rcon-commander:stacktest"
		if _, err := run(root, nil, 30*time.Minute, "docker", "build", "-q", "-t", ref, "."); err != nil {
			t.Fatal(err)
		}
	}
	i := strings.LastIndex(ref, ":")
	return ref[:i], ref[i+1:]
}

// stack is one Compose project in its own folder, made the way docs/server-setup.md says.
type stack struct {
	t       *testing.T
	root    string
	dir     string
	project string
	env     []string
	rootPEM []byte
}

// newStack copies the server files into a fresh folder, writes .env (the example with test values) and removes the
// project with its volumes at the end of the test.
func newStack(t *testing.T, root, project, img, tag string, mockHost bool) *stack {
	t.Helper()
	s := &stack{t: t, root: root, dir: t.TempDir(), project: project, env: []string{"COMPOSE_PROJECT_NAME=" + project}}
	for _, f := range []string{"compose.server.yaml", ".env.example"} {
		b, err := os.ReadFile(filepath.Join(root, "deploy/compose", f))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(s.dir, f), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	envFile := filepath.Join(s.dir, ".env")
	b, _ := os.ReadFile(filepath.Join(s.dir, ".env.example"))
	if err := os.WriteFile(envFile, b, 0o600); err != nil {
		t.Fatal(err)
	}
	setEnv(t, envFile, "DOMAIN", hostName)
	setEnv(t, envFile, "RCON_COMMANDER_IMAGE", img)
	setEnv(t, envFile, "RCON_COMMANDER_VERSION", tag)
	files := "compose.server.yaml"
	if mockHost {
		// the commander reaches the mock game server on the host of the runner
		override := "services:\n  commander:\n    extra_hosts: [\"host.docker.internal:host-gateway\"]\n"
		if err := os.WriteFile(filepath.Join(s.dir, "compose.test.yaml"), []byte(override), 0o644); err != nil {
			t.Fatal(err)
		}
		files += ":compose.test.yaml"
	}
	setEnv(t, envFile, "COMPOSE_FILE", files)
	t.Cleanup(func() {
		if t.Failed() {
			out, _ := s.compose("ps", "-a")
			t.Logf("---- %s: docker compose ps -a\n%s", project, out)
			out, _ = s.compose("logs", "--no-color", "--tail", "120")
			t.Logf("---- %s: docker compose logs\n%s", project, out)
		}
		s.compose("down", "-v", "--remove-orphans", "-t", "5")
	})
	return s
}

func (s *stack) compose(args ...string) (string, error) {
	return run(s.dir, s.env, 12*time.Minute, "docker", append([]string{"compose"}, args...)...)
}

// bash runs a block from the docs or the compose file in the stack's folder.
func (s *stack) bash(block string) (string, error) {
	return run(s.dir, s.env, 12*time.Minute, "bash", "-ec", block)
}

// secrets runs the commands at the top of compose.server.yaml (without the copy of .env and the start).
func (s *stack) secrets() error {
	block := headerBlock(s.t, filepath.Join(s.root, "deploy/compose/compose.server.yaml"), "setup")
	block = dropLines(block, "docker compose up")
	_, err := s.bash(block)
	return err
}

func (s *stack) readSecret(name string) string {
	b, err := os.ReadFile(filepath.Join(s.dir, "secrets", name))
	if err != nil {
		s.t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

type psEntry struct {
	Service    string
	State      string
	Health     string
	ExitCode   int
	Publishers []struct {
		URL           string
		TargetPort    int
		PublishedPort int
		Protocol      string
	}
}

func (s *stack) ps() ([]psEntry, error) {
	out, err := s.compose("ps", "-a", "--format", "json")
	if err != nil {
		return nil, err
	}
	var res []psEntry
	dec := json.NewDecoder(strings.NewReader(out))
	for dec.More() {
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, fmt.Errorf("ps output: %w", err)
		}
		var many []psEntry
		if json.Unmarshal(raw, &many) == nil {
			res = append(res, many...)
			continue
		}
		var one psEntry
		if err := json.Unmarshal(raw, &one); err != nil {
			return nil, err
		}
		res = append(res, one)
	}
	return res, nil
}

func (s *stack) cid(service string) string {
	out, err := s.compose("ps", "-aq", service)
	if err != nil {
		s.t.Fatal(err)
	}
	return strings.TrimSpace(strings.Split(out, "\n")[0])
}

func (s *stack) inspect(service, format string) string {
	out, err := run(s.dir, nil, time.Minute, "docker", "inspect", "-f", format, s.cid(service))
	if err != nil {
		s.t.Fatal(err)
	}
	return strings.TrimSpace(out)
}

// loadCA takes the root certificate of Caddy's local CA out of its data volume.
func (s *stack) loadCA() error {
	dst := filepath.Join(s.dir, "root.crt")
	msg, ok := poll(60*time.Second, func() (bool, string) {
		_, err := s.compose("cp", "caddy:/data/caddy/pki/authorities/local/root.crt", dst)
		if err != nil {
			return false, err.Error()
		}
		return true, ""
	})
	if !ok {
		return fmt.Errorf("no root certificate of the local CA: %s", msg)
	}
	b, err := os.ReadFile(dst)
	s.rootPEM = b
	return err
}

func (s *stack) client() *client { return newClient(s.rootPEM, "443", "80") }

func url(path string) string { return "https://" + hostName + path }

// waitHTTPS waits until the stack answers /api/health through the proxy over verified TLS.
func (s *stack) waitHTTPS(timeout time.Duration) (time.Duration, error) {
	start := time.Now()
	c := s.client()
	msg, ok := poll(timeout, func() (bool, string) {
		r, err := c.do("GET", url("/api/health"), nil, nil)
		if err != nil {
			return false, err.Error()
		}
		return r.status == 200, fmt.Sprintf("status %d", r.status)
	})
	if !ok {
		return 0, fmt.Errorf("https health did not answer within %s: %s", timeout, msg)
	}
	return time.Since(start).Round(time.Millisecond), nil
}

// up starts the stack and waits until every service with a health check is healthy.
func (s *stack) up() error {
	pullImages(s.t, s.dir, s.env, nil, busybox)
	_, err := s.compose("up", "-d", "--wait", "--wait-timeout", "240")
	return err
}

// login signs in; with a second factor it completes the step with a code of the secret.
func (c *client) login(user, password, totpSecret string) error {
	r, err := c.do("POST", url("/api/auth/login"), map[string]string{"username": user, "password": password}, nil)
	if err != nil {
		return err
	}
	switch r.status {
	case 204:
		return nil
	case 200:
		if totpSecret == "" {
			return fmt.Errorf("login asks for a second factor")
		}
		// one code per 30-second window: a window the account used already is refused, so wait for the next
		code := totp(totpSecret, time.Now())
		r, err = c.do("POST", url("/api/auth/2fa"), map[string]string{"method": "totp", "code": code}, nil)
		if err != nil {
			return err
		}
		if r.status == 401 || r.status == 403 {
			time.Sleep(31 * time.Second)
			r, err = c.do("POST", url("/api/auth/2fa"), map[string]string{"method": "totp", "code": totp(totpSecret, time.Now())}, nil)
			if err != nil {
				return err
			}
		}
		if r.status != 204 {
			return fmt.Errorf("second step: status %d %s", r.status, r.body)
		}
		return nil
	}
	return fmt.Errorf("login: status %d %s", r.status, r.body)
}

func (c *client) me() (reply, error) { return c.do("GET", url("/api/auth/me"), nil, nil) }

// sseLines opens the event stream and delivers its lines until ctx ends.
type sseLine struct {
	text string
	at   time.Time
}

func (c *client) sseLines(ctx context.Context, path string) (<-chan sseLine, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url(path), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "text/event-stream")
	hc := *c.http
	hc.Timeout = 0
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		resp.Body.Close()
		return nil, fmt.Errorf("event stream: status %d", resp.StatusCode)
	}
	ch := make(chan sseLine, 256)
	go func() {
		defer resp.Body.Close()
		defer close(ch)
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		for sc.Scan() {
			select {
			case ch <- sseLine{sc.Text(), time.Now()}:
			case <-ctx.Done():
				return
			}
		}
	}()
	return ch, nil
}

// waitLine returns the time at which the first line with the prefix arrived.
func waitLine(ch <-chan sseLine, prefix string, d time.Duration) (time.Time, bool) {
	timer := time.After(d)
	for {
		select {
		case l, ok := <-ch:
			if !ok {
				return time.Time{}, false
			}
			if strings.HasPrefix(l.text, prefix) {
				return l.at, true
			}
		case <-timer:
			return time.Time{}, false
		}
	}
}

func TestServerStack(t *testing.T) {
	need(t, "docker")
	root := repoRoot(t)
	rep := newReport(t, "Server stack (deploy/compose/compose.server.yaml)")
	img, tag := image(t, root)

	// the mock game server, reachable from the containers through the host
	mock := rcontest.New(t, "mockpw")
	mockPort := forward(t, mock.Addr())

	if out, err := run(root, nil, time.Minute, "sh", "-c", "ss -ltnup 2>&1 | grep -E ':(80|443)[[:space:]]' || echo 'ports 80 and 443 are free'"); err == nil {
		t.Logf("listeners on 80 and 443 before the start: %s", strings.TrimSpace(out))
	}
	a := newStack(t, root, "rcon-stack-a", img, tag, true)
	var adminPW, totpSecret string
	adminPW = randHex(12)

	rep.check("secrets made by the commands at the top of the file", func() (string, error) {
		if err := a.secrets(); err != nil {
			return "", err
		}
		for _, f := range []string{"postgres-password", "database-url", "setup-code"} {
			if len(a.readSecret(f)) < 16 {
				return "", fmt.Errorf("%s is shorter than 16 characters", f)
			}
		}
		// the same text is in docs/server-setup.md
		doc := docBlock(t, filepath.Join(root, "docs/server-setup.md"), "secrets")
		file := headerBlock(t, filepath.Join(root, "deploy/compose/compose.server.yaml"), "setup")
		if strings.TrimSpace(doc) != strings.TrimSpace(file) {
			return "", fmt.Errorf("the commands in docs/server-setup.md differ from the top of compose.server.yaml")
		}
		return "3 secret files, docs and compose file carry the same commands", nil
	})

	rep.check("stack starts, every service is healthy", func() (string, error) {
		start := time.Now()
		if err := a.up(); err != nil {
			return "", err
		}
		ps, err := a.ps()
		if err != nil {
			return "", err
		}
		got := map[string]string{}
		for _, e := range ps {
			got[e.Service] = e.State + "/" + e.Health
		}
		for svc, want := range map[string]string{"postgres": "running/healthy", "caddy": "running/healthy", "commander": "running/healthy"} {
			if got[svc] != want {
				return "", fmt.Errorf("%s is %q, want %q (all: %v)", svc, got[svc], want, got)
			}
		}
		return fmt.Sprintf("postgres, caddy and commander healthy, up in %s", time.Since(start).Round(time.Second)), nil
	})

	rep.check("only the proxy publishes ports", func() (string, error) {
		ps, err := a.ps()
		if err != nil {
			return "", err
		}
		var pub []string
		for _, e := range ps {
			for _, p := range e.Publishers {
				if p.PublishedPort > 0 {
					if e.Service != "caddy" {
						return "", fmt.Errorf("%s publishes port %d", e.Service, p.PublishedPort)
					}
					pub = append(pub, fmt.Sprintf("%d/%s", p.PublishedPort, p.Protocol))
				}
			}
		}
		if len(pub) == 0 {
			return "", fmt.Errorf("the proxy publishes nothing")
		}
		return "caddy: " + strings.Join(pub, ", "), nil
	})

	rep.check("the database cannot be reached from the host or from the proxy", func() (string, error) {
		if c, err := net.DialTimeout("tcp", "127.0.0.1:5432", 2*time.Second); err == nil {
			c.Close()
			return "", fmt.Errorf("127.0.0.1:5432 answers")
		}
		// the proxy is not on the database network: it cannot even find the name
		if out, err := a.compose("exec", "-T", "caddy", "nc", "-z", "-w", "3", "postgres", "5432"); err == nil {
			return "", fmt.Errorf("the proxy container reaches postgres:5432: %s", out)
		}
		note := "the host has no route to the container address"
		ip := a.inspect("postgres", "{{range .NetworkSettings.Networks}}{{.IPAddress}} {{end}}")
		for _, addr := range strings.Fields(ip) {
			if c, err := net.DialTimeout("tcp", addr+":5432", 3*time.Second); err == nil {
				c.Close()
				note = "note: this Docker lets the host reach the container address " + addr + " of the internal network (a password is still needed)"
			}
		}
		return "127.0.0.1:5432 refuses, the proxy cannot reach it; " + note, nil
	})

	rep.check("local CA of the proxy is available", func() (string, error) {
		if err := a.loadCA(); err != nil {
			return "", err
		}
		return "root certificate read from the caddy data volume", nil
	})

	c := a.client()
	rep.check("HTTPS answers, /api/health through the proxy", func() (string, error) {
		d, err := a.waitHTTPS(90 * time.Second)
		if err != nil {
			return "", err
		}
		r, err := c.do("GET", url("/api/health"), nil, nil)
		if err != nil || r.status != 200 || !strings.Contains(string(r.body), `"ok":true`) {
			return "", fmt.Errorf("health: %v %d %s", err, r.status, r.body)
		}
		return fmt.Sprintf("200 with a certificate of the local CA, ready after %s", d), nil
	})

	rep.check("HTTP redirects to HTTPS", func() (string, error) {
		r, err := c.do("GET", "http://"+hostName+"/some/page", nil, nil)
		if err != nil {
			return "", err
		}
		loc := r.header.Get("Location")
		if (r.status != 301 && r.status != 302 && r.status != 307 && r.status != 308) || !strings.HasPrefix(loc, "https://"+hostName+"/some/page") {
			return "", fmt.Errorf("status %d, Location %q", r.status, loc)
		}
		return fmt.Sprintf("%d to %s", r.status, loc), nil
	})

	rep.check("a foreign Host name is refused", func() (string, error) {
		r, err := c.do("GET", url("/api/health"), nil, map[string]string{"Host": "evil.test"})
		if err == nil && strings.Contains(string(r.body), `"ok":true`) {
			return "", fmt.Errorf("the proxy served the commander for evil.test")
		}
		// and the commander itself refuses it, with the same list the proxy would use
		out, err := a.compose("exec", "-T", "caddy", "wget", "-S", "-q", "-O", "/dev/null", "--header", "Host: evil.test", "http://commander:8780/api/health")
		if err == nil || !strings.Contains(out, "403") {
			return "", fmt.Errorf("the commander answered a foreign Host: %v %s", err, tail(out, 400))
		}
		proxy := "connection refused or no site"
		if err == nil {
			proxy = fmt.Sprintf("status %d", r.status)
		}
		return "proxy: no commander for evil.test (" + proxy + "); commander: 403", nil
	})

	rep.check("first-run setup with the chosen code", func() (string, error) {
		r, err := c.do("GET", url("/api/setup"), nil, nil)
		if err != nil || r.status != 200 || !strings.Contains(string(r.body), "true") {
			return "", fmt.Errorf("GET /api/setup: %v %d %s", err, r.status, r.body)
		}
		r, _ = c.do("POST", url("/api/setup"), map[string]string{"code": "wrong-code-wrong-code", "username": adminUser, "password": adminPW}, nil)
		if r.status != 403 {
			return "", fmt.Errorf("a wrong code gave status %d", r.status)
		}
		r, err = c.do("POST", url("/api/setup"), map[string]string{"code": a.readSecret("setup-code"), "username": adminUser, "password": adminPW}, nil)
		if err != nil || r.status != 204 {
			return "", fmt.Errorf("setup: %v %d %s", err, r.status, r.body)
		}
		r, _ = c.do("GET", url("/api/setup"), nil, nil)
		if r.status != 404 {
			return "", fmt.Errorf("setup stays open: status %d", r.status)
		}
		return "wrong code 403, right code 204 and signed in, setup closed (404)", nil
	})

	rep.check("login, and the commander sees the real client address", func() (string, error) {
		c2 := a.client()
		forged := map[string]string{"X-Forwarded-For": "203.0.113.9"}
		r, err := c2.do("POST", url("/api/auth/login"), map[string]string{"username": adminUser, "password": adminPW}, forged)
		if err != nil || r.status != 204 {
			return "", fmt.Errorf("login: %v %d %s", err, r.status, r.body)
		}
		r, err = c2.do("GET", url("/api/audit?action=login&limit=5"), nil, nil)
		if err != nil || r.status != 200 {
			return "", fmt.Errorf("audit: %v %d %s", err, r.status, r.body)
		}
		var rows []struct{ Action, Target string }
		if err := r.json(&rows); err != nil || len(rows) == 0 {
			return "", fmt.Errorf("audit rows: %v %s", err, tail(string(r.body), 300))
		}
		addr := rows[0].Target
		ip := net.ParseIP(addr)
		switch {
		case ip == nil:
			return "", fmt.Errorf("client address %q is not an address", addr)
		case addr == edgePrefix+".2":
			return "", fmt.Errorf("the commander sees the proxy (%s) as the client: PANEL_TRUSTED_PROXY does not work", addr)
		case addr == "203.0.113.9":
			return "", fmt.Errorf("the commander believed a forged X-Forwarded-For from outside")
		}
		gw, _ := run(a.dir, nil, time.Minute, "docker", "network", "inspect", a.project+"_edge", "-f", "{{range .IPAM.Config}}{{.Gateway}}{{end}}")
		return fmt.Sprintf("login audit shows %s (the proxy is %s.2, the bridge gateway of the edge network %s: this test connects from the host); a forged X-Forwarded-For was ignored", addr, edgePrefix, strings.TrimSpace(gw)), nil
	})

	rep.check("a server is added", func() (string, error) {
		r, err := c.do("POST", url("/api/servers"), map[string]any{
			"name": "Mock", "host": "host.docker.internal", "rconPort": mockPort, "password": "mockpw", "runtime": "none",
		}, nil)
		if err != nil || r.status != 201 {
			return "", fmt.Errorf("add server: %v %d %s", err, r.status, r.body)
		}
		return "201, the mock game server of internal/rcon/rcontest", nil
	})

	rep.check("event stream arrives through the proxy without buffering", func() (string, error) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		opened := time.Now()
		ch, err := c.sseLines(ctx, "/api/events")
		if err != nil {
			return "", err
		}
		first, ok := waitLine(ch, "event: servers", 5*time.Second)
		if !ok {
			return "", fmt.Errorf("no first event within 5 s: the proxy holds the stream back")
		}
		// a change while the stream is open arrives at once, long before the 20 s ping
		changed := time.Now()
		r, err := c.do("PATCH", url("/api/servers/mock"), map[string]any{"gamePort": 7778}, nil)
		if err != nil || r.status >= 300 {
			return "", fmt.Errorf("patch: %v %d %s", err, r.status, r.body)
		}
		update, ok := waitLine(ch, "event: server", 10*time.Second)
		if !ok {
			return "", fmt.Errorf("no update event within 10 s while the stream was open")
		}
		return fmt.Sprintf("first event %s after the request, the event of a change %s after the change (pings come every 20 s)", first.Sub(opened).Round(time.Millisecond), update.Sub(changed).Round(time.Millisecond)), nil
	})

	rep.check("second factor enrolled", func() (string, error) {
		r, _ := c.do("POST", url("/api/account/reauth"), map[string]string{"method": "password", "value": adminPW}, nil)
		if r.status != 204 {
			return "", fmt.Errorf("reauth: %d %s", r.status, r.body)
		}
		r, _ = c.do("POST", url("/api/account/totp"), map[string]any{}, nil)
		var begin struct{ Secret string }
		if r.status != 200 || r.json(&begin) != nil || begin.Secret == "" {
			return "", fmt.Errorf("totp begin: %d %s", r.status, tail(string(r.body), 200))
		}
		totpSecret = begin.Secret
		r, _ = c.do("POST", url("/api/account/totp/confirm"), map[string]string{"code": totp(totpSecret, time.Now())}, nil)
		if r.status != 200 {
			return "", fmt.Errorf("totp confirm: %d %s", r.status, r.body)
		}
		return "authenticator app enrolled: the secret is sealed with mfa-secret-key in the data directory", nil
	})

	var sessionClient = c
	rep.check("restart of the whole stack: account, server and session remain", func() (string, error) {
		if _, err := a.compose("down", "-t", "60"); err != nil {
			return "", err
		}
		if err := a.up(); err != nil {
			return "", err
		}
		d, err := a.waitHTTPS(90 * time.Second)
		if err != nil {
			return "", err
		}
		r, err := sessionClient.me()
		if err != nil || r.status != 200 {
			return "", fmt.Errorf("the old session is gone: %v %d %s", err, r.status, r.body)
		}
		r, _ = sessionClient.do("GET", url("/api/servers"), nil, nil)
		if r.status != 200 || !strings.Contains(string(r.body), `"Mock"`) {
			return "", fmt.Errorf("the server is gone: %d %s", r.status, tail(string(r.body), 200))
		}
		c3 := a.client()
		if err := c3.login(adminUser, adminPW, totpSecret); err != nil {
			return "", fmt.Errorf("a new login fails: %w", err)
		}
		return fmt.Sprintf("down and up, ready after %s; old session valid, server listed, new login with second factor works", d), nil
	})

	// ---- the database goes away ----

	commanderStart := func() string { return a.inspect("commander", "{{.RestartCount}} {{.State.StartedAt}}") }
	// probe is a request that certainly reads the database; assertSession also checks that the person stays signed in
	probe := func() (reply, error) { return sessionClient.do("GET", url("/api/audit?limit=1"), nil, nil) }
	assertSession := func(ctx string) (reply, error) {
		r, err := probe()
		if err != nil {
			return r, err
		}
		if m, merr := sessionClient.me(); merr == nil && m.status == 401 {
			return r, fmt.Errorf("%s: the session was ended (401): the person is logged out", ctx)
		}
		if r.status == 401 {
			return r, fmt.Errorf("%s: the session was ended (401): the person is logged out", ctx)
		}
		return r, nil
	}

	rep.check("database stopped for a minute (docker compose stop)", func() (string, error) {
		before := commanderStart()
		if _, err := a.compose("stop", "-t", "30", "postgres"); err != nil {
			return "", err
		}
		stoppedAt := time.Now()
		var first503 time.Duration
		var healthWas string
		for time.Since(stoppedAt) < 60*time.Second {
			r, err := assertSession("while stopped")
			if err != nil {
				return "", err
			}
			if r.status == 503 && first503 == 0 {
				first503 = time.Since(stoppedAt)
			}
			if r.status != 503 && first503 != 0 {
				return "", fmt.Errorf("status %d after the first 503", r.status)
			}
			h, herr := sessionClient.do("GET", url("/api/health"), nil, nil)
			if herr != nil || h.status != 200 {
				return "", fmt.Errorf("health while the database is away: %v %d", herr, h.status)
			}
			healthWas = fmt.Sprintf("%d", h.status)
			time.Sleep(3 * time.Second)
		}
		if first503 == 0 {
			return "", fmt.Errorf("a request never answered 503 while the database was stopped")
		}
		if got := a.inspect("commander", "{{.State.Running}}"); got != "true" {
			return "", fmt.Errorf("the commander exited")
		}
		if _, err := a.compose("start", "postgres"); err != nil {
			return "", err
		}
		startedAt := time.Now()
		msg, ok := poll(120*time.Second, func() (bool, string) {
			r, err := probe()
			if err != nil {
				return false, err.Error()
			}
			return r.status == 200, fmt.Sprintf("status %d", r.status)
		})
		if !ok {
			return "", fmt.Errorf("no recovery within 120 s of starting the database: %s", msg)
		}
		recovered := time.Since(startedAt).Round(100 * time.Millisecond)
		if after := commanderStart(); after != before {
			return "", fmt.Errorf("the commander restarted (%s -> %s)", before, after)
		}
		r, _ := sessionClient.do("POST", url("/api/servers"), map[string]any{"name": "Probe", "host": "host.docker.internal", "rconPort": mockPort, "password": "mockpw", "runtime": "none"}, nil)
		if r.status != 201 {
			return "", fmt.Errorf("a write after the recovery: %d %s", r.status, r.body)
		}
		sessionClient.do("DELETE", url("/api/servers/probe"), nil, nil)
		return fmt.Sprintf("first 503 after %s, health stayed %s, no 401, no restart; same session works %s after the start, writes work", first503.Round(100*time.Millisecond), healthWas, recovered), nil
	})

	// freeze stops (STOP) or wakes (CONT) every process of PostgreSQL: the open connections stay and nothing answers.
	// Not `docker pause`: a rootless podman has no cgroup to freeze.
	freeze := func(signal string) error {
		// the first process cannot be stopped from inside its container, the others are not reached from outside
		if _, err := run(a.dir, nil, time.Minute, "docker", "kill", "-s", signal, a.cid("postgres")); err != nil {
			return err
		}
		_, err := run(a.dir, nil, time.Minute, "docker", "exec", a.cid("postgres"), "sh", "-c", "kill -"+signal+" -1")
		return err
	}
	rep.check("database hangs (every process stopped): a request ends within the documented time", func() (string, error) {
		before := commanderStart()
		unpaused := false
		defer func() {
			if !unpaused {
				freeze("CONT")
			}
		}()
		if err := freeze("STOP"); err != nil {
			return "", err
		}
		pausedAt := time.Now()
		r, err := assertSession("first request while hanging")
		if err != nil {
			return "", err
		}
		firstReq := r.took
		if r.status != 503 {
			return "", fmt.Errorf("first request while hanging: status %d", r.status)
		}
		// docs/database.md: a statement ends after 10 s; allow the check of the lock connection on top
		if firstReq > 25*time.Second {
			return "", fmt.Errorf("the first request took %s, the documented limit is 10 s (25 s with the lock check)", firstReq)
		}
		// once the commander knows, requests fail at once
		var fast time.Duration
		msg, ok := poll(40*time.Second, func() (bool, string) {
			r, err := probe()
			if err != nil {
				return false, err.Error()
			}
			fast = r.took
			return r.status == 503 && r.took < 2*time.Second, fmt.Sprintf("status %d after %s", r.status, r.took)
		})
		if !ok {
			return "", fmt.Errorf("requests do not fail fast once the database is known to hang: %s", msg)
		}
		for time.Since(pausedAt) < 30*time.Second {
			if _, err := assertSession("while hanging"); err != nil {
				return "", err
			}
			time.Sleep(3 * time.Second)
		}
		if err := freeze("CONT"); err != nil {
			return "", err
		}
		unpaused = true
		unpausedAt := time.Now()
		msg, ok = poll(120*time.Second, func() (bool, string) {
			r, err := probe()
			if err != nil {
				return false, err.Error()
			}
			return r.status == 200, fmt.Sprintf("status %d", r.status)
		})
		if !ok {
			return "", fmt.Errorf("no recovery within 120 s of the wake-up: %s", msg)
		}
		if after := commanderStart(); after != before {
			return "", fmt.Errorf("the commander restarted (%s -> %s)", before, after)
		}
		return fmt.Sprintf("first request ended with 503 after %s, later ones after %s, no 401, no restart; recovered %s after the wake-up", firstReq.Round(time.Millisecond), fast.Round(time.Millisecond), time.Since(unpausedAt).Round(100*time.Millisecond)), nil
	})

	rep.check("database container killed (kill -9): the commander takes its lock again", func() (string, error) {
		before := commanderStart()
		since := time.Now().UTC().Format(time.RFC3339)
		if _, err := run(a.dir, nil, time.Minute, "docker", "kill", "-s", "KILL", a.cid("postgres")); err != nil {
			return "", err
		}
		killedAt := time.Now()
		if err := a.up(); err != nil { // starts it again if the restart policy has not
			return "", err
		}
		msg, ok := poll(150*time.Second, func() (bool, string) {
			r, err := probe()
			if err != nil {
				return false, err.Error()
			}
			return r.status == 200, fmt.Sprintf("status %d", r.status)
		})
		if !ok {
			return "", fmt.Errorf("no recovery after the kill: %s", msg)
		}
		recovered := time.Since(killedAt).Round(100 * time.Millisecond)
		// The commander checks its lock connection every few seconds (lockPing), so a database that is back at once has
		// answered before the loss is noticed: wait for the log, then ask for a write.
		var logs string
		if _, ok := poll(60*time.Second, func() (bool, string) {
			logs, _ = a.compose("logs", "--no-color", "--since", since, "commander")
			return strings.Contains(logs, "is held again"), ""
		}); !ok {
			return "", fmt.Errorf("no log line that the lock is held again:\n%s", tail(logs, 1500))
		}
		// a write needs the lock
		var wmsg string
		_, wok := poll(60*time.Second, func() (bool, string) {
			r, _ := sessionClient.do("POST", url("/api/servers"), map[string]any{"name": "Probe", "host": "host.docker.internal", "rconPort": mockPort, "password": "mockpw", "runtime": "none"}, nil)
			wmsg = fmt.Sprintf("%d %s", r.status, tail(string(r.body), 100))
			return r.status == 201, wmsg
		})
		if !wok {
			return "", fmt.Errorf("writes still refused after the recovery: %s", wmsg)
		}
		sessionClient.do("DELETE", url("/api/servers/probe"), nil, nil)
		if after := commanderStart(); after != before {
			return "", fmt.Errorf("the commander restarted (%s -> %s)", before, after)
		}
		return fmt.Sprintf("reads again %s after the kill, writes work, the log says the lock is held again, no restart of the commander", recovered), nil
	})

	rep.check("backup as docs/server-setup.md says", func() (string, error) {
		block := docBlock(t, filepath.Join(root, "docs/server-setup.md"), "backup")
		if _, err := a.bash(block); err != nil {
			return "", err
		}
		var sizes []string
		for _, f := range []string{"backup/rcon.dump", "backup/data.tgz"} {
			fi, err := os.Stat(filepath.Join(a.dir, f))
			if err != nil || fi.Size() < 100 {
				return "", fmt.Errorf("%s missing or empty: %v", f, err)
			}
			sizes = append(sizes, fmt.Sprintf("%s %d bytes", filepath.Base(f), fi.Size()))
		}
		return strings.Join(sizes, ", "), nil
	})

	rep.check("docker compose stop ends the commander cleanly within its grace period", func() (string, error) {
		cid := a.cid("commander")
		start := time.Now()
		if _, err := a.compose("stop"); err != nil {
			return "", err
		}
		took := time.Since(start).Round(100 * time.Millisecond)
		code := a.inspect("commander", "{{.State.ExitCode}}")
		if code != "0" {
			return "", fmt.Errorf("the commander (%s) exited with %s", cid[:12], code)
		}
		if took >= 60*time.Second {
			return "", fmt.Errorf("stop took %s", took)
		}
		return fmt.Sprintf("all services stopped in %s, commander exit code 0 (grace period 60 s)", took), nil
	})

	// ---- restore into a second, empty stack ----

	restoreDoc := docBlock(t, filepath.Join(root, "docs/server-setup.md"), "restore")
	copyBackup := func(b *stack) {
		if err := os.MkdirAll(filepath.Join(b.dir, "backup"), 0o700); err != nil {
			t.Fatal(err)
		}
		for _, f := range []string{"rcon.dump", "data.tgz"} {
			data, err := os.ReadFile(filepath.Join(a.dir, "backup", f))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(b.dir, "backup", f), data, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	// stack A keeps its volumes but must free ports 80 and 443
	if _, err := a.compose("down", "-t", "5"); err != nil {
		t.Fatal(err)
	}

	b := newStack(t, root, "rcon-stack-b", img, tag, true)
	rep.check("restore into a second, empty stack: login and second factor work", func() (string, error) {
		if err := b.secrets(); err != nil {
			return "", err
		}
		copyBackup(b)
		if out, err := b.bash(restoreDoc); err != nil {
			return "", fmt.Errorf("%w\n%s", err, out)
		}
		if err := b.loadCA(); err != nil {
			return "", err
		}
		if _, err := b.waitHTTPS(120 * time.Second); err != nil {
			return "", err
		}
		cb := b.client()
		// the commander key files came from the backup: the sealed second-factor secret can be read
		if err := cb.login(adminUser, adminPW, totpSecret); err != nil {
			return "", fmt.Errorf("login with the second factor in the restored stack: %w", err)
		}
		r, _ := cb.do("GET", url("/api/servers"), nil, nil)
		if r.status != 200 || !strings.Contains(string(r.body), `"Mock"`) {
			return "", fmt.Errorf("the server is not in the restored stack: %d %s", r.status, tail(string(r.body), 200))
		}
		return "password and authenticator code accepted (mfa-secret-key restored with the database), server listed", nil
	})
	if _, err := b.compose("down", "-v", "-t", "5"); err != nil {
		t.Fatal(err)
	}

	cNo := newStack(t, root, "rcon-stack-c", img, tag, true)
	rep.check("the same restore without the data directory is refused", func() (string, error) {
		if err := cNo.secrets(); err != nil {
			return "", err
		}
		copyBackup(cNo)
		block := dropLines(restoreDoc, "tar xzf")
		if out, err := cNo.bash(block); err != nil {
			return "", fmt.Errorf("%w\n%s", err, out)
		}
		msg, ok := poll(90*time.Second, func() (bool, string) {
			logs, _ := cNo.compose("logs", "--no-color", "commander")
			if keyRefusal.MatchString(logs) {
				return true, logs
			}
			return false, tail(logs, 600)
		})
		if !ok {
			return "", fmt.Errorf("no message that the key file must be restored:\n%s", msg)
		}
		ready := false
		cc := cNo.client()
		cNo.loadCA()
		if r, err := cc.do("GET", url("/api/health"), nil, nil); err == nil && r.status == 200 {
			ready = true
		}
		line := ""
		for _, l := range strings.Split(msg, "\n") {
			if keyRefusal.MatchString(l) {
				if m := keySentence.FindString(l); m != "" {
					line = m
				}
				break
			}
		}
		if ready {
			return "", fmt.Errorf("the commander answers although its key file is missing")
		}
		return "the commander refuses to start: \"" + line + "\" and tells to restore the file", nil
	})
}

// postgres18 is the database image of the stacks made with version 0.4.0 or older.
const postgres18 = "public.ecr.aws/docker/library/postgres:18-alpine@sha256:8b91ad9fee480dd9c050dd82285299bd6922db2a7cf19afb00fdb936ec561ce5"

var postgresImage = regexp.MustCompile(`(?m)^    image: \S+/postgres:\S+$`)

// A stack made with PostgreSQL 18 moves to the version of today's compose file with the commands of the docs, and the new
// version on the old files stops without touching them.
func TestPostgresMajor(t *testing.T) {
	need(t, "docker")
	root := repoRoot(t)
	rep := newReport(t, "A new major version of PostgreSQL (docs/server-setup.md)")
	img, tag := image(t, root)
	s := newStack(t, root, "rcon-stack-major", img, tag, false)
	file := filepath.Join(s.dir, "compose.server.yaml")
	today, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(postgresImage.FindAll(today, -1)); n != 1 {
		t.Fatalf("%d image lines of postgres in the compose file, want 1", n)
	}
	before := postgresImage.ReplaceAll(today, []byte("    image: "+postgres18))
	use := func(content []byte) {
		t.Helper()
		if err := os.WriteFile(file, content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	version := func() string {
		out, err := s.compose("exec", "-T", "postgres", "psql", "-U", "rcon", "-d", "rcon", "-Atc", "show server_version")
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out)
	}
	adminPW := randHex(12)
	signIn := func() error {
		if err := s.loadCA(); err != nil {
			return err
		}
		if _, err := s.waitHTTPS(120 * time.Second); err != nil {
			return err
		}
		c := s.client()
		if err := c.login(adminUser, adminPW, ""); err != nil {
			return err
		}
		r, err := c.do("GET", url("/api/servers"), nil, nil)
		if err != nil || r.status != 200 || !strings.Contains(string(r.body), `"Before the move"`) {
			return fmt.Errorf("the server is not listed: %v %d %s", err, r.status, tail(string(r.body), 200))
		}
		return nil
	}

	rep.check("a stack on PostgreSQL 18 with an account and a server", func() (string, error) {
		use(before)
		if err := s.secrets(); err != nil {
			return "", err
		}
		if err := s.up(); err != nil {
			return "", err
		}
		if err := s.loadCA(); err != nil {
			return "", err
		}
		if _, err := s.waitHTTPS(120 * time.Second); err != nil {
			return "", err
		}
		c := s.client()
		r, err := c.do("POST", url("/api/setup"), map[string]string{"code": s.readSecret("setup-code"), "username": adminUser, "password": adminPW}, nil)
		if err != nil || r.status != 204 {
			return "", fmt.Errorf("setup: %v %d %s", err, r.status, r.body)
		}
		r, err = c.do("POST", url("/api/servers"), map[string]any{"name": "Before the move", "host": "127.0.0.1", "rconPort": 9, "password": "mockpw", "runtime": "none"}, nil)
		if err != nil || r.status != 201 {
			return "", fmt.Errorf("add server: %v %d %s", err, r.status, r.body)
		}
		v := version()
		if !strings.HasPrefix(v, "18.") {
			return "", fmt.Errorf("the database is %s, want 18", v)
		}
		return "PostgreSQL " + v, nil
	})

	rep.check("the new version on the old files stops and changes nothing", func() (string, error) {
		use(today)
		pullImages(t, s.dir, s.env, nil)
		if _, err := s.compose("up", "-d", "--wait", "--wait-timeout", "60", "postgres"); err == nil {
			return "", fmt.Errorf("the database started: with an empty database, or the image reads old files now")
		}
		logs, _ := s.compose("logs", "--no-color", "postgres")
		if !strings.Contains(logs, "there appears to be PostgreSQL data in") {
			return "", fmt.Errorf("not the message the docs quote:\n%s", tail(logs, 1500))
		}
		use(before)
		if err := s.up(); err != nil {
			return "", err
		}
		if err := signIn(); err != nil {
			return "", fmt.Errorf("back on 18: %w", err)
		}
		return "refused with the message of the docs; back on 18 the account and the server are there", nil
	})

	rep.check("moved as docs/server-setup.md says", func() (string, error) {
		doc := filepath.Join(root, "docs/server-setup.md")
		if out, err := s.bash(docBlock(t, doc, "postgres-major-dump")); err != nil {
			return "", fmt.Errorf("%w\n%s", err, out)
		}
		use(today)
		if out, err := s.bash(docBlock(t, doc, "postgres-major-restore")); err != nil {
			return "", fmt.Errorf("%w\n%s", err, out)
		}
		if err := signIn(); err != nil {
			return "", err
		}
		v := version()
		if strings.HasPrefix(v, "18.") {
			return "", fmt.Errorf("the database is still %s", v)
		}
		if out, err := s.compose("exec", "-T", "postgres", "rm", "-r", "/var/lib/postgresql/18"); err != nil {
			return "", fmt.Errorf("the old files cannot be removed: %w\n%s", err, out)
		}
		return "PostgreSQL " + v + ": login works, the server is listed, the old files can be removed", nil
	})
}

func TestPortainer(t *testing.T) {
	need(t, "docker")
	root := repoRoot(t)
	img, tag := image(t, root)

	// Portainer runs the pasted file with the variables of the form and no files around it
	t.Run("server", func(t *testing.T) {
		rep := newReport(t, "Portainer server stack (deploy/portainer/compose.server.yaml): variables only, empty folder")
		empty := t.TempDir()
		project := "rcon-portainer-server"
		code := randHex(12)
		pw := randHex(24)
		adminPW := randHex(12)
		env := []string{"COMPOSE_PROJECT_NAME=" + project, "DOMAIN=" + hostName, "POSTGRES_PASSWORD=" + pw, "PANEL_SETUP_CODE=" + code,
			"RCON_COMMANDER_IMAGE=" + img, "RCON_COMMANDER_VERSION=" + tag}
		file := filepath.Join(root, "deploy/portainer/compose.server.yaml")
		compose := func(args ...string) (string, error) {
			return run(empty, env, 12*time.Minute, "docker", append([]string{"compose", "-f", file, "--project-directory", empty}, args...)...)
		}
		t.Cleanup(func() {
			if t.Failed() {
				out, _ := compose("logs", "--no-color", "--tail", "100")
				t.Logf("---- logs\n%s", out)
			}
			compose("down", "-v", "--remove-orphans", "-t", "5")
		})
		rep.check("portainer server stack starts from variables only", func() (string, error) {
			pullImages(t, empty, env, []string{"-f", file, "--project-directory", empty})
			if _, err := compose("up", "-d", "--wait", "--wait-timeout", "240"); err != nil {
				return "", err
			}
			entries, _ := os.ReadDir(empty)
			if len(entries) != 0 {
				return "", fmt.Errorf("the stack wrote files into the folder")
			}
			return "up --wait ok with DOMAIN, POSTGRES_PASSWORD and PANEL_SETUP_CODE, nothing on the host", nil
		})
		s := &stack{t: t, dir: empty}
		var cid string
		rep.check("portainer server stack: HTTPS, setup and login", func() (string, error) {
			dst := filepath.Join(empty, ".root.crt")
			if _, ok := poll(60*time.Second, func() (bool, string) {
				id, _ := compose("ps", "-q", "caddy")
				cid = strings.TrimSpace(id)
				_, err := run(empty, nil, time.Minute, "docker", "cp", cid+":/data/caddy/pki/authorities/local/root.crt", dst)
				return err == nil, ""
			}); !ok {
				return "", fmt.Errorf("no root certificate")
			}
			s.rootPEM, _ = os.ReadFile(dst)
			if _, err := s.waitHTTPS(90 * time.Second); err != nil {
				return "", err
			}
			c := s.client()
			r, _ := c.do("POST", url("/api/setup"), map[string]string{"code": code, "username": adminUser, "password": adminPW}, nil)
			if r.status != 204 {
				return "", fmt.Errorf("setup: %d %s", r.status, r.body)
			}
			c2 := s.client()
			if err := c2.login(adminUser, adminPW, ""); err != nil {
				return "", err
			}
			return "setup with the code from the variable, then login over HTTPS", nil
		})
	})

	t.Run("simple", func(t *testing.T) {
		rep := newReport(t, "Portainer simple stack (deploy/portainer/compose.simple.yaml): variables only, empty folder")
		empty := t.TempDir()
		code := randHex(12)
		adminPW := randHex(12)
		env := []string{"COMPOSE_PROJECT_NAME=rcon-portainer-simple", "PANEL_SETUP_CODE=" + code, "PORT=18780",
			"RCON_COMMANDER_IMAGE=" + img, "RCON_COMMANDER_VERSION=" + tag}
		file := filepath.Join(root, "deploy/portainer/compose.simple.yaml")
		compose := func(args ...string) (string, error) {
			return run(empty, env, 12*time.Minute, "docker", append([]string{"compose", "-f", file, "--project-directory", empty}, args...)...)
		}
		t.Cleanup(func() {
			if t.Failed() {
				out, _ := compose("logs", "--no-color", "--tail", "100")
				t.Logf("---- logs\n%s", out)
			}
			compose("down", "-v", "--remove-orphans", "-t", "5")
		})
		rep.check("portainer simple stack: start, setup and login (SQLite)", func() (string, error) {
			pullImages(t, empty, env, []string{"-f", file, "--project-directory", empty})
			if _, err := compose("up", "-d", "--wait", "--wait-timeout", "120"); err != nil {
				return "", err
			}
			c := newClient(nil, "", "18780")
			base := "http://localhost:80"
			if _, ok := poll(60*time.Second, func() (bool, string) {
				r, err := c.do("GET", base+"/api/health", nil, nil)
				return err == nil && r.status == 200, ""
			}); !ok {
				return "", fmt.Errorf("no health answer on port 18780")
			}
			r, _ := c.do("POST", base+"/api/setup", map[string]string{"code": code, "username": adminUser, "password": adminPW}, nil)
			if r.status != 204 {
				return "", fmt.Errorf("setup: %d %s", r.status, r.body)
			}
			r, _ = c.do("POST", base+"/api/auth/login", map[string]string{"username": adminUser, "password": adminPW}, nil)
			if r.status != 204 {
				return "", fmt.Errorf("login: %d %s", r.status, r.body)
			}
			return "one container, SQLite: setup with the code from the variable, login", nil
		})
	})
}
