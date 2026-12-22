// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package main

import (
	"bytes"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestChooseDataDir(t *testing.T) {
	cwd, exe := t.TempDir(), t.TempDir()
	// nothing there: next to the program
	if got, want := chooseDataDir(cwd, exe), filepath.Join(exe, "data"); got != want {
		t.Fatalf("empty: %s, want %s", got, want)
	}
	// the data folder of the program exists: still that one
	os.Mkdir(filepath.Join(exe, "data"), 0o700)
	if got, want := chooseDataDir(cwd, exe), filepath.Join(exe, "data"); got != want {
		t.Fatalf("existing: %s, want %s", got, want)
	}
	// ./data exists in the current folder: it wins, as before
	os.Mkdir(filepath.Join(cwd, "data"), 0o700)
	if got := chooseDataDir(cwd, exe); got != "./data" {
		t.Fatalf("cwd data: %s", got)
	}
	// the program's folder is unknown
	if got := chooseDataDir(t.TempDir(), ""); got != "./data" {
		t.Fatalf("no program dir: %s", got)
	}
	// "data" next to the program is a file
	exe2 := t.TempDir()
	os.WriteFile(filepath.Join(exe2, "data"), nil, 0o600)
	if got := chooseDataDir(t.TempDir(), exe2); got != "./data" {
		t.Fatalf("file named data: %s", got)
	}
}

func TestChooseDataDirReadOnlyProgramFolder(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes anywhere")
	}
	exe := t.TempDir()
	os.Chmod(exe, 0o500)
	t.Cleanup(func() { os.Chmod(exe, 0o700) })
	if got := chooseDataDir(t.TempDir(), exe); got != "./data" {
		t.Fatalf("read-only folder: %s", got)
	}
}

func ifc(name string, flags net.Flags, addrs ...string) netIface {
	i := netIface{Name: name, Flags: flags}
	for _, a := range addrs {
		i.Addrs = append(i.Addrs, netip.MustParseAddr(a))
	}
	return i
}

func TestLanAddrs(t *testing.T) {
	up := net.FlagUp | net.FlagBroadcast
	got := lanAddrs([]netIface{
		ifc("lo", net.FlagUp|net.FlagLoopback, "127.0.0.1", "::1"),
		ifc("enp3s0", up, "192.168.1.20", "fe80::1", "fd00::5", "2001:db8::1"), // IPv6 never
		ifc("wlan0", up, "10.0.0.7", "192.168.1.20"),                           // repeat once
		ifc("docker0", up, "172.17.0.1"),
		ifc("br-1a2b3c", up, "172.18.0.1"),
		ifc("veth12", up, "172.19.0.1"),
		ifc("virbr0", up, "192.168.122.1"),
		ifc("tailscale0", up, "100.100.1.1"),
		ifc("wg0", up|net.FlagPointToPoint, "10.8.0.2"),
		ifc("tun0", up|net.FlagPointToPoint, "10.9.0.2"),
		ifc("vEthernet (WSL)", up, "172.28.0.1"),
		ifc("Ethernet", up, "172.16.5.9", "172.32.0.1", "169.254.3.4", "100.64.0.9", "8.8.8.8"), // 172.32 is public, CGNAT is not RFC 1918
		ifc("eth9", 0, "192.168.50.5"),                                                          // down
		ifc("VirtualBox Host-Only Network", up, "192.168.56.1"),
		ifc("Wi-Fi", up, "::ffff:192.168.0.4"),
	})
	want := []netip.Addr{netip.MustParseAddr("10.0.0.7"), netip.MustParseAddr("172.16.5.9"), netip.MustParseAddr("192.168.0.4"), netip.MustParseAddr("192.168.1.20")}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if len(lanAddrs(nil)) != 0 {
		t.Fatal("no interfaces, no addresses")
	}
}

func TestLanListen(t *testing.T) {
	got := lanListen([]netip.Addr{netip.MustParseAddr("192.168.1.20")})
	if !reflect.DeepEqual(got, []string{"127.0.0.1:8790", "192.168.1.20:8790"}) {
		t.Fatal(got)
	}
	if p := phoneURLs(got); !reflect.DeepEqual(p, []string{"http://192.168.1.20:8790"}) {
		t.Fatal(p)
	}
}

func TestBrowseURL(t *testing.T) {
	for in, want := range map[string]string{
		"127.0.0.1:8790":                  "http://127.0.0.1:8790",
		"192.168.1.5:8780,127.0.0.1:8781": "http://127.0.0.1:8781",
		"192.168.1.5:8780":                "http://192.168.1.5:8780",
		"0.0.0.0:8780":                    "http://127.0.0.1:8780",
		"[::]:8780":                       "http://127.0.0.1:8780",
		"[::1]:8780":                      "http://[::1]:8780",
		"localhost:8780":                  "http://localhost:8780",
	} {
		if got := browseURL(strings.Split(in, ",")); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}

func TestStartBanner(t *testing.T) {
	var b bytes.Buffer
	open := startBanner(&b, startInfo{Version: "1.0.0", Listen: []string{"127.0.0.1:8790"}, SetupOpen: true, SetupCode: "ABCDE-FGHJK-MNPQR-STUVW"})
	if open != "http://127.0.0.1:8790/setup#code=ABCDE-FGHJK-MNPQR-STUVW" {
		t.Fatal(open)
	}
	for _, w := range []string{"First start", "http://127.0.0.1:8790", "ABCDE-FGHJK-MNPQR-STUVW", "Leave this window open. Closing it stops the commander."} {
		if !strings.Contains(b.String(), w) {
			t.Errorf("banner lacks %q:\n%s", w, b.String())
		}
	}
	// a code the operator chose is never shown and never in the address
	b.Reset()
	open = startBanner(&b, startInfo{Version: "1.0.0", Listen: []string{"127.0.0.1:8790"}, SetupOpen: true, ChosenCode: true})
	if open != "http://127.0.0.1:8790/setup" || strings.Contains(open, "code=") || !strings.Contains(b.String(), "PANEL_SETUP_CODE") {
		t.Fatalf("%q\n%s", open, b.String())
	}
	// later starts open nothing
	b.Reset()
	if open = startBanner(&b, startInfo{Version: "1.0.0", Listen: []string{"127.0.0.1:8790"}}); open != "" || strings.Contains(b.String(), "First start") {
		t.Fatalf("%q\n%s", open, b.String())
	}
	// -lan
	b.Reset()
	startBanner(&b, startInfo{Version: "1.0.0", Listen: []string{"127.0.0.1:8790", "192.168.1.20:8790"}, LAN: true, Phone: []string{"http://192.168.1.20:8790"}})
	if !strings.Contains(b.String(), "http://192.168.1.20:8790") || !strings.Contains(b.String(), "not encrypted") {
		t.Fatal(b.String())
	}
	b.Reset()
	startBanner(&b, startInfo{Version: "1.0.0", Listen: []string{"127.0.0.1:8790"}, LAN: true})
	if !strings.Contains(b.String(), "No home network address") {
		t.Fatal(b.String())
	}
}

func TestChosenSetupCodeSources(t *testing.T) {
	t.Setenv("PANEL_SETUP_CODE", "  env-code-env-code-1 ")
	if c, err := readChosenSetupCode(""); err != nil || c != "env-code-env-code-1" {
		t.Fatalf("%q %v", c, err)
	}
	if os.Getenv("PANEL_SETUP_CODE") != "" {
		t.Fatal("the variable stays in the environment of the commands the commander starts")
	}
	f := filepath.Join(t.TempDir(), "code")
	os.WriteFile(f, []byte("file-code-file-code-1\n"), 0o600)
	if c, err := readChosenSetupCode(f); err != nil || c != "file-code-file-code-1" {
		t.Fatalf("%q %v", c, err)
	}
	t.Setenv("PANEL_SETUP_CODE", "env-code-env-code-1")
	if _, err := readChosenSetupCode(f); err == nil {
		t.Fatal("both sources accepted")
	}
	os.WriteFile(f, []byte(" \n"), 0o600)
	if _, err := readChosenSetupCode(f); err == nil || strings.Contains(err.Error(), "env-code") {
		t.Fatal(err)
	}
	if _, err := readChosenSetupCode(filepath.Join(t.TempDir(), "none")); err == nil {
		t.Fatal("missing file accepted")
	}
}

func TestAddressInUseSentence(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	_, err = listenAll([]string{l.Addr().String()})
	if err == nil || !isAddrInUse(err) {
		t.Fatalf("not recognised: %v", err)
	}
	msg := plainStartError(err)
	_, port, _ := net.SplitHostPort(l.Addr().String())
	if !strings.Contains(msg, "already in use") || !strings.Contains(msg, "already running") || !strings.Contains(msg, port) {
		t.Fatal(msg)
	}
	if !strings.Contains(msg, "its own data folder") { // another port alone would meet the lock of the data folder
		t.Fatal(msg)
	}
}

func TestPipesAndNullAreNoTerminal(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	if isTerminal(w) || isTerminal(r) || isTerminal(null) {
		t.Fatal("a pipe or the null device counted as a terminal")
	}
}

// The setup code is not an argument of the command that opens the browser (the process list shows it): a 0600 file
// forwards to the address, and goes away; when no file can be made the page opens without the code.
func TestForwardTargetKeepsTheCodeOutOfTheCommand(t *testing.T) {
	const addr = "http://127.0.0.1:8790/setup#code=ABCDE-FGHJK-MNPQR-STUVW"
	dir := t.TempDir()
	open, remove := forwardTarget(addr, []string{filepath.Join(dir, "missing"), dir})
	if strings.Contains(open, "ABCDE") || !strings.HasPrefix(open, "file://") {
		t.Fatalf("the command would get %q", open)
	}
	files, _ := filepath.Glob(filepath.Join(dir, forwardFilePrefix+"*.html"))
	if len(files) != 1 {
		t.Fatalf("files: %v", files)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(files[0]); fi.Mode().Perm() != 0o600 {
			t.Errorf("mode %v", fi.Mode())
		}
	}
	if b, _ := os.ReadFile(files[0]); !strings.Contains(string(b), addr) {
		t.Errorf("the file does not forward to the address:\n%s", b)
	}
	remove()
	if _, err := os.Stat(files[0]); err == nil {
		t.Error("the file stays after remove")
	}
	// no folder takes a file: the page without the code
	if open, _ := forwardTarget(addr, []string{filepath.Join(dir, "missing")}); open != "http://127.0.0.1:8790/setup" {
		t.Errorf("fallback %q", open)
	}
	// an address without a code is opened as it is
	if open, _ := forwardTarget("http://127.0.0.1:8790/setup", []string{dir}); open != "http://127.0.0.1:8790/setup" {
		t.Errorf("plain %q", open)
	}
	// the file removes itself
	old := forwardFileLife
	forwardFileLife = 50 * time.Millisecond
	defer func() { forwardFileLife = old }()
	forwardTarget(addr, []string{dir})
	time.Sleep(300 * time.Millisecond)
	if files, _ := filepath.Glob(filepath.Join(dir, forwardFilePrefix+"*.html")); len(files) != 0 {
		t.Errorf("left behind: %v", files)
	}
}
