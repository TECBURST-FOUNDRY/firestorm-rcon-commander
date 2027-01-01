// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package main

// The easy start (docs/getting-started.md): a data folder next to the program, a window that says what to do on a
// first start, the browser opened on the setup page, -lan for the phone, and a setup code the operator chooses.

import (
	"bufio"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// defaultListen is the address of a start without -listen, PANEL_LISTEN and -lan.
const defaultListen = "127.0.0.1:8790"

// chooseDataDir is the data folder of a start without -data and PANEL_DATA: ./data when it exists already (the way
// the program always worked), else the folder "data" next to the program when the program's folder can be written
// to, else ./data. exeDir is "" when the program's own folder is not known.
func chooseDataDir(cwd, exeDir string) string {
	const fallback = "./data"
	if fi, err := os.Stat(filepath.Join(cwd, "data")); err == nil && fi.IsDir() {
		return fallback
	}
	if exeDir == "" {
		return fallback
	}
	data := filepath.Join(exeDir, "data")
	probe := exeDir
	if fi, err := os.Stat(data); err == nil {
		if !fi.IsDir() {
			return fallback
		}
		probe = data
	}
	if !writableDir(probe) {
		return fallback
	}
	return data
}

// writableDir tries to make a file in dir.
func writableDir(dir string) bool {
	f, err := os.CreateTemp(dir, ".write-test-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

// programDir is the folder of the running program with links resolved, "" if unknown.
func programDir() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	return filepath.Dir(exe)
}

// defaultDataDir is chooseDataDir for this process.
func defaultDataDir() string {
	cwd, err := os.Getwd()
	if err != nil {
		return "./data"
	}
	return chooseDataDir(cwd, programDir())
}

// netIface is what the choice of -lan addresses needs to know of a network interface.
type netIface struct {
	Name  string
	Flags net.Flags
	Addrs []netip.Addr
}

// virtualNames are parts of the names of interfaces that belong to containers, virtual machines, VPNs and tunnels:
// the phone is not on them.
var virtualNames = []string{"docker", "veth", "br-", "virbr", "vboxnet", "vmnet", "vethernet", "hyper-v", "wsl", "tun", "tap", "wg", "tailscale", "zt", "zerotier", "utun", "ppp", "vpn", "virtualbox", "vmware", "podman", "cni", "flannel", "cali", "lxc", "lxd"}

func virtualName(name string) bool {
	n := strings.ToLower(name)
	for _, v := range virtualNames {
		if strings.HasPrefix(n, v) || (len(v) > 3 && strings.Contains(n, v)) {
			return true
		}
	}
	return false
}

// lanAddrs picks the private IPv4 addresses (RFC 1918: 10/8, 172.16/12, 192.168/16) of interfaces that are up and
// look real: not loopback, not point-to-point (a VPN), not named like a container or VPN adapter. Sorted, no repeats.
func lanAddrs(ifaces []netIface) []netip.Addr {
	seen := map[netip.Addr]bool{}
	var out []netip.Addr
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 || ifc.Flags&net.FlagPointToPoint != 0 || virtualName(ifc.Name) {
			continue
		}
		for _, a := range ifc.Addrs {
			a = a.Unmap()
			if !a.Is4() || !a.IsPrivate() || seen[a] { // IsPrivate on IPv4 is exactly RFC 1918
				continue
			}
			seen[a] = true
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Less(out[j]) })
	return out
}

// systemIfaces reads the interfaces of this computer.
func systemIfaces() []netIface {
	var out []netIface
	ifs, err := net.Interfaces()
	if err != nil {
		return nil
	}
	for _, ifc := range ifs {
		as, err := ifc.Addrs()
		if err != nil {
			continue
		}
		ni := netIface{Name: ifc.Name, Flags: ifc.Flags}
		for _, a := range as {
			if p, err := netip.ParsePrefix(a.String()); err == nil {
				ni.Addrs = append(ni.Addrs, p.Addr())
			}
		}
		out = append(out, ni)
	}
	return out
}

// lanListen is what -lan listens on: loopback and every private address, on the port of the default address.
func lanListen(lan []netip.Addr) []string {
	_, port, _ := net.SplitHostPort(defaultListen)
	out := []string{defaultListen}
	for _, a := range lan {
		out = append(out, net.JoinHostPort(a.String(), port))
	}
	return out
}

// browseURL is the address a person on this computer opens: the first loopback address, else the first one, with an
// unspecified host read as this computer.
func browseURL(listen []string) string {
	pick := ""
	for _, a := range listen {
		h, _, _ := net.SplitHostPort(a)
		if ip, err := netip.ParseAddr(h); h == "localhost" || (err == nil && ip.IsLoopback()) {
			pick = a
			break
		}
	}
	if pick == "" && len(listen) > 0 {
		pick = listen[0]
	}
	h, p, err := net.SplitHostPort(pick)
	if err != nil {
		return "http://" + pick
	}
	if ip, err := netip.ParseAddr(h); h == "" || (err == nil && ip.IsUnspecified()) {
		h = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(h, p)
}

// startInfo is what the window of a start tells.
type startInfo struct {
	Version string
	Listen  []string
	// SetupOpen: no account yet. SetupCode is the generated code ("" when the operator chose one, ChosenCode).
	SetupOpen, ChosenCode bool
	SetupCode             string
	// LAN: started with -lan; Phone are the addresses for the phone ("" entries never occur).
	LAN   bool
	Phone []string
}

// startBanner writes the text a person reads in the commander's window and returns the address to open in the
// browser on a first start ("" otherwise). Only called when standard output is a terminal: the code appears here
// and never in a log.
func startBanner(w io.Writer, in startInfo) (open string) {
	base := browseURL(in.Listen)
	fmt.Fprintf(w, "\nFirestorm RCON Commander %s is running.\n\n", in.Version)
	switch {
	case in.SetupOpen && in.SetupCode != "":
		open = base + "/setup#code=" + in.SetupCode
		fmt.Fprintf(w, "First start. Your browser opens the setup page. If it does not, open this address in your browser:\n\n    %s\n\n", base)
		fmt.Fprintf(w, "The page asks for this setup code once:\n\n    %s\n\n", in.SetupCode)
	case in.SetupOpen:
		open = base + "/setup"
		fmt.Fprintf(w, "First start. Your browser opens the setup page. If it does not, open this address in your browser:\n\n    %s\n\n", base)
		fmt.Fprintf(w, "The page asks for the setup code you set yourself (PANEL_SETUP_CODE or -setup-code-file).\n\n")
	default:
		fmt.Fprintf(w, "Open this address in your browser:\n\n    %s\n\n", base)
	}
	if in.LAN {
		if len(in.Phone) == 0 {
			fmt.Fprintf(w, "No home network address was found on this computer, so a phone cannot reach it yet. Connect it to your router and start again.\n\n")
		} else {
			fmt.Fprintf(w, "On a phone or another computer in the same home network, open:\n\n")
			for _, p := range in.Phone {
				fmt.Fprintf(w, "    %s\n", p)
			}
			fmt.Fprintf(w, "\nAnyone in your home network who knows this address can try to log in, and the connection is not encrypted (plain HTTP). Use it only on a network you trust, and never open this port to the internet.\n\n")
		}
	}
	fmt.Fprintf(w, "Leave this window open. Closing it stops the commander.\n\n")
	return open
}

// phoneURLs are the addresses of the -lan listeners other than loopback, as the phone types them.
func phoneURLs(listen []string) []string {
	var out []string
	for _, a := range listen {
		h, p, _ := net.SplitHostPort(a)
		if ip, err := netip.ParseAddr(h); err == nil && !ip.IsLoopback() && !ip.IsUnspecified() {
			out = append(out, "http://"+net.JoinHostPort(h, p))
		}
	}
	return out
}

// setupCodeMark is where the setup code starts in the address startBanner returns (a fragment: it never reaches the
// server).
const setupCodeMark = "#code="

// forwardFileLife is how long the forwarding file of openBrowser lives; the browser reads it within seconds.
var forwardFileLife = time.Minute

// forwardFilePrefix names the forwarding files, so a leftover of a start that was killed can be found.
const forwardFilePrefix = "firestorm-rcon-commander-setup-"

// forwardDirs are the folders a forwarding file may go to, best first. Browsers installed as snap or flatpak cannot
// read /tmp (a private one) or hidden folders; they can read the Downloads folder (flatpak) or the visible folders of
// the home folder (snap), so that comes first on Linux. The temporary folder is for the browsers that read anything.
func forwardDirs() []string {
	var out []string
	if runtime.GOOS == "linux" {
		home, _ := os.UserHomeDir()
		if d := xdgDownloadDir(home); d != "" {
			out = append(out, d)
		}
		if home != "" {
			out = append(out, filepath.Join(home, "Downloads"))
		}
	}
	return append(out, os.TempDir())
}

// xdgDownloadDir reads XDG_DOWNLOAD_DIR of ~/.config/user-dirs.dirs ("" when it is not set there).
func xdgDownloadDir(home string) string {
	if home == "" {
		return ""
	}
	conf := os.Getenv("XDG_CONFIG_HOME")
	if conf == "" {
		conf = filepath.Join(home, ".config")
	}
	b, err := os.ReadFile(filepath.Join(conf, "user-dirs.dirs"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "XDG_DOWNLOAD_DIR="); ok {
			v = strings.Trim(v, `"`)
			if v = strings.ReplaceAll(v, "$HOME", home); filepath.IsAbs(v) && v != home {
				return v
			}
		}
	}
	return ""
}

// forwardTarget keeps the setup code out of the process list. An address with the code goes into a local file (mode
// 600, in the first of dirs that takes it) that forwards to it, and the browser is asked for the file instead; the
// file is removed after forwardFileLife, and remove ends it earlier. When no file can be made, or the address has no
// code, the address without the code is returned (the page asks for the code, which the window shows as well).
func forwardTarget(target string, dirs []string) (open string, remove func()) {
	base, _, ok := strings.Cut(target, setupCodeMark)
	if !ok {
		return target, func() {}
	}
	for _, d := range dirs {
		if fi, err := os.Stat(d); err != nil || !fi.IsDir() {
			continue
		}
		matches, _ := filepath.Glob(filepath.Join(d, forwardFilePrefix+"*.html"))
		for _, m := range matches { // a start that was killed leaves its file behind
			if fi, err := os.Stat(m); err == nil && time.Since(fi.ModTime()) > forwardFileLife {
				_ = os.Remove(m)
			}
		}
		f, err := os.CreateTemp(d, forwardFilePrefix+"*.html") // mode 600
		if err != nil {
			continue
		}
		_, err = fmt.Fprintf(f, `<!doctype html><meta charset="utf-8"><meta http-equiv="refresh" content="0;url=%s"><title>Firestorm RCON Commander</title><p>Opening the setup page. If nothing happens, <a href="%s">continue here</a>.`,
			html.EscapeString(target), html.EscapeString(target))
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		name := f.Name()
		if err != nil {
			_ = os.Remove(name)
			continue
		}
		u := url.URL{Scheme: "file", Path: filepath.ToSlash(name)}
		if !strings.HasPrefix(u.Path, "/") { // C:/... on Windows
			u.Path = "/" + u.Path
		}
		t := time.AfterFunc(forwardFileLife, func() { _ = os.Remove(name) })
		return u.String(), func() { t.Stop(); _ = os.Remove(name) }
	}
	return base, func() {}
}

// openBrowser asks the system to open the address in the default browser. It reports whether the request was started,
// not whether a browser appeared. An address with the setup code is never an argument of the command (the process
// list shows it to every user of the computer): see forwardTarget.
func openBrowser(target string) bool {
	target, remove := forwardTarget(target, forwardDirs())
	ok := startBrowser(target)
	if !ok {
		remove()
	}
	return ok
}

func startBrowser(url string) bool {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url) //nolint:gosec,noctx // G204: our own address or file; the browser outlives the start
	case "darwin":
		cmd = exec.Command("open", url) //nolint:gosec,noctx // G204: our own address or file; the browser outlives the start
	default:
		if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
			return false // no desktop (a server, ssh): xdg-open would start a text browser in this window
		}
		cmd = exec.Command("xdg-open", url) //nolint:gosec,noctx // G204: our own address or file; the browser outlives the start
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil
	if err := cmd.Start(); err != nil {
		return false
	}
	go func() { _ = cmd.Wait() }()
	return true
}

// readChosenSetupCode is the code the operator chose: the file of -setup-code-file, else PANEL_SETUP_CODE ("" =
// none). Both is an error. It is taken out of the environment so that commands the commander starts do not inherit
// it. The value is never put into an error.
func readChosenSetupCode(file string) (string, error) {
	fromEnv := strings.TrimSpace(os.Getenv("PANEL_SETUP_CODE"))
	if fromEnv != "" && file != "" {
		return "", errors.New("PANEL_SETUP_CODE and -setup-code-file are both set: use one of them")
	}
	_ = os.Unsetenv("PANEL_SETUP_CODE")
	if file == "" {
		return fromEnv, nil
	}
	b, err := os.ReadFile(file)
	if err != nil {
		var pe *os.PathError
		if errors.As(err, &pe) {
			err = pe.Err
		}
		return "", fmt.Errorf("setup-code-file %s: %w", file, err)
	}
	c := strings.TrimSpace(string(b))
	if c == "" {
		return "", fmt.Errorf("setup-code-file %s is empty", file)
	}
	return c, nil
}

// isAddrInUse reports a port that another program has.
func isAddrInUse(err error) bool {
	var en syscall.Errno
	if errors.As(err, &en) {
		return en == syscall.EADDRINUSE || (runtime.GOOS == "windows" && en == 10048) // WSAEADDRINUSE
	}
	return false
}

// plainStartError turns the errors a first-time user can meet into a sentence they can act on; others pass through.
func plainStartError(err error) string {
	var oe *net.OpError
	if isAddrInUse(err) && errors.As(err, &oe) && oe.Addr != nil {
		_, port, _ := net.SplitHostPort(oe.Addr.String())
		return fmt.Sprintf("Port %s is already in use. Is the commander already running (in another window, or started with Windows)? Close it first. A second commander needs its own port and its own data folder: -listen 127.0.0.1:%s -data <another folder>.", port, otherPort(port))
	}
	return err.Error()
}

func otherPort(p string) string {
	if n, err := strconv.Atoi(p); err == nil && n < 65535 {
		return strconv.Itoa(n + 1)
	}
	return "8791"
}

// die prints the error as a plain sentence and ends the program with status 1. A window that Windows opened for a
// double-click would vanish with the sentence in it, so it waits for Enter first.
func die(err error) {
	fmt.Fprintln(os.Stderr, plainStartError(err))
	if ownConsole() {
		fmt.Fprintln(os.Stderr, "\nPress Enter to close this window.")
		_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
	}
	os.Exit(1)
}
