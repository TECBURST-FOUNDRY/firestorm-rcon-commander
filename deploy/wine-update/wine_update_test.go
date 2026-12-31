// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

//go:build linux

// Package wineupdate tests the update command for a game server under Wine (docs/wine-update.md) with a fake
// installation, a fake patcher and a fake systemd. Nothing leaves the test's folder and nothing needs a network.
package wineupdate

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

const (
	script  = "firestorm-wine-update"
	starter = "run-firestorm-wine-update"
	version = "UDKGame/Config/DefaultRenegadeX.ini"
	mapIni  = "UDKGame/Config/CQ-Rift.ini"
	oldMap  = "UDKGame/CookedPC/Old.upk"
)

// The test program is also the fake game: a process that has a file of the installation loaded.
func TestMain(m *testing.M) {
	if os.Getenv("FAKE_GAME") != "" {
		time.Sleep(time.Minute)
		return
	}
	os.Exit(m.Run())
}

// patcher does what tapatcher does to a folder: new files of the game, its list with checksums, no patch folder left.
// The file "behaviour" beside it says what goes wrong.
const patcher = `#!/usr/bin/env python3
import hashlib, json, os, shutil, sys
here = os.path.dirname(os.path.abspath(__file__))
read = lambda n: open(os.path.join(here, n)).read().strip()
with open(os.path.join(here, "calls"), "a") as f: f.write(" ".join(sys.argv[1:]) + "\n")
assert sys.argv[1:3] == ["update", "firestorm"] and sys.argv[4] == "-U"
root, how, build = sys.argv[3], read("behaviour"), read("build")
os.makedirs(os.path.join(root, "patch"), exist_ok=True)
if how == "fail": sys.exit("Patcher process failed: no network")
if how == "wrong build": build = "7"
files = {"` + version + `": "[RenX_Game.Rx_Game]\nGameVersionNumber=%s\n" % build, "` + mapIni + `": "map %s\n" % build, "Binaries/Win64/UDK.exe": "exe " + build}
entries = {}
for name, text in files.items():
    with open(os.path.join(root, name), "w") as f: f.write(text)
    entries[name] = {"last_change": "", "last_checksum": hashlib.sha256(text.encode()).hexdigest().upper()}
if os.path.exists(os.path.join(root, "` + oldMap + `")): os.unlink(os.path.join(root, "` + oldMap + `"))
if how != "patches left": shutil.rmtree(os.path.join(root, "patch"))
if how == "no list": sys.exit(0)   # tapatcher ends with 0 after an interruption, too
with open(os.path.join(root, "ta-manifest.json"), "w") as f: json.dump({"Product": "firestorm", "Entries": entries}, f)
`

// systemctl answers from the files "active" and "load"; "start" runs what the unit would run.
const systemctl = `#!/usr/bin/env bash
here=$(dirname "$0")
[[ $1 == --user ]] || exit 9
case $2 in
start)
  [[ $4 == firestorm-wine-update.service ]] || exit 9
  "$here/unit"; code=$?
  echo $code >"$here/status"
  [[ $code -eq 0 ]] ;;
show)
  case $4 in
  ActiveState) cat "$here/active" ;;
  LoadState) cat "$here/load" ;;
  ExecMainCode) cat "$here/maincode" ;;
  ExecMainStatus) cat "$here/status" ;;
  Result) echo timeout ;;
  esac ;;
esac
`

type env struct {
	t                               *testing.T
	home, bin, tools, game, scripts string
	path                            string // PATH without the stubs
}

func write(t *testing.T, path, text string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	// a program started by another test at this moment would inherit the open file: "text file busy" when this one runs
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
}

// python is the interpreter itself: a python3 of asdf or pyenv is a wrapper that does not work with another HOME.
var python = sync.OnceValues(func() (string, error) {
	out, err := exec.Command("python3", "-c", "import sys; print(sys.executable)").Output()
	return strings.TrimSpace(string(out)), err
})

func setup(t *testing.T) *env {
	t.Helper()
	t.Parallel()
	py, err := python()
	if err != nil {
		t.Fatal("python3: ", err)
	}
	if os.Geteuid() == 0 {
		t.Skip("the script refuses to run as root")
	}
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, home: home, bin: filepath.Join(home, "stubs"), tools: filepath.Join(home, "my tools"),
		game: filepath.Join(home, "wine prefix", "drive_c", "fire storm"), scripts: filepath.Join(home, "scripts")}
	for _, name := range []string{script, starter} {
		b, err := os.ReadFile(name) // read here, so that the test cache sees a changed script
		if err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(e.scripts, name), string(b), 0o755)
	}
	e.path = filepath.Join(home, "real") + ":" + os.Getenv("PATH")
	write(t, filepath.Join(home, "real/python3"), "#!/bin/sh\nexec '"+py+"' \"$@\"\n", 0o755)
	e.stub("systemctl", systemctl)
	e.stub("journalctl", "#!/bin/sh\necho 'from the journal'\n")
	e.stub("loginctl", "#!/bin/sh\necho yes\n")
	e.stub("active", "inactive\n")
	e.stub("load", "loaded\n")
	e.stub("maincode", "1\n")
	e.stub("status", "0\n")

	write(t, filepath.Join(e.tools, "tapatcher"), patcher, 0o755)
	e.patcher("ok", "200")
	e.newest("200")
	sum := func(s string) string { return fmt.Sprintf("%X", sha256.Sum256([]byte(s))) }
	files := map[string]string{version: "[RenX_Game.Rx_Game]\r\nGameVersion=\"x\"\r\nGameVersionNumber=100\r\n", mapIni: "map 100\n",
		"Binaries/Win64/UDK.exe": "exe 100", oldMap: "old map"}
	entries := map[string]any{}
	for name, text := range files {
		e.write(name, text)
		entries[name] = map[string]string{"last_checksum": sum(text)}
	}
	list, _ := json.Marshal(map[string]any{"Product": "firestorm", "Entries": entries})
	e.write("ta-manifest.json", string(list))
	e.write("UDKGame/Config/UDKGame.ini", "mine 1")
	e.write("UDKGame/Config/UDKWeb.ini", "goes away")
	e.write("UDKGame/Logs/Launch.log", "log 1")
	e.write("UDKGame/CookedPC/Own Map.upk", "own map")
	e.config("")
	return e
}

func (e *env) stub(name, text string) { write(e.t, filepath.Join(e.bin, name), text, 0o755) }
func (e *env) write(name, text string) {
	write(e.t, filepath.Join(e.game, name), text, 0o644)
}
func (e *env) patcher(behaviour, build string) {
	write(e.t, filepath.Join(e.tools, "behaviour"), behaviour, 0o644)
	write(e.t, filepath.Join(e.tools, "build"), build, 0o644)
}
func (e *env) newest(build string) {
	release := filepath.Join(e.home, "release.json")
	write(e.t, release, `{"launcher":{"version_number":999},"game":{"version_number":`+build+`}}`, 0o644)
	write(e.t, filepath.Join(e.home, "products.json"),
		`{"games":[{"tag":"other","legacy_data_path":"file:///nowhere"},{"tag":"firestorm","legacy_data_path":"file://`+release+`"}]}`, 0o644)
}
func (e *env) config(more string) {
	write(e.t, filepath.Join(e.home, ".config/firestorm-wine-update.conf"), fmt.Sprintf(`GAME_DIR=%q
GAME_UNIT=firestorm-server
PATCHER=%q
PRODUCTS_URL="file://%s/products.json"
SPARE_GB=0
LOCK_WAIT=1
LEAVE_BEHIND=('Engine/Shaders/WorkingDirectory/*')
%s
`, e.game, filepath.Join(e.tools, "tapatcher"), e.home, more), 0o644)
}

// run starts a script with a HOME and a PATH of the test and returns its exit code (-1: killed) and output.
func (e *env) run(name string, args ...string) (int, string) {
	e.t.Helper()
	cmd := exec.Command(filepath.Join(e.scripts, name), args...)
	cmd.Env = []string{"HOME=" + e.home, "PATH=" + e.bin + ":" + e.path, "LC_ALL=C", "REAL_PATH=" + e.path, "GAME=" + e.game}
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		e.t.Fatal(err)
	}
	return cmd.ProcessState.ExitCode(), string(out)
}

func (e *env) want(code int, text string, args ...string) string {
	e.t.Helper()
	got, out := e.run(script, args...)
	if got != code || !strings.Contains(out, text) {
		e.t.Fatalf("%v: exit code %d, want %d with %q:\n%s", args, got, code, text, out)
	}
	return out
}

func (e *env) calls() int {
	b, _ := os.ReadFile(filepath.Join(e.tools, "calls"))
	return strings.Count(string(b), "\n")
}

// has checks a file below a folder; "" means that it must not exist.
func (e *env) has(root, name, want string) {
	e.t.Helper()
	b, err := os.ReadFile(filepath.Join(root, name))
	if want == "" && !os.IsNotExist(err) || want != "" && !strings.Contains(string(b), want) {
		e.t.Fatalf("%s in %s: %q %v, want %q", name, filepath.Base(root), b, err, want)
	}
}

// updated checks the end of a successful update: new in place, old kept, nothing half done beside them.
func (e *env) updated() {
	e.t.Helper()
	e.has(e.game, version, "GameVersionNumber=200")
	e.has(e.game+".previous", version, "GameVersionNumber=100")
	left, _ := os.ReadDir(e.game + ".update")
	for _, f := range left {
		if f.Name() != "lock" && f.Name() != ".firestorm-wine-update" {
			e.t.Errorf("left behind: %s", f.Name())
		}
	}
}

func TestUpdateInOneGo(t *testing.T) {
	e := setup(t)
	e.want(0, "newest 200", "check")
	if _, err := os.Stat(e.game + ".update"); !os.IsNotExist(err) {
		t.Fatal("check changed something")
	}
	e.want(0, "updated from build 100 to 200", "apply")
	e.updated()
	e.has(e.game, "UDKGame/Config/UDKGame.ini", "mine 1")
	e.has(e.game, "UDKGame/CookedPC/Own Map.upk", "own map")
	e.has(e.game, oldMap, "") // the update removed it
	e.want(0, "nothing to do", "apply")

	// the next update replaces the previous version
	e.newest("300")
	e.patcher("ok", "300")
	e.want(0, "updated from build 200 to 300", "apply")
	e.has(e.game, version, "=300")
	e.has(e.game+".previous", version, "=200")
}

// The real server answers Python's own name with 403.
func TestVersionLookupNamesItself(t *testing.T) {
	e := setup(t)
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.UserAgent(), "Python") {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		fmt.Fprintf(w, `{"games":[{"tag":"firestorm","legacy_data_path":%q}],"game":{"version_number":200}}`, srv.URL)
	}))
	defer srv.Close()
	e.config("PRODUCTS_URL=" + srv.URL)
	e.want(0, "newest 200", "check")
}

func TestPreparedCopyIsUsedAndDataCarriedOver(t *testing.T) {
	e := setup(t)
	e.config("KEEP_MINE=('UDKGame/Config/CQ-*.ini')")
	e.stub("active", "active\n") // the game is up while it is prepared
	e.write("UDKGame/Config/CQ-Rift.ini", "my map settings")
	e.want(0, "CQ-Rift.ini", "prepare")
	e.has(e.game, version, "=100")
	e.want(0, "is prepared", "prepare")

	e.write("UDKGame/Config/UDKGame.ini", "mine 2, longer")
	e.write("UDKGame/Logs/Launch.log", "log 2, longer")
	e.write("UDKGame/Logs/Match One.txt", "a match")
	e.write("UDKGame/Stats/a b/x.gamestats", "stats")
	e.write("UDKGame/CookedPC/Second Map.upk", "added since")
	e.write("Engine/Shaders/WorkingDirectory/x.txt", "junk")
	e.write("Binaries/Win64/UDK.exe", "changed by hand")
	if err := os.Remove(filepath.Join(e.game, "UDKGame/Config/UDKWeb.ini")); err != nil {
		t.Fatal(err)
	}
	e.stub("active", "inactive\n")
	out := e.want(0, "updated from build 100 to 200", "apply")
	if e.calls() != 1 {
		t.Fatalf("the patcher ran %d times", e.calls())
	}
	if !strings.Contains(out, "yours is in the previous version: 'Binaries/Win64/UDK.exe'") {
		t.Fatalf("a changed file of the game is not named:\n%s", out)
	}
	e.updated()
	for name, want := range map[string]string{"UDKGame/Config/UDKGame.ini": "mine 2", "UDKGame/Logs/Launch.log": "log 2",
		"UDKGame/Logs/Match One.txt": "a match", "UDKGame/Stats/a b/x.gamestats": "stats", "UDKGame/CookedPC/Second Map.upk": "added since",
		mapIni: "my map settings", "Binaries/Win64/UDK.exe": "exe 200", "Engine/Shaders/WorkingDirectory/x.txt": "",
		"UDKGame/Config/UDKWeb.ini": "", oldMap: ""} {
		e.has(e.game, name, want)
	}
	e.has(e.game+".previous", "Binaries/Win64/UDK.exe", "changed by hand")
}

func TestOutdatedCopyIsPreparedAgain(t *testing.T) {
	t.Run("a newer version came out", func(t *testing.T) {
		e := setup(t)
		e.patcher("ok", "150")
		e.newest("150")
		e.want(0, "build 150 is prepared", "prepare")
		e.patcher("ok", "200")
		e.newest("200")
		e.want(0, "going on with the copy that is there", "apply")
		e.updated()
	})
	t.Run("another installation is in place", func(t *testing.T) {
		e := setup(t)
		e.want(0, "is prepared", "prepare")
		if out, err := exec.Command("sh", "-c", `cp -a "$0" "$0.x" && rm -r "$0" && mv "$0.x" "$0"`, e.game).CombinedOutput(); err != nil {
			t.Fatal(string(out))
		}
		e.write("UDKGame/Config/UDKGame.ini", "of the other one")
		e.want(0, "copying build 100", "apply")
		e.updated()
		e.has(e.game, "UDKGame/Config/UDKGame.ini", "of the other one")
	})
}

func TestFailuresLeaveTheInstallation(t *testing.T) {
	for _, c := range []struct {
		name, behaviour, config, text string
		code                          int
	}{
		{"patcher fails", "fail", "", "the patcher failed", 7},
		{"patcher left its patches", "patches left", "", "did not finish", 8},
		{"patcher wrote no list", "no list", "", "did not finish", 8},
		{"wrong build", "wrong build", "", "is build 7, not 200", 8},
		{"no space", "ok", "SPARE_GB=99999999", "not enough space", 5},
		{"no version", "ok", "PRODUCTS_URL=file:///nowhere", "cannot read the newest version", 6},
		{"wrong checksum of the patcher", "ok", "PATCHER_SHA256=00", "checksum", 2},
		{"wrong product", "ok", "PRODUCT=tsserver", "the installation is 'firestorm'", 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := setup(t)
			e.patcher(c.behaviour, "200")
			e.config(c.config)
			e.want(c.code, c.text, "apply")
			e.has(e.game, version, "=100")
			e.has(e.game, "Binaries/Win64/UDK.exe", "exe 100")
			e.has(e.game+".previous", version, "")
			// and the next run copes with what is there
			e.patcher("ok", "200")
			e.config("")
			e.want(0, "updated from build 100 to 200", "apply")
			e.updated()
		})
	}
}

// mv and python3 with a kill of the script (their parent) right after the rename that matters.
const (
	noExchange = "#!/usr/bin/env bash\nfor a; do [[ $a != exchange ]] || exit 1; done\nPATH=$REAL_PATH exec python3 \"$@\"\n"
	killMv     = "#!/usr/bin/env bash\nPATH=$REAL_PATH mv \"$@\" || exit\n[[ ${*: -2} != %s ]] || kill -9 $PPID\n"
	killSwap   = "#!/usr/bin/env bash\nPATH=$REAL_PATH python3 \"$@\"; code=$?\nfor a; do [[ $a != exchange || $code != 0 ]] || kill -9 $PPID; done\nexit $code\n"
)

func TestInterruptedSwap(t *testing.T) {
	for _, c := range []struct {
		name, python, mv string
		after            string // the build in place after recover
	}{
		{"between the two renames", noExchange, fmt.Sprintf(killMv, `"$GAME $GAME.previous"`), "=100"},
		{"after the second rename", noExchange, fmt.Sprintf(killMv, `"$GAME.update/new $GAME"`), "=200"},
		{"after the exchange", killSwap, "", "=200"},
		{"before the swap, the older version is aside", "", fmt.Sprintf(killMv, `"$GAME.previous $GAME.update/older"`), "=100"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := setup(t)
			write(t, filepath.Join(e.game+".previous", version), "GameVersionNumber=50\n", 0o644)
			write(t, filepath.Join(e.game+".previous", "Binaries/Win64/UDK.exe"), "exe 50", 0o644)
			if c.python != "" {
				e.stub("python3", c.python)
			}
			if c.mv != "" {
				e.stub("mv", c.mv)
			}
			code, out := e.run(script, "apply")
			if code == 0 && c.python == killSwap {
				t.Skip("this file system cannot exchange two folders")
			}
			if code != -1 {
				t.Fatalf("not interrupted: %d\n%s", code, out)
			}
			if c.name == "between the two renames" {
				e.has(e.game, version, "") // the case is what it says
			}
			os.Remove(filepath.Join(e.bin, "mv"))
			os.Remove(filepath.Join(e.bin, "python3"))
			e.want(0, "", "recover")
			e.has(e.game, version, c.after)
			if c.after == "=100" {
				e.has(e.game+".previous", version, "=50")
			}
			e.want(0, "", "apply")
			e.updated()
			e.has(e.game, "UDKGame/Config/UDKGame.ini", "mine 1")
		})
	}
	t.Run("without an exchange nothing is lost", func(t *testing.T) {
		e := setup(t)
		e.stub("python3", noExchange)
		e.want(0, "updated from build 100 to 200", "apply")
		e.updated()
	})
}

func TestRefusesWhileTheGameRuns(t *testing.T) {
	e := setup(t)
	e.want(0, "is prepared", "prepare")
	e.stub("load", "not-found\n")
	e.want(2, "does not know the unit", "apply")
	e.stub("load", "loaded\n")

	// the unit is down, but a process still has a file of the installation loaded
	self, err := os.ReadFile("/proc/self/exe")
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(e.game, "Binaries/Win64/game")
	write(t, exe, string(self), 0o755)
	e.shortWait()
	game := exec.Command(exe)
	game.Env = []string{"FAKE_GAME=1"}
	if err := game.Start(); err != nil {
		t.Fatal(err)
	}
	e.want(3, fmt.Sprintf("process %d still uses", game.Process.Pid), "apply")
	game.Process.Kill()
	game.Wait()

	e.stub("active", "active\n")
	e.want(3, "firestorm-server is active", "apply")
	e.has(e.game, version, "=100")
}

// shortWait takes the pauses out of the wait for the end of the game.
func (e *env) shortWait() { e.stub("sleep", "#!/bin/sh\n") }

func TestOneRunAtATime(t *testing.T) {
	e := setup(t)
	e.want(0, "is prepared", "prepare")
	hold := exec.Command("flock", e.game+".update/lock", "sh", "-c", "echo held; read x")
	in, _ := hold.StdinPipe()
	out, _ := hold.StdoutPipe()
	if err := hold.Start(); err != nil {
		t.Fatal(err)
	}
	out.Read(make([]byte, 5))
	e.want(4, "busy", "prepare")
	e.want(4, "busy for 1 seconds", "apply")
	in.Close()
	hold.Wait()
	e.want(0, "updated", "apply")
}

func TestRefusedPaths(t *testing.T) {
	e := setup(t)
	other := filepath.Join(e.home, "documents")
	write(t, filepath.Join(other, "letter.txt"), "keep me", 0o644)
	for dir, text := range map[string]string{"": "full path", "/": "must be the folder of the game", "games": "full path",
		e.home: "must be the folder of the game", filepath.Dir(e.home): "must be the folder of the game", e.home + "/x/..": "must be the folder of the game",
		other: "is not a Firestorm installation", e.home + "/missing": "is not a Firestorm installation"} {
		e.config(fmt.Sprintf("GAME_DIR=%q", dir))
		for _, mode := range []string{"check", "prepare", "apply"} {
			e.want(2, text, mode)
		}
	}
	e.config("")

	// folders that are not from this script are never touched
	write(t, e.game+".update/letter.txt", "keep me", 0o644)
	e.want(2, "is not from this script", "apply")
	e.has(e.game+".update", "letter.txt", "keep me")
	os.RemoveAll(e.game + ".update")
	write(t, e.game+".previous/letter.txt", "keep me", 0o644)
	e.want(2, "move it away", "apply")
	e.has(e.game+".previous", "letter.txt", "keep me")
	os.RemoveAll(e.game + ".previous")

	if err := os.Symlink(other, filepath.Join(e.game, "UDKGame/Movies")); err != nil {
		t.Fatal(err)
	}
	e.want(2, "is a link to a folder", "apply")
	e.has(e.game, version, "=100")
}

func TestStarterReturnsTheResult(t *testing.T) {
	e := setup(t)
	e.stub("unit", "#!/bin/sh\nexec \"$HOME/scripts/"+script+"\" apply\n")
	e.patcher("fail", "200")
	if code, out := e.run(starter); code != 7 || !strings.Contains(out, "from the journal") {
		t.Fatalf("%d\n%s", code, out)
	}
	if code, _ := e.run(starter, "other.service"); code != 2 {
		t.Fatalf("arguments are taken: %d", code)
	}
	e.stub("maincode", "2\n") // killed
	if code, out := e.run(starter); code != 11 || !strings.Contains(out, "timeout") {
		t.Fatalf("%d\n%s", code, out)
	}
	e.stub("load", "not-found\n")
	if code, _ := e.run(starter); code != 10 {
		t.Fatalf("unknown unit: %d", code)
	}
	e.stub("load", "loaded\n")
	e.patcher("ok", "200")
	if code, out := e.run(starter); code != 0 {
		t.Fatalf("%d\n%s", code, out)
	}
	e.updated()
}

func TestShellFiles(t *testing.T) {
	files := []string{script, starter, script + ".conf"}
	for _, f := range files {
		if out, err := exec.Command("bash", "-n", f).CombinedOutput(); err != nil {
			t.Errorf("%s: %s", f, out)
		}
	}
	if _, err := exec.LookPath("shellcheck"); err != nil {
		t.Skip("shellcheck is not installed")
	}
	if out, err := exec.Command("shellcheck", "-s", "bash", "-e", "SC2034", files[0], files[1], files[2]).CombinedOutput(); err != nil {
		t.Errorf("%s", out)
	}
}
