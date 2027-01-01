// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Command rcon-commander is the Firestorm RCON Commander: one binary with the web UI
// embedded.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/api"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/auth"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/bans"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/config"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/fleet"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/history"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/idp"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/instance"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/privacy"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/updates"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/web"
)

var version = "dev"

// defaultSourceURL is the upstream source; a modified deployment points -source-url at its own.
const defaultSourceURL = "https://github.com/TECBURST-FOUNDRY/firestorm-rcon-commander"

// parseSourceURL accepts an http or https URL with a host and no credentials:
// the UI renders it as a link.
func parseSourceURL(s string) (string, error) {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || strings.ContainsAny(s, " \t\r\n") {
		return "", fmt.Errorf("source-url: %q is not an http(s) URL", s)
	}
	return s, nil
}

func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func main() {
	listen := flag.String("listen", env("PANEL_LISTEN", "127.0.0.1:8790"), "address(es) to listen on, comma-separated, e.g. 127.0.0.1:8780,192.168.1.5:8780 (env PANEL_LISTEN)")
	data := flag.String("data", env("PANEL_DATA", ""), "data directory (env PANEL_DATA); without it: ./data if that exists, else the folder data next to the program if it can be written to, else ./data")
	lan := flag.Bool("lan", false, "listen on this computer and on its home-network (private IPv4) addresses so that a phone can reach the commander, and print the address; cannot be combined with -listen")
	noBrowser := flag.Bool("no-browser", false, "do not open the browser on a first start in a terminal window")
	setupCodeFile := flag.String("setup-code-file", env("PANEL_SETUP_CODE_FILE", ""), "file holding a setup code you choose (at least 16 letters and digits) instead of a generated one, for installs where nobody can read the data folder; the environment variable PANEL_SETUP_CODE holds it instead (both is an error); used only while no account exists, never stored (env PANEL_SETUP_CODE_FILE)")
	manifest := flag.String("manifest-url", env("PANEL_MANIFEST_URL", updates.DefaultManifestURL), "game version manifest URL (env PANEL_MANIFEST_URL)")
	seed := flag.String("seed-server", env("PANEL_SEED_SERVER", ""), `add this server if none exists yet: "name=Home,host=127.0.0.1,rconPort=7777,passwordFile=/path,runtime=systemd,unit=firestorm-server,userUnit=true" (env PANEL_SEED_SERVER)`)
	proxies := flag.String("trusted-proxy", env("PANEL_TRUSTED_PROXY", ""), "comma-separated CIDRs/IPs of reverse proxies whose X-Forwarded-For/-Proto are trusted; without it the peer address is the client (env PANEL_TRUSTED_PROXY)")
	hosts := flag.String("allowed-hosts", env("PANEL_ALLOWED_HOSTS", ""), `comma-separated Host names the panel answers to, "*" for any; default: the listen host, localhost, 127.0.0.1, ::1 (env PANEL_ALLOWED_HOSTS)`)
	passwordDir := flag.String("password-dir", env("PANEL_PASSWORD_DIR", ""), "directory the API may take RCON password files from; empty = the API accepts no passwordFile. Whoever may change a server's connection (servers.connection) can use every password file in this directory for any server (env PANEL_PASSWORD_DIR)")
	updateDir := flag.String("update-command-dir", env("PANEL_UPDATE_COMMAND_DIR", ""), "if set, the program of an update command set through the API must be inside this directory (env PANEL_UPDATE_COMMAND_DIR)")
	initialPW := flag.String("initial-admin-password-file", env("PANEL_INITIAL_ADMIN_PASSWORD_FILE", ""), "file holding the first admin password, read only on a fresh install (a mounted secret); default: $CREDENTIALS_DIRECTORY/initial-admin-password if present (env PANEL_INITIAL_ADMIN_PASSWORD_FILE)")
	sourceURL := flag.String("source-url", env("PANEL_SOURCE_URL", defaultSourceURL), "where the source code of this build is offered to its users (AGPL section 13); change it when you run a modified version (env PANEL_SOURCE_URL)")
	publicURL := flag.String("public-url", env("PANEL_PUBLIC_URL", ""), "the address users reach the panel at, https://host[:port] (http only for localhost); needed for login with Discord or OIDC (each provider has its own redirect URI under it); the host is added to -allowed-hosts (env PANEL_PUBLIC_URL)")
	configPath := flag.String("config", env("PANEL_CONFIG", ""), "configuration file (YAML) for roles, bindings, login providers, server tags and settings; applied at start and again on SIGHUP, on the reload button and when the file changes; see docs/config.md (env PANEL_CONFIG)")
	checkConfig := flag.String("check-config", "", "check this configuration file (syntax, fields, secret references, rules that need no database) and exit: status 1 and file:line:column messages when it is wrong")
	resetTwoFactor := flag.String("reset-two-factor", "", "remove every second factor (authenticator app, passkeys, recovery codes) of this user in the data directory, end its sessions and API tokens, and exit: the way back in for a break-glass admin who lost the authenticator; run it on the host, with the commander stopped or running")
	dbURLFile := flag.String("database-url-file", env("PANEL_DATABASE_URL_FILE", ""), "use PostgreSQL: a file that holds the connection URL, postgres://user:password@host:5432/database (a secret, so never a flag; the environment variable PANEL_DATABASE_URL holds it instead; both is an error); without either the commander uses SQLite in the data directory (env PANEL_DATABASE_URL_FILE)")
	copyToPG := flag.Bool("copy-sqlite-to-postgres", false, "stop the commander first: copy <data>/panel.db into the EMPTY PostgreSQL database named by -database-url-file or PANEL_DATABASE_URL in one transaction, compare the row counts, print them and exit; the SQLite file is brought to the current version (RCON passwords sealed), else only read")
	restoreAdmin := flag.Bool("restore-admin", false, "give the local account admin its Super admin binding back and enable it, in the configured database, and exit: the way back in after the binding was removed")
	enableLocal := flag.Bool("enable-local-login", false, "switch password login back on in the configured database and exit: the way back in when every provider is down")
	repairConfig := flag.Bool("repair-config-state", false, "write what the commander remembers of earlier runs of the configuration file (which settings it owns, which server and role its names mean) anew where it cannot be read, in the configured database, and exit: the way on when the file is refused with broken_state; then check the names in the file and reload it")
	confirmNames := flag.Bool("confirm-config-names", false, "after -repair-config-state: tie names of the configuration file to the roles and servers that have them now, and exit; the names follow as arguments, each role:NAME or server:NAME, as the problem name_unconfirmed gives them")
	acceptNewKeys := flag.Bool("accept-new-keys", false, "start with new key files although the database holds values sealed with the old ones (they are lost: second-factor secrets, provider client secrets, RCON passwords, identifier keys); on SQLite only the key file of the RCON passwords is checked")
	showVersion := flag.Bool("version", false, "print the version and exit")
	checkHealth := flag.Bool("healthcheck", false, "ask /api/health of the commander on the -listen address and exit: status 0 when it answers 200, else 1; reads the listen address and allowed hosts only, opens no database or data directory (the health check of the container image)")
	flag.Parse()
	// before anything that touches the disk: finding the data folder already writes a probe file
	if *checkHealth && !*showVersion {
		addr, err := listenAddresses(*listen, *lan)
		if err != nil {
			die(err)
		}
		os.Exit(runHealthcheck(addr, *hosts, os.Stderr, healthcheckTimeout))
	}
	if *data == "" {
		*data = defaultDataDir()
	}
	if *showVersion {
		fmt.Println(version)
		return
	}
	if *checkConfig != "" {
		os.Exit(runCheckConfig(*checkConfig, os.Stdout, os.Stderr))
	}
	dbURL, err := takeDatabaseURL(*dbURLFile)
	if err != nil {
		die(err)
	}
	switch {
	case *copyToPG:
		if err := copySQLiteToPostgres(*data, dbURL, os.Stdout); err != nil {
			die(err)
		}
		return
	case *resetTwoFactor != "":
		if err := resetUserTwoFactor(*data, dbURL, *resetTwoFactor); err != nil {
			die(err)
		}
		return
	case *resetPassword != "":
		if err := resetUserPassword(*data, dbURL, *publicURL, *resetPassword, os.Stdout); err != nil {
			die(err)
		}
		return
	case *restoreAdmin:
		if err := restoreAdminAccount(*data, dbURL, os.Stdout); err != nil {
			die(err)
		}
		return
	case *enableLocal:
		if err := enableLocalLogin(*data, dbURL, os.Stdout); err != nil {
			die(err)
		}
		return
	case *repairConfig:
		if err := repairConfigState(*data, dbURL, os.Stdout); err != nil {
			die(err)
		}
		return
	case *confirmNames:
		if err := confirmConfigNames(*data, dbURL, flag.Args(), os.Stdout); err != nil {
			die(err)
		}
		return
	}
	if *listen, err = listenAddresses(*listen, *lan); err != nil {
		die(err)
	}
	addrs, err := parseListen(*listen)
	if err != nil {
		die(err)
	}
	pfx, err := parsePrefixes(*proxies)
	if err != nil {
		die(err)
	}
	src, err := parseSourceURL(*sourceURL)
	if err != nil {
		die(err)
	}
	pub, err := idp.ParsePublicURL(*publicURL)
	if err != nil {
		die(err)
	}
	cfgPath := *configPath
	if pub == "" { // settings.publicUrl of the file stands in for the flag
		src := cfgPath
		if src == "" {
			src = filepath.Join(*data, config.StoredFile)
		}
		pub = config.PublicURLOf(src)
	}
	opts := options{
		publicURL:       pub,
		publicURLFlag:   strings.TrimRight(strings.TrimSpace(*publicURL), "/"),
		configPath:      cfgPath,
		sourceURL:       src,
		trustedProxies:  pfx,
		allowedHosts:    splitList(*hosts),
		initialPassword: initialPasswordPath(*initialPW),
		policy:          fleet.Policy{PasswordDir: *passwordDir, UpdateCommandDir: *updateDir},
	}
	if len(opts.allowedHosts) == 0 {
		opts.allowedHosts = api.DefaultAllowedHosts(addrs...)
	}
	opts.allowedHosts = withPublicHost(opts.allowedHosts, pub)
	opts.databaseURL, opts.acceptNewKeys = dbURL, *acceptNewKeys
	opts.lan, opts.noBrowser = *lan, *noBrowser
	if opts.setupCode, err = readChosenSetupCode(*setupCodeFile); err != nil {
		die(err)
	}
	if err := run(addrs, *data, *manifest, *seed, opts); err != nil {
		die(err)
	}
}

type options struct {
	trustedProxies []netip.Prefix
	allowedHosts   []string
	policy         fleet.Policy
	sourceURL      string
	// publicURL is -public-url ("" = not set), without a trailing slash.
	publicURL string
	// publicURLFlag is -public-url as given ("" = not set); configPath is -config.
	publicURLFlag, configPath string
	// initialPassword is the file with the first admin password ("" = generate one).
	initialPassword string
	// databaseURL is the PostgreSQL URL ("" = SQLite in the data directory); a secret: never logged.
	databaseURL   string
	acceptNewKeys bool
	// setupCode is the setup code the operator chose ("" = generate one); a secret: never logged.
	setupCode string
	// lan is -lan; noBrowser is -no-browser.
	lan, noBrowser bool
}

// initialPasswordPath is the flag value, else a systemd credential named
// initial-admin-password (LoadCredential=) if one exists, else "".
func initialPasswordPath(flagValue string) string {
	if flagValue != "" {
		return flagValue
	}
	if d := os.Getenv("CREDENTIALS_DIRECTORY"); d != "" {
		p := filepath.Join(d, "initial-admin-password")
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

// setupAuth starts the auth service and logs how the admin password came to
// be. The password itself is never logged.
func setupAuth(st *store.Store, dataDir, passwordFile, setupCode string) (*auth.Service, error) {
	au, created, err := auth.NewWithOptions(st, dataDir, auth.Options{InitialPasswordFile: passwordFile, Setup: true, SetupCode: setupCode})
	if err != nil {
		if errors.Is(err, auth.ErrChosenCodeShort) {
			err = fmt.Errorf("PANEL_SETUP_CODE or -setup-code-file: %w", err)
		}
		return nil, err
	}
	switch {
	case created && passwordFile != "":
		log.Printf("first start: user admin was created with the password from %s", passwordFile)
	case created:
		log.Printf("first start: user admin was created, its initial password is in %s", au.InitialPath())
	case passwordFile != "":
		log.Printf("initial admin password file %s ignored: users already exist", passwordFile)
	case au.SetupOpen() && au.SetupChosen():
		log.Printf("setup is open: enter the setup code you chose (PANEL_SETUP_CODE or -setup-code-file) in the web UI to create the first administrator")
	case au.SetupOpen():
		log.Printf("setup is open: enter the setup code from %s in the web UI to create the first administrator", au.SetupPath())
	}
	return au, nil
}

// withPublicHost adds the host of the public URL to the allowed Host names: the
// provider sends the browser back to it, and the panel would answer 403 to its
// own address otherwise.
func withPublicHost(hosts []string, publicURL string) []string {
	if publicURL == "" {
		return hosts
	}
	u, err := url.Parse(publicURL)
	if err != nil {
		return hosts
	}
	for _, h := range hosts {
		if h == "*" || strings.EqualFold(h, u.Hostname()) {
			return hosts
		}
	}
	return append(hosts, u.Hostname())
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// parsePrefixes reads a comma-separated list of CIDRs or single IPs.
func parsePrefixes(s string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, p := range splitList(s) {
		if pf, err := netip.ParsePrefix(p); err == nil {
			out = append(out, pf)
		} else if a, err := netip.ParseAddr(p); err == nil {
			out = append(out, netip.PrefixFrom(a, a.BitLen()))
		} else {
			return nil, fmt.Errorf("trusted-proxy: %q is not an IP or CIDR", p)
		}
	}
	return out, nil
}

func run(listen []string, dataDir, manifestURL, seed string, opts options) error {
	// bind first: a bad address stops the start before anything else is opened
	listeners, err := listenAll(listen)
	if err != nil {
		return err
	}
	defer closeAll(listeners)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// a lost one-commander lock stops the program: two commanders on one database cannot both be right
	var lockLost atomic.Pointer[error]
	st, err := openDatabase(ctx, dataDir, opts.databaseURL, openOptions{lock: true, acceptNewKeys: opts.acceptNewKeys, lost: func(err error) {
		lockLost.Store(&err)
		log.Printf("stopping: %v", err)
		stop()
	}})
	if err != nil {
		return err
	}
	defer st.Close()
	if err := checkServerPasswordKey(st, dataDir, opts.acceptNewKeys); err != nil {
		return err
	}
	waitRetention := func() {}
	defer func() { waitRetention() }() // last before the database closes: the other steps of a stop run meanwhile
	au, err := setupAuth(st, dataDir, opts.initialPassword, opts.setupCode)
	if err != nil {
		return err
	}
	keys, err := privacy.NewKeyer(dataDir)
	if err != nil {
		return err
	}
	rb, err := rbac.New(st)
	if err != nil {
		return err
	}
	box, err := idp.NewBox(dataDir)
	if err != nil {
		return err
	}
	ip, err := idp.New(st, box, opts.publicURL)
	if err != nil {
		return err
	}
	bs, err := bans.New(st)
	if err != nil {
		return err
	}
	defer bs.FlushHits() // after the instances are stopped (they are deferred below): the last hits are written
	hist, err := history.New(st)
	if err != nil {
		return err
	}
	defer hist.Close()

	upd := updates.New(manifestURL, nil)
	al := audit.New(st)
	pwBox, err := fleet.NewBox(dataDir)
	if err != nil {
		return err
	}
	fl := fleet.New(st, pwBox, instance.Deps{Bans: bs, History: hist, LatestBuild: upd.LatestBuild, Audit: al})
	fl.Policy = opts.policy
	upd.Src = fl
	upd.OnChange = fl.RecheckAll
	if err := fl.Load(ctx); err != nil {
		return err
	}
	defer fl.Shutdown()
	if seed != "" && fl.Count() == 0 {
		in, err := parseSeed(seed)
		if err != nil {
			return fmt.Errorf("seed-server: %w", err)
		}
		if _, err := fl.Seed(in); err != nil {
			return fmt.Errorf("seed-server: %w", err)
		}
		log.Printf("seeded server %q", in.Name)
	}
	go upd.Run(ctx)
	go ip.Run(ctx)
	if opts.publicURL != "" {
		log.Printf("public URL %s: the redirect URI of each login provider is %s<provider id>", opts.publicURL, ip.CallbackBase())
	}

	var ui fs.FS
	if sub, err := fs.Sub(web.FS, "dist"); err == nil {
		ui = sub
	}
	go al.Run(ctx) // writes what the database did not take earlier
	cfg := &config.Manager{DataDir: dataDir, FlagPath: opts.configPath,
		Engine: &config.Engine{DB: st, RBAC: rb, IDP: ip, Auth: au, Fleet: fl, Audit: al, PublicURLFlag: opts.publicURLFlag}}
	deps := api.Deps{Auth: au, Fleet: fl, Bans: bs, History: hist, Updates: upd, RBAC: rb, Audit: al, Keys: keys, IDP: ip, Config: cfg, Version: version, UI: ui, SourceURL: opts.sourceURL,
		TrustedProxies: opts.trustedProxies, AllowedHosts: opts.allowedHosts}
	// ended before the steps above are undone, also when a listener failed. Not with stop(): that gives the signals
	// back, and a second Ctrl+C would then kill the program in the middle of its stop.
	cleanUp, endCleanUp := context.WithCancel(ctx)
	defer endCleanUp()
	waitRetention = startRetention(cleanUp, st, hist, al)
	// Shutdown waits for every open request and an event stream (a browser tab) never ends by itself: the streams
	// are told to end when it begins, so a stop does not wait out the full five seconds. Other requests are left
	// to finish.
	stopping := make(chan struct{})
	deps.Stopping = stopping
	srv := &http.Server{Handler: api.New(deps)} //nolint:gosec // G112: ApplyLimits sets the header time, below
	srv.RegisterOnShutdown(func() { close(stopping) })
	api.ApplyLimits(srv) // header size, header time, idle time; the connection caps are on the listeners
	for i, l := range listeners {
		listeners[i] = api.LimitListener(l, opts.trustedProxies)
	}
	cfg.Start(ctx) // after api.New: it wires the hooks that end sessions and streams
	urls := make([]string, len(listen))
	for i, a := range listen {
		urls[i] = "http://" + a
	}
	log.Printf("Firestorm RCON Commander %s on %s (data %s)", version, strings.Join(urls, ", "), dataDir)
	for _, w := range plainHTTPWarnings(listen) {
		log.Print(w)
	}
	// in a terminal window a person is reading: say what to do, and on a first start open the browser. Never
	// otherwise: the setup code must not reach a log, and a service has no browser.
	if isTerminal(os.Stdout) {
		in := startInfo{Version: version, Listen: listen, SetupOpen: au.SetupOpen(), ChosenCode: au.SetupChosen(), SetupCode: au.SetupCode(), LAN: opts.lan}
		if opts.lan {
			in.Phone = phoneURLs(listen)
		}
		if u := startBanner(os.Stdout, in); u != "" && !opts.noBrowser {
			openBrowser(u)
		}
	}
	err = serve(ctx, listeners, srv)
	if lost := lockLost.Load(); lost != nil && err == nil {
		err = *lost
	}
	return err
}

// listenAddresses is the -listen list of this run; with -lan it is chosen here.
func listenAddresses(listen string, lan bool) (string, error) {
	if !lan {
		return listen, nil
	}
	listenSet := os.Getenv("PANEL_LISTEN") != ""
	flag.Visit(func(f *flag.Flag) { listenSet = listenSet || f.Name == "listen" })
	if listenSet {
		return "", errors.New("-lan cannot be combined with -listen (or PANEL_LISTEN): -lan chooses the addresses itself")
	}
	return strings.Join(lanListen(lanAddrs(systemIfaces())), ","), nil
}

// retentionStop is how long after the end of its context the program waits for the clean-up: the batch under way and
// the audit entry, up to 10 s each on a database that hangs. The rest of a stop takes about as long and runs at the
// same time, so the 45 s of the deployment files stay enough.
const retentionStop = 20 * time.Second

// startRetention starts the clean-up of old identifiers. The function it returns waits, once ctx ended, until the
// clean-up has stopped and what it removed is in the audit log.
func startRetention(ctx context.Context, st *store.Store, hist *history.Recorder, al *audit.Log) (wait func()) {
	ended, late := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(ended)
		hist.RunRetention(ctx, 24*time.Hour, time.Now, func() int { return config.RetentionDays(st) }, func(rows, days int) {
			al.Add(audit.Entry{Actor: "retention job", Action: audit.IdentifiersPurged,
				Detail: fmt.Sprintf("%d history row(s) lost their identifiers (older than %d days)", rows, days)})
		})
	}()
	context.AfterFunc(ctx, func() { time.AfterFunc(retentionStop, func() { close(late) }) })
	return func() {
		select {
		case <-ended:
		case <-late:
			log.Printf("the database does not answer: the program stops without waiting for the identifier clean-up")
		}
	}
}

// parseListen splits -listen into host:port addresses: spaces are trimmed,
// an empty entry or a repeated address is an error.
func parseListen(s string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			return nil, fmt.Errorf("listen: %q has an empty address", s)
		}
		_, port, err := net.SplitHostPort(p)
		if err != nil {
			return nil, fmt.Errorf("listen: %q is not host:port: %w", p, err)
		}
		if _, err := strconv.ParseUint(port, 10, 16); err != nil {
			return nil, fmt.Errorf("listen: %q has no numeric port", p)
		}
		if seen[p] {
			return nil, fmt.Errorf("listen: %q is given twice", p)
		}
		seen[p] = true
		out = append(out, p)
	}
	return out, nil
}

// plainHTTPWarnings has one line for every non-loopback address: the commander
// itself speaks plain HTTP only.
func plainHTTPWarnings(addrs []string) []string {
	var out []string
	for _, a := range addrs {
		h, _, _ := net.SplitHostPort(a)
		if h == "localhost" {
			continue
		}
		if ip, err := netip.ParseAddr(h); err == nil && ip.IsLoopback() {
			continue
		}
		out = append(out, fmt.Sprintf("serving plain HTTP on %s: passwords cross the network unencrypted; put an HTTPS reverse proxy in front for anything beyond a trusted LAN", a))
	}
	return out
}

// listenAll binds every address; if one fails it closes the ones already open
// and returns an error naming that address.
func listenAll(addrs []string) ([]net.Listener, error) {
	var ls []net.Listener
	for _, a := range addrs {
		l, err := net.Listen("tcp", a) //nolint:noctx // answers at once
		if err != nil {
			closeAll(ls)
			return nil, fmt.Errorf("listen on %s: %w", a, err)
		}
		ls = append(ls, l)
	}
	return ls, nil
}

func closeAll(ls []net.Listener) {
	for _, l := range ls {
		_ = l.Close()
	}
}

// serve answers on every listener with the one server until ctx ends, then
// shuts it down and closes them all. The first listener to fail ends the others.
func serve(ctx context.Context, ls []net.Listener, srv *http.Server) error {
	errc := make(chan error, len(ls))
	for _, l := range ls {
		go func() { errc <- srv.Serve(l) }()
	}
	var first error
	select {
	case first = <-errc:
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil && !errors.Is(err, context.DeadlineExceeded) && first == nil {
		first = err
	}
	closeAll(ls)
	if errors.Is(first, http.ErrServerClosed) {
		first = nil
	}
	return first
}

// parseSeed reads "k=v,k=v" into a server definition. The password itself is
// never taken from the command line (it would show up in the process list):
// use passwordFile.
func parseSeed(s string) (fleet.Input, error) {
	in := fleet.Input{Runtime: "none"}
	for _, kv := range strings.Split(s, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(kv), "=")
		if !ok {
			return in, fmt.Errorf("bad item %q", kv)
		}
		var err error
		switch k {
		case "name":
			in.Name = v
		case "host":
			in.Host = v
		case "rconPort":
			in.RconPort, err = strconv.Atoi(v)
		case "gamePort":
			var n int
			if n, err = strconv.Atoi(v); err == nil {
				in.GamePort = &n
			}
		case "passwordFile":
			in.PasswordFile = v
		case "runtime":
			in.Runtime = v
		case "unit":
			in.Unit = v
		case "userUnit":
			in.UserUnit, err = strconv.ParseBool(v)
		case "autoUpdateWhenEmpty":
			in.AutoUpdateWhenEmpty, err = strconv.ParseBool(v)
		case "tags":
			in.Tags = strings.Split(v, ";")
		default:
			err = fmt.Errorf("unknown key %q", k)
		}
		if err != nil {
			return in, err
		}
	}
	return in, nil
}

// resetUserTwoFactor is the command line recovery for a user who lost the second factor (-reset-two-factor).
func resetUserTwoFactor(dataDir, dbURL, username string) error {
	st, err := openForRecovery(dataDir, dbURL)
	if err != nil {
		return err
	}
	defer closeRecovery(st)
	// a database without users is no install to repair: auth.New would make the first admin and write its password
	var users int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&users); err != nil {
		return err
	}
	if users == 0 {
		return fmt.Errorf("%s holds no users: this command repairs an install, it never makes one", dataDir)
	}
	au, _, err := auth.NewWithOptions(st, dataDir, auth.Options{Recovery: true})
	if err != nil {
		return err
	}
	u, ok, err := au.UserByNameErr(username)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("no user %q", username)
	}
	addAudit, done := commandLineAudit(st, au)
	defer done()
	if err := au.ResetTwoFactor(u.ID); err != nil {
		return err
	}
	addAudit(audit.TwoFactorReset, u.Username, "second factors removed; sessions and API tokens ended")
	fmt.Printf("second factor of %s removed, its sessions and API tokens ended\n", u.Username)
	return nil
}

// restoreAdminAccount is -restore-admin.
func restoreAdminAccount(dataDir, dbURL string, out io.Writer) error {
	st, err := openForRecovery(dataDir, dbURL)
	if err != nil {
		return err
	}
	defer closeRecovery(st)
	added, wasDisabled, err := auth.RestoreAdmin(st, time.Now())
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "account %s: Super admin binding %s, account %s\n", auth.AdminUsername,
		map[bool]string{true: "added", false: "was there already"}[added], map[bool]string{true: "enabled again", false: "was enabled"}[wasDisabled])
	if added || wasDisabled {
		// a running commander holds the bindings in memory and does not see this change
		fmt.Fprintln(out, "restart the commander (if it runs) so that it reads the restored binding")
	}
	return nil
}

// enableLocalLogin is -enable-local-login.
func enableLocalLogin(dataDir, dbURL string, out io.Writer) error {
	st, err := openForRecovery(dataDir, dbURL)
	if err != nil {
		return err
	}
	defer closeRecovery(st)
	if err := auth.EnableLocalLogin(st); err != nil {
		return err
	}
	fmt.Fprintln(out, "password login is on")
	return nil
}

// repairConfigState is -repair-config-state.
func repairConfigState(dataDir, dbURL string, out io.Writer) error {
	st, err := openForRecovery(dataDir, dbURL)
	if err != nil {
		return err
	}
	defer closeRecovery(st)
	was, err := config.RepairState(st)
	lg := audit.New(st)
	for key, value := range was {
		lg.Add(audit.Entry{Actor: auth.HostInviteBy, Action: audit.ConfigApply, Target: key, Detail: "could not be read: repaired on the command line"})
		fmt.Fprintf(out, "%s could not be read. What can be read of it is kept. It was: %q\n", key, value)
	}
	if n := lg.Flush(); n > 0 {
		fmt.Fprintf(os.Stderr, "warning: %d audit row(s) could not be written\n", n)
	}
	if err != nil {
		return err
	}
	if len(was) == 0 {
		fmt.Fprintln(out, "everything can be read: nothing was changed")
		return nil
	}
	fmt.Fprintln(out, "reload the file or restart the commander. A server or role name whose meaning was lost is then refused (name_unconfirmed) until you confirm it with -confirm-config-names")
	return nil
}

// confirmConfigNames is -confirm-config-names.
func confirmConfigNames(dataDir, dbURL string, names []string, out io.Writer) error {
	if len(names) == 0 {
		return errors.New(`-confirm-config-names needs the names, for example "role:Staff" "server:EU One"`)
	}
	st, err := openForRecovery(dataDir, dbURL)
	if err != nil {
		return err
	}
	defer closeRecovery(st)
	lines, err := config.ConfirmNames(st, names)
	if err != nil {
		return err
	}
	lg := audit.New(st)
	for _, l := range lines {
		lg.Add(audit.Entry{Actor: auth.HostInviteBy, Action: audit.ConfigApply, Target: "names", Detail: "confirmed on the command line: " + l})
		fmt.Fprintln(out, l)
	}
	if n := lg.Flush(); n > 0 {
		fmt.Fprintf(os.Stderr, "warning: %d audit row(s) could not be written\n", n)
	}
	fmt.Fprintln(out, "reload the file or restart the commander")
	return nil
}

// runCheckConfig is -check-config: it prints every problem as file:line:column and returns the exit status.
func runCheckConfig(path string, stdout, stderr io.Writer) int {
	data, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", path, err)
		return 2
	}
	f, ps := config.Parse(data)
	if len(ps) == 0 {
		ps = (&config.Engine{}).CheckSecrets(f, filepath.Dir(path))
	}
	for _, p := range ps {
		fmt.Fprintln(stderr, p.String(path))
		if p.Hint != "" {
			fmt.Fprintf(stderr, "    hint: %s\n", p.Hint)
		}
	}
	if len(ps) > 0 {
		fmt.Fprintf(stderr, "%s: %d problem(s)\n", path, len(ps))
		return 1
	}
	fmt.Fprintf(stdout, "%s: ok (the rules that need the database, such as users, ownership and lockout, are checked when the file is applied)\n", path)
	return 0
}
