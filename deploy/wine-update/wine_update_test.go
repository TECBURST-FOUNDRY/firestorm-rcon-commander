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
	"slices"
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
	marker  = "THIS-FOLDER-BELONGS-TO-firestorm-wine-update.txt"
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
assert os.environ["LC_ALL"] == "C"
assert sys.argv[1] == "update" and sys.argv[4] == "-U"
root, how, build = sys.argv[3], read("behaviour"), read("build")
os.makedirs(os.path.join(root, "patch"), exist_ok=True)
if how == "fail": sys.exit("Patcher process failed: no network")
if how == "killed": os.kill(os.getppid(), 9); sys.exit(1)
listed = os.path.join(root, "ta-manifest.json")
if os.path.exists(listed) and json.load(open(listed))["Product"] != sys.argv[2]: sys.exit("manifest contains wrong product")
if how == "wrong build": build = "7"
files = {"` + version + `": "[RenX_Game.Rx_Game]\nGameVersionNumber=%s\n" % build, "` + mapIni + `": "map %s\n" % build, "Binaries/Win64/UDK.exe": "exe " + build}
entries = {}
for name, text in files.items():
    with open(os.path.join(root, "patch", "x"), "w") as f: f.write(text)
    os.replace(os.path.join(root, "patch", "x"), os.path.join(root, name))
    entries[name] = {"last_change": "", "last_checksum": hashlib.sha256(text.encode()).hexdigest().upper()}
if os.path.exists(os.path.join(root, "` + oldMap + `")): os.unlink(os.path.join(root, "` + oldMap + `"))
turned = os.path.join(root, "UDKGame/CookedPC/Turned.upk")
if how == "file to folder" and os.path.isfile(turned):
    os.unlink(turned); os.mkdir(turned); open(os.path.join(turned, "part"), "w").close()
if how != "patches left": shutil.rmtree(os.path.join(root, "patch"))
if how == "no list": sys.exit(0)   # tapatcher ends with 0 after an interruption, too
with open(os.path.join(root, "ta-manifest.json"), "w") as f: json.dump({"Product": "other" if how == "wrong product" else sys.argv[2], "Entries": entries}, f)
`

// systemctl answers from the files "active" and "load"; "start" runs what the unit would run.
const systemctl = `#!/usr/bin/env bash
here=$(dirname "$0")
[[ $1 == --user ]] || exit 9
case $2 in
start)
  [[ $4 == firestorm-wine-update@home.service ]] || exit 9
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
	own                             string // the folder of the script
	runs                            int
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
	home = filepath.Join(home, "my home")
	e := &env{t: t, home: home, bin: filepath.Join(home, "stubs"), tools: filepath.Join(home, "my tools"),
		game: filepath.Join(home, "wine prefix", "drive_c", "fire storm"), scripts: filepath.Join(home, "scripts")}
	e.own = e.game + ".wine-update"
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
	url := "file://" + strings.ReplaceAll(release, " ", "%20")
	write(e.t, release, `{"launcher":{"version_number":999},"game":{"version_number":`+build+`}}`, 0o644)
	write(e.t, filepath.Join(e.home, "products.json"),
		`{"games":[{"tag":"other","legacy_data_path":"file:///nowhere"},{"tag":"firestorm","legacy_data_path":"`+url+`"},{"tag":"tsserver","legacy_data_path":"`+url+`"}]}`, 0o644)
}

// config writes the settings; a line of more replaces the setting of the same name.
func (e *env) config(more string) {
	text := ""
	for _, line := range []string{"GAME_DIR=" + e.game, "GAME_UNIT=firestorm-server", "PATCHER=~/my tools/tapatcher",
		"PRODUCTS_URL=file://" + strings.ReplaceAll(e.home, " ", "%20") + "/products.json", "SPARE_GB=0", "LOCK_WAIT=1"} {
		if key, _, _ := strings.Cut(line, "="); !strings.Contains("\n"+more, "\n"+key+"=") {
			text += line + "\n"
		}
	}
	write(e.t, filepath.Join(e.home, ".config/firestorm-wine-update/home.conf"),
		"# settings\n\n"+text+"LEAVE_BEHIND=Engine/Shaders/WorkingDirectory/*\n"+more, 0o644)
}

// run starts a script with a HOME and a PATH of the test and returns its exit code (-1: killed) and output.
func (e *env) run(name string, args ...string) (int, string) {
	e.t.Helper()
	return e.finish(exec.Command(filepath.Join(e.scripts, name), slices.Insert(slices.Clone(args), min(1, len(args)), "home")...))
}

func (e *env) finish(cmd *exec.Cmd) (int, string) {
	e.t.Helper()
	locale := "de_DE.UTF-8" // every second run has another one, as a terminal and a service do
	if e.runs++; e.runs%2 == 0 {
		locale = "C"
	}
	cmd.Env = []string{"HOME=" + e.home, "PATH=" + e.bin + ":" + e.path, "LC_ALL=" + locale, "REAL_PATH=" + e.path, "GAME=" + e.game}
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
	e.has(e.own+"/previous", version, "GameVersionNumber=100")
	left, _ := os.ReadDir(e.own)
	for _, f := range left {
		if !strings.Contains(" "+marker+" previous newer lock ", " "+f.Name()+" ") {
			e.t.Errorf("left behind: %s", f.Name())
		}
	}
}

func TestUpdateInOneGo(t *testing.T) {
	e := setup(t)
	e.want(0, "newest 200", "check")
	if _, err := os.Stat(e.own); !os.IsNotExist(err) {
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
	e.has(e.own+"/previous", version, "=200")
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
	e.config("SPARE_GB=08\nLOCK_WAIT=08\nKEEP_MINE=--\nKEEP_MINE=UDKGame/Config/CQ-*.ini\nKEEP_MINE=UDKGame/no such file")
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
	if !strings.Contains(out, "so the update decides; yours is in the previous version: 'Binaries/Win64/UDK.exe'") {
		t.Fatalf("a changed file of the game is not named:\n%s", out)
	}
	e.updated()
	for name, want := range map[string]string{"UDKGame/Config/UDKGame.ini": "mine 2", "UDKGame/Logs/Launch.log": "log 2",
		"UDKGame/Logs/Match One.txt": "a match", "UDKGame/Stats/a b/x.gamestats": "stats", "UDKGame/CookedPC/Second Map.upk": "added since",
		mapIni: "my map settings", "Binaries/Win64/UDK.exe": "exe 200", "Engine/Shaders/WorkingDirectory/x.txt": "",
		"UDKGame/Config/UDKWeb.ini": "", oldMap: ""} {
		e.has(e.game, name, want)
	}
	e.has(e.own+"/previous", "Binaries/Win64/UDK.exe", "changed by hand")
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
		e.want(0, "updated", "apply")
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
		{"wrong build", "wrong build", "", "it is build 7", 8},
		{"patched to another product", "wrong product", "", "not firestorm build 200", 8},
		{"no space", "ok", "SPARE_GB=99999999", "not enough space", 5},
		{"no version", "ok", "PRODUCTS_URL=file:///nowhere", "cannot read the newest version", 6},
		{"wrong checksum of the patcher", "ok", "PATCHER_SHA256=" + strings.Repeat("0", 64), "checksum", 2},
		{"wrong product", "ok", "PRODUCT=tsserver", "the installation is 'firestorm'", 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := setup(t)
			e.patcher(c.behaviour, "200")
			e.config(c.config)
			e.want(c.code, c.text, "apply")
			e.has(e.game, version, "=100")
			e.has(e.game, "Binaries/Win64/UDK.exe", "exe 100")
			e.has(e.own+"/previous", version, "")
			// and the next run copes with what is there
			e.patcher("ok", "200")
			e.config("")
			e.want(0, "updated from build 100 to 200", "apply")
			e.updated()
		})
	}
}

// A python3 that cannot exchange folders and kills the script (its parent) right after a rename to the folder KILL.
const (
	noExchange = "#!/usr/bin/env bash\n[[ ${3:-} != exchange ]] || exit 1\n"
	killAfter  = "KILL=%s\nPATH=$REAL_PATH python3 \"$@\"; code=$?\n[[ $code != 0 || ${3:-} != @(rename|exchange) || $5 != \"$KILL\" ]] || kill -9 $PPID\nexit $code\n"
)

func TestInterruptedSwap(t *testing.T) {
	for _, c := range []struct {
		name, python, folder string
		after                string // the build in place after recover
	}{
		{"between the two renames", noExchange, `"$GAME.wine-update/previous"`, "=200"},
		{"after the second rename", noExchange, `"$GAME"`, "=200"},
		{"after the exchange", "#!/usr/bin/env bash\n", `"$GAME"`, "=200"},
		{"before the swap, the older version is aside", "#!/usr/bin/env bash\n", `"$GAME.wine-update/older"`, "=100"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := setup(t)
			e.write(version, "GameVersionNumber=50\n")
			e.patcher("ok", "100")
			e.newest("100")
			e.want(0, "updated from build 50 to 100", "apply")
			e.patcher("ok", "200")
			e.newest("200")
			e.stub("python3", c.python+fmt.Sprintf(killAfter, c.folder))
			code, out := e.run(script, "apply")
			if code == 0 && c.name == "after the exchange" {
				t.Skip("this file system cannot exchange two folders")
			}
			if code != -1 {
				t.Fatalf("not interrupted: %d\n%s", code, out)
			}
			if c.name == "between the two renames" {
				e.has(e.game, version, "") // the case is what it says
			}
			os.Remove(filepath.Join(e.bin, "python3"))
			e.want(0, "", "recover")
			e.has(e.game, version, c.after)
			if c.after == "=100" {
				e.has(e.own+"/previous", version, "=50")
			}
			e.want(0, "", "apply")
			e.updated()
			e.has(e.game, "UDKGame/Config/UDKGame.ini", "mine 1")
		})
	}
	t.Run("without an exchange nothing is lost", func(t *testing.T) {
		e := setup(t)
		e.stub("python3", noExchange+"PATH=$REAL_PATH exec python3 \"$@\"\n")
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
	hold := exec.Command("flock", e.own+"/lock", "sh", "-c", "echo held; read x")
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
		other: "is not a Firestorm installation", e.home + "/missing": "there is no installation"} {
		e.config("GAME_DIR=" + dir)
		for _, mode := range []string{"check", "prepare", "apply"} {
			e.want(2, text, mode)
		}
	}
	e.config("")

	if err := os.Symlink(other, filepath.Join(e.game, "UDKGame/Movies")); err != nil {
		t.Fatal(err)
	}
	e.want(2, "is a link to a folder", "apply")
	e.has(e.game, version, "=100")
}

// What lies beside the game is nobody's business but its owner's, whatever its name is.
func TestFoldersOfOthersAreLeftAlone(t *testing.T) {
	e := setup(t)
	beside := []string{".previous", ".older", ".newer", ".update", ".new"}
	for _, ext := range beside {
		write(t, e.game+ext+"/letter.txt", "keep me", 0o644)
	}
	for i, build := range []string{"200", "300", "400"} {
		e.newest(build)
		e.patcher("ok", build)
		e.want(0, "updated", "apply")
		if i == 1 {
			e.want(0, "went back", "rollback")
		}
	}
	for _, ext := range beside {
		e.has(e.game+ext, "letter.txt", "keep me")
	}

	if err := os.Remove(filepath.Join(e.own, marker)); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"check", "prepare", "apply", "rollback", "recover"} {
		e.want(2, "is not from this script", mode)
	}
	e.has(e.own+"/previous", version, "=200")
}

func TestTwoNamesNeedTwoFolders(t *testing.T) {
	e := setup(t)
	other := filepath.Join(e.home, ".config/firestorm-wine-update/other.conf")
	for dir, code := range map[string]int{e.game: 2, e.game + "/UDKGame": 2, "~/wine prefix/drive_c": 2, e.own + "/previous": 2, e.game + " 2": 0} {
		write(t, other, "GAME_DIR="+dir+"\n", 0o644)
		if got, out := e.run(script, "check"); got != code {
			t.Errorf("%s: %d\n%s", dir, got, out)
		}
	}
}

// A real mount in a namespace of its own where that is allowed, else a mountinfo that says so.
func TestMountPointsAreRefused(t *testing.T) {
	for _, below := range []string{"", ".wine-update/previous"} {
		t.Run("game"+below, func(t *testing.T) {
			e := setup(t)
			e.want(0, "updated", "apply")
			e.newest("300")
			e.patcher("ok", "300")
			data, point := filepath.Join(e.home, "match data"), filepath.Join(e.game+below, "UDKGame/my \\ stats")
			write(t, filepath.Join(data, "letter.txt"), "keep me", 0o644)
			if err := os.MkdirAll(point, 0o755); err != nil {
				t.Fatal(err)
			}
			inside := func(script string, args ...string) *exec.Cmd {
				return exec.Command("unshare", append([]string{"-rm", "bash", "-c", `mount --bind "$1" "$2" || exit 99; shift 2
exec unshare -U --map-user=1000 --map-group=1000 "$@"`, "-", data, point, script}, args...)...)
			}
			real := inside("true").Run() == nil
			if !real {
				t.Log("no mount namespace here: with a mountinfo of the test")
				fake := filepath.Join(e.home, "mountinfo")
				write(t, fake, "36 35 0:1 / "+strings.NewReplacer(`\`, `\134`, " ", `\040`).Replace(point)+" rw - ext4 /dev/x rw\n", 0o644)
				b, _ := os.ReadFile(script)
				write(t, filepath.Join(e.scripts, script), strings.Replace(string(b), "</proc/self/mountinfo", `<"$HOME/mountinfo"`, 1), 0o755)
			}
			for _, mode := range []string{"check", "prepare", "apply"} {
				cmd := exec.Command(filepath.Join(e.scripts, script), mode, "home")
				if real {
					cmd = inside(filepath.Join(e.scripts, script), mode, "home")
				}
				if code, out := e.finish(cmd); code != 2 || !strings.Contains(out, point+" is a mount point") {
					t.Fatalf("%s: %d\n%s", mode, code, out)
				}
			}
			e.has(data, "letter.txt", "keep me")
			e.has(e.game, version, "=200")
		})
	}
}

func TestUpdateFolderOnAnotherFileSystem(t *testing.T) {
	e := setup(t)
	e.want(0, "is prepared", "prepare")
	e.stub("stat", "#!/usr/bin/env bash\nif [[ $2 == %d && $4 == *.wine-update ]]; then echo 9; else PATH=$REAL_PATH exec stat \"$@\"; fi\n")
	e.want(2, "is on another file system", "apply")
	e.has(e.game, version, "=100")

	// and a rename across file systems fails instead of copying
	shm, err := os.MkdirTemp("/dev/shm", "wine-update")
	if err != nil {
		t.Skip("no second file system")
	}
	defer os.RemoveAll(shm)
	b, _ := os.ReadFile(script)
	from, to := strings.Index(string(b), "\npy() {"), strings.Index(string(b), "\n# ---- checks")
	write(t, filepath.Join(e.home, "from/x"), "x", 0o644)
	cmd := exec.Command("bash", "-c", string(b)[from:to]+"\npy rename \"$1\" \"$2\"", "-", filepath.Join(e.home, "from"), filepath.Join(shm, "to"))
	if same, _ := exec.Command("stat", "-c", "%d", shm, e.home).Output(); len(strings.Fields(string(same))) == 2 && strings.Fields(string(same))[0] == strings.Fields(string(same))[1] {
		t.Skip("no second file system")
	}
	if code, out := e.finish(cmd); code == 0 {
		t.Fatalf("copied across file systems: %s", out)
	}
	e.has(filepath.Join(e.home, "from"), "x", "x")
}

// A folder that becomes a link after the copy, or a link that becomes a folder: nothing is written through it.
func TestFolderAndLinkChangePlaces(t *testing.T) {
	for _, linkFirst := range []bool{true, false} {
		t.Run(fmt.Sprint("link first ", linkFirst), func(t *testing.T) {
			e := setup(t)
			logs, outside := filepath.Join(e.game, "UDKGame/Logs"), filepath.Join(e.home, "outside")
			write(t, filepath.Join(outside, "Launch.log"), "outside", 0o644)
			link := func() {
				if err := errors.Join(os.RemoveAll(logs), os.Symlink(outside, logs)); err != nil {
					t.Fatal(err)
				}
			}
			if linkFirst {
				link()
			}
			e.want(0, "is prepared", "prepare")
			want := "outside"
			if linkFirst {
				if err := os.Remove(logs); err != nil {
					t.Fatal(err)
				}
				e.write("UDKGame/Logs/Launch.log", "a folder again")
				want = "a folder again"
			} else {
				link()
			}
			e.want(0, "copying build 100", "apply")
			e.updated()
			e.has(e.game, "UDKGame/Logs/Launch.log", want)
			e.has(outside, "Launch.log", "outside")
		})
	}
}

func TestRollback(t *testing.T) {
	e := setup(t)
	e.want(2, "no previous version", "rollback")
	e.has(e.game, version, "=100")
	e.want(0, "updated", "apply")
	e.write("UDKGame/Logs/Launch.log", "written since the update")
	e.shortWait()
	e.stub("active", "active\n")
	e.want(3, "stop it first", "rollback")
	e.stub("active", "inactive\n")
	e.want(0, "went back from build 200 to 100", "rollback")
	e.has(e.game, version, "=100")
	e.has(e.own+"/newer", "UDKGame/Logs/Launch.log", "written since the update")

	// the build it took out does not come back by itself
	e.want(0, "taken out by a rollback", "prepare")
	e.want(2, "taken out by a rollback", "apply")
	e.has(e.game, version, "=100")
	e.want(0, "updated from build 100 to 200", "apply", "--again")
	e.has(e.own+"/newer", "UDKGame/Logs/Launch.log", "written since the update")
	e.want(2, "from an earlier rollback", "rollback")
	if err := os.RemoveAll(e.own + "/newer"); err != nil {
		t.Fatal(err)
	}
	e.want(0, "went back", "rollback")
	e.newest("300")
	e.patcher("ok", "300")
	e.want(0, "updated from build 100 to 300", "apply") // a newer one does
}

// Cut off between its renames, finished by recover; then the user moves folders around.
func TestInterruptedRollback(t *testing.T) {
	for folder, after := range map[string]string{`"$GAME.wine-update/newer"`: "", `"$GAME"`: "=100"} {
		t.Run(folder, func(t *testing.T) {
			e := setup(t)
			e.want(0, "updated", "apply")
			e.stub("python3", "#!/usr/bin/env bash\n"+fmt.Sprintf(killAfter, folder))
			if code, out := e.run(script, "rollback"); code != -1 {
				t.Fatalf("%d\n%s", code, out)
			}
			e.has(e.game, version, after)
			os.Remove(filepath.Join(e.bin, "python3"))
			e.want(2, "firestorm-wine-update recover home'", "check")
			e.want(0, "build 100 is in place", "recover")
			e.has(e.game, version, "=100")
			e.has(e.own+"/newer", version, "=200")
			e.want(2, "taken out by a rollback", "apply")

			// the user's copies, under every name that once meant something
			e.write("letter.txt", "keep me")
			for _, to := range []string{e.game + ".previous", e.game + ".x"} {
				if out, err := exec.Command("cp", "-a", "-T", "--", e.game, to).CombinedOutput(); err != nil {
					t.Fatal(string(out))
				}
			}
			if err := errors.Join(os.Rename(e.game, e.game+".y"), os.Rename(e.game+".x", e.game)); err != nil {
				t.Fatal(err)
			}
			for _, build := range []string{"300", "400"} {
				e.newest(build)
				e.patcher("ok", build)
				e.want(0, "updated", "apply")
			}
			for _, dir := range []string{e.game, e.game + ".previous", e.game + ".y"} {
				e.has(dir, "letter.txt", "keep me")
			}
			e.has(e.own+"/newer", version, "=200")
		})
	}
}

// The new version is damaged before recover can look at it: the old one is still kept as the previous version.
func TestInterruptedSwapAndDamagedGame(t *testing.T) {
	e := setup(t)
	e.stub("python3", "#!/usr/bin/env bash\n"+fmt.Sprintf(killAfter, `"$GAME"`))
	if code, out := e.run(script, "apply"); code != -1 {
		t.Fatalf("%d\n%s", code, out)
	}
	os.Remove(filepath.Join(e.bin, "python3"))
	if err := os.Remove(filepath.Join(e.game, version)); err != nil {
		t.Fatal(err)
	}
	e.want(2, "is not a Firestorm installation", "recover")
	e.has(e.own+"/previous", version, "=100")
	e.want(0, "to 100", "rollback")
	e.has(e.game, version, "=100")
}

// Without the file "swap" nothing is under way, whatever lies in the folder.
func TestMissingGameIsNotGuessed(t *testing.T) {
	e := setup(t)
	e.want(0, "updated", "apply")
	write(t, e.own+"/newer/letter.txt", "of an old rollback", 0o644)
	if err := os.Rename(e.game, e.game+".moved"); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"check", "recover", "prepare", "apply"} {
		if out := e.want(2, "there is no installation at", mode); !strings.Contains(out, "previous is build 100") {
			t.Fatalf("%s does not say what is there:\n%s", mode, out)
		}
		e.has(e.game, version, "")
	}
	if err := os.RemoveAll(e.own + "/newer"); err != nil {
		t.Fatal(err)
	}
	e.want(0, "the build taken out is unknown", "rollback")
	e.has(e.game, version, "=100")
}

func TestRollbackOfADamagedGame(t *testing.T) {
	e := setup(t)
	e.want(0, "updated", "apply")
	if err := os.Remove(filepath.Join(e.game, version)); err != nil {
		t.Fatal(err)
	}
	e.want(0, "went back from build unknown to 100", "rollback")
	e.has(e.game, version, "=100")
	e.has(e.own+"/newer", "Binaries/Win64/UDK.exe", "exe 200")
}

// A game file that is a link to a file, and a file that the update turns into a folder: one patch, one update.
func TestKindsChangedByTheUpdate(t *testing.T) {
	e := setup(t)
	outside := filepath.Join(e.home, "outside.exe")
	write(t, outside, "outside", 0o644)
	exe := filepath.Join(e.game, "Binaries/Win64/UDK.exe")
	if err := errors.Join(os.Remove(exe), os.Symlink(outside, exe)); err != nil {
		t.Fatal(err)
	}
	e.write("UDKGame/CookedPC/Turned.upk", "a file")
	e.patcher("file to folder", "200")
	e.config("KEEP_MINE=UDKGame/CookedPC/Turned.upk")
	e.want(0, "is prepared", "prepare")
	e.write("UDKGame/CookedPC/Turned.upk", "a file, changed since")
	out := e.want(0, "updated", "apply")
	if e.calls() != 1 || !strings.Contains(out, "something else in its place") {
		t.Fatalf("%d calls\n%s", e.calls(), out)
	}
	if _, err := os.Stat(filepath.Join(e.game, "UDKGame/CookedPC/Turned.upk/part")); err != nil {
		t.Fatal(err)
	}
	e.has(e.game, "Binaries/Win64/UDK.exe", "exe 200")
	e.has(filepath.Dir(outside), "outside.exe", "outside")
}

func TestOldVersionThatCannotBeDeleted(t *testing.T) {
	update := func(e *env, builds ...string) {
		for _, build := range builds {
			e.newest(build)
			e.patcher("ok", build)
			e.want(0, "updated", "apply")
		}
	}
	t.Run("a folder without the right to write", func(t *testing.T) {
		e := setup(t)
		e.write("UDKGame/locked/x", "x")
		if err := os.Chmod(filepath.Join(e.game, "UDKGame/locked"), 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { exec.Command("chmod", "-R", "u+rwX", e.home).Run() })
		update(e, "200", "300", "400")
		if left, _ := filepath.Glob(e.game + ".wine-update/undeletable.*"); len(left) > 0 {
			t.Fatal(left)
		}
	})
	t.Run("not at all", func(t *testing.T) {
		e := setup(t)
		e.stub("rm", "#!/usr/bin/env bash\n[[ ${*: -1} != */older ]] || exit 1\nPATH=$REAL_PATH exec rm \"$@\"\n")
		update(e, "200")
		e.newest("300")
		e.patcher("ok", "300")
		e.want(0, "warning: ", "apply")
		update(e, "400")
		e.has(e.own+"/previous", version, "=300")
	})
}

func TestSettingsAreReadStrictly(t *testing.T) {
	e := setup(t)
	file := filepath.Join(e.home, ".config/firestorm-wine-update/home.conf")
	good, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	last := strings.Count(string(good), "\n") + 1
	for line, text := range map[string]string{"PATCHER_SHA256 = 00": "not KEY=value", "PATCHER_SHA256= 00": "without quotes", "PRODUCT=\"firestorm\"": "without quotes",
		"PATCHER_SHA=00": "no setting PATCHER_SHA", "SPARE_GB=1": "set twice", "KEEP_MINE=a # mine": "a remark", "KEEP_MINE=('a')\necho hello": "not KEY=value", "touch \"$HOME/ran\"": "not KEY=value", "PRODUCT=x\r": "Windows line ends"} {
		write(t, file, string(good)+line, 0o644)
		out := e.want(2, text, "check")
		if n := fmt.Sprintf("line %d", last+strings.Count(line, "\n")); !strings.Contains(out, n+":") {
			t.Errorf("%q: %q does not name %s", line, out, n)
		}
	}
	for line, text := range map[string]string{"PATCHER_SHA256=00": "64 hexadecimal", "GAME_UNIT_USER=maybe": "yes or no", "SPARE_GB=ten": "whole numbers"} {
		e.config(line)
		e.want(2, text, "check")
	}
	if _, err := os.Stat(filepath.Join(e.home, "ran")); err == nil {
		t.Error("the settings file is run")
	}
	// the example is valid but for the paths of its reader
	b, err := os.ReadFile("firestorm-wine-update.conf")
	if err != nil {
		t.Fatal(err)
	}
	write(t, file, string(b), 0o644)
	e.want(2, "AppData/Local is not there", "check")
	if code, out := e.finish(exec.Command(filepath.Join(e.scripts, script), "check", "../home")); code != 2 || !strings.Contains(out, "NAME may hold") {
		t.Errorf("%d %s", code, out)
	}
}

func TestSaysWhichSettingsAreReplaced(t *testing.T) {
	e := setup(t)
	e.write(mapIni, "changed by hand")
	// twice in the list, as after a Windows launcher and the patcher on Linux: the entry with slashes counts
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte("changed by hand")))
	list := func(slash, backslash string) string {
		return fmt.Sprintf(`{"Product":"firestorm","Entries":{"UDKGame/Config/CQ-Rift.ini":{"last_checksum":%q},"UDKGame\\Config\\CQ-Rift.ini":{"last_checksum":%q}}}`, slash, backslash)
	}
	e.write("ta-manifest.json", list("00", sum))
	e.want(0, mapIni, "check")
	e.write("ta-manifest.json", list(sum, "00"))
	if out := e.want(0, "newest 200", "check"); strings.Contains(out, mapIni) {
		t.Fatalf("the old entry counts:\n%s", out)
	}
	if err := os.Remove(filepath.Join(e.game, "ta-manifest.json")); err != nil {
		t.Fatal(err)
	}
	e.config("PRODUCT=firestorm")
	e.want(0, "warning: without ta-manifest.json", "check")
	e.want(0, "is prepared", "prepare")
	e.want(0, "warning: without ta-manifest.json", "apply")
	e.updated()
}

func TestFileComesBackAfterAKilledApply(t *testing.T) {
	e := setup(t)
	e.want(0, "is prepared", "prepare")
	ini := filepath.Join(e.game, "UDKGame/Config/UDKWeb.ini")
	if err := os.Rename(ini, ini+".aside"); err != nil {
		t.Fatal(err)
	}
	e.stub("python3", "#!/usr/bin/env bash\nPATH=$REAL_PATH python3 \"$@\"; code=$?\n[[ ${3:-} != carry ]] || kill -9 $PPID\nexit $code\n")
	if code, out := e.run(script, "apply"); code != -1 {
		t.Fatalf("%d\n%s", code, out)
	}
	os.Remove(filepath.Join(e.bin, "python3"))
	if err := os.Rename(ini+".aside", ini); err != nil {
		t.Fatal(err)
	}
	e.want(0, "updated", "apply")
	e.has(e.game, "UDKGame/Config/UDKWeb.ini", "goes away")
}

func TestFailedPatchLeavesNoPatches(t *testing.T) {
	for _, how := range []string{"fail", "patches left"} {
		t.Run(how, func(t *testing.T) {
			e := setup(t)
			e.patcher(how, "200")
			if code, _ := e.run(script, "prepare"); code != 7 && code != 8 {
				t.Fatal(code)
			}
			if _, err := os.Stat(e.own + "/work/patch"); !os.IsNotExist(err) {
				t.Fatal("the patches are still there")
			}
		})
	}
}

// The prepared copy is of the client, then the server package is put in its place.
func TestAnotherProductIsPutInPlace(t *testing.T) {
	for _, behaviour := range []string{"ok", "fail"} { // prepared, and copied but not patched
		t.Run(behaviour, func(t *testing.T) {
			e := setup(t)
			e.patcher(behaviour, "200")
			e.run(script, "prepare")
			e.patcher("ok", "200")
			e.write("ta-manifest.json", `{"Product":"tsserver","Entries":{"Binaries/Win64/Server.dll":{"last_checksum":"00"}}}`)
			e.write("Binaries/Win64/Server.dll", "only in the server package")
			e.want(0, "another product than tsserver", "apply")
			e.has(e.game, version, "=200")
			e.has(e.game, "ta-manifest.json", "tsserver")
			e.has(e.game, "Binaries/Win64/Server.dll", "only in the server package")
		})
	}
	t.Run("without a list", func(t *testing.T) { // only the script's own note says what was copied
		e := setup(t)
		if err := os.Remove(filepath.Join(e.game, "ta-manifest.json")); err != nil {
			t.Fatal(err)
		}
		e.config("PRODUCT=firestorm")
		e.patcher("fail", "200")
		e.want(7, "the patcher failed", "prepare")
		e.patcher("ok", "200")
		e.config("PRODUCT=tsserver")
		e.want(0, "another product than tsserver", "apply")
		e.has(e.game, "ta-manifest.json", "tsserver")
	})
	t.Run("while the update runs", func(t *testing.T) {
		e := setup(t)
		e.want(0, "is prepared", "prepare")
		e.stub("python3", "#!/usr/bin/env bash\nPATH=$REAL_PATH python3 \"$@\"; code=$?\n"+
			`[[ ${3:-} != carry ]] || printf '{"Product":"tsserver"}' >"$GAME/ta-manifest.json"`+"\nexit $code\n")
		e.want(2, "but the installation is 'tsserver'", "apply")
		e.has(e.game, version, "=100")
	})
}

func TestSkippedFilesAreNamed(t *testing.T) {
	e := setup(t)
	if err := os.Remove(filepath.Join(e.game, "ta-manifest.json")); err != nil { // what belongs to the game is not known
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(e.game, mapIni)); err != nil {
		t.Fatal(err)
	}
	e.config("PRODUCT=firestorm")
	e.want(0, "is prepared", "prepare")
	e.write(mapIni, "put back after the copy")
	out := e.want(0, "updated", "apply")
	if !strings.Contains(out, "previous version: '"+oldMap+"'") || !strings.Contains(out, "previous version: '"+mapIni+"'") {
		t.Fatalf("a file is dropped without a word:\n%s", out)
	}
	e.has(e.game, mapIni, "map 200")
	e.has(e.game, oldMap, "")

	e.write(oldMap, "mine, whatever the update says")
	e.config("KEEP_MINE=UDKGame/CookedPC/Old.upk")
	e.newest("300")
	e.patcher("ok", "300")
	e.want(0, "updated", "apply")
	e.has(e.game, oldMap, "mine, whatever")
}

func TestRollbackAfterACutOffRun(t *testing.T) {
	for name, c := range map[string]struct{ cut, kill, build string }{
		"a rollback":                 {"rollback", `"$GAME.wine-update/newer"`, "=100"},
		"an update before the swap":  {"apply", `"$GAME.wine-update/older"`, "=200"},
		"an update after the rename": {"apply", `"$GAME"`, "=300"},
	} {
		t.Run(name, func(t *testing.T) {
			e := setup(t)
			e.want(0, "updated", "apply")
			e.newest("300")
			e.patcher("ok", "300")
			e.stub("python3", "#!/usr/bin/env bash\n"+fmt.Sprintf(killAfter, c.kill))
			if code, out := e.run(script, c.cut); code != -1 {
				t.Skipf("not cut off: %d\n%s", code, out)
			}
			os.Remove(filepath.Join(e.bin, "python3"))
			e.want(0, "nothing else was done", "rollback") // so that "rollback && start" starts the server
			e.has(e.game, version, c.build)
		})
	}
}

func TestLinksInTheScriptsFolderAreRefused(t *testing.T) {
	e := setup(t)
	mine := filepath.Join(e.home, "mine")
	write(t, mine+"/patch/letter.txt", "keep me", 0o644)
	e.want(0, "is prepared", "prepare")
	if err := errors.Join(os.RemoveAll(e.own+"/work"), os.Remove(e.own+"/ready"), os.Symlink(mine, e.own+"/work")); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"check", "prepare", "apply", "rollback", "recover"} {
		e.want(2, "wine-update/work is a link", mode)
	}
	e.has(mine, "patch/letter.txt", "keep me")
}

func TestCopyThatCannotBeTrusted(t *testing.T) {
	t.Run("the patcher was cut off", func(t *testing.T) {
		e := setup(t)
		e.patcher("killed", "200")
		if code, out := e.run(script, "prepare"); code != -1 {
			t.Fatalf("%d\n%s", code, out)
		}
		e.patcher("ok", "200")
		if out := e.want(0, "the patcher was cut off", "apply"); !strings.Contains(out, "copying build 100") {
			t.Fatal(out)
		}
		e.updated()
	})
	t.Run("a file is missing", func(t *testing.T) {
		e := setup(t)
		e.want(0, "is prepared", "prepare")
		if err := os.Remove(e.own + "/work/UDKGame/CookedPC/Own Map.upk"); err != nil {
			t.Fatal(err)
		}
		e.want(0, "are missing", "apply")
		e.updated()
		e.has(e.game, "UDKGame/CookedPC/Own Map.upk", "own map")
	})
}

func TestGameStartsDuringTheUpdate(t *testing.T) {
	e := setup(t)
	e.want(0, "is prepared", "prepare")
	e.write("UDKGame/CookedPC/New.upk", "added since") // the copy is still a prepared one after it is carried over
	// "sync" is what takes long before the first rename
	e.stub("sync", "#!/usr/bin/env bash\n[[ ! -f \"$GAME.wine-update/swap.new\" ]] || echo active >\"$(dirname \"$0\")/active\"\nPATH=$REAL_PATH exec sync \"$@\"\n")
	e.want(3, "is active: stop it first", "apply")
	e.has(e.game, version, "=100")
	e.has(e.own, "swap", "") // nothing is under way
	os.Remove(filepath.Join(e.bin, "sync"))
	e.stub("active", "inactive\n")
	if e.want(0, "updated", "apply"); e.calls() != 1 {
		t.Fatalf("patched %d times", e.calls())
	}
	e.updated()
}

func TestDamagedSwapFile(t *testing.T) {
	e := setup(t)
	e.want(0, "is prepared", "prepare")
	for _, text := range []string{"", "update\n", "update x\n", "something 200\n"} {
		write(t, e.own+"/swap", text, 0o644)
		e.want(1, "swap is empty or damaged", "apply")
		e.has(e.game, version, "=100")
		e.has(e.own+"/work", version, "=200")
	}
}

func TestTimerWaitsAfterAFailure(t *testing.T) {
	e := setup(t)
	e.patcher("fail", "200")
	e.want(7, "the patcher failed", "prepare", "--timer")
	e.want(0, "the timer waits", "prepare", "--timer")
	if e.calls() != 1 {
		t.Fatalf("%d calls", e.calls())
	}
	e.want(7, "the patcher failed", "prepare") // by hand it tries
	long := time.Now().Add(-7 * time.Hour)
	if err := os.Chtimes(e.own+"/failed", long, long); err != nil {
		t.Fatal(err)
	}
	e.want(7, "the patcher failed", "prepare", "--timer")
	e.patcher("ok", "300")
	e.newest("300")
	e.want(0, "build 300 is prepared", "prepare", "--timer") // another build does not wait
	e.has(e.own, "failed", "")
	unit, err := os.ReadFile("firestorm-wine-update-prepare@.service")
	if err != nil || !strings.Contains(string(unit), "prepare %i --timer\n") {
		t.Fatalf("the unit does not say that it is the timer: %v", err)
	}
}

func TestTimerAfterOtherFailures(t *testing.T) {
	t.Run("killed", func(t *testing.T) {
		e := setup(t)
		e.patcher("killed", "200")
		if code, out := e.run(script, "prepare", "--timer"); code != -1 {
			t.Fatalf("%d\n%s", code, out)
		}
		e.patcher("ok", "200")
		e.want(0, "the timer waits", "prepare", "--timer")
		e.want(0, "is prepared", "prepare")
	})
	t.Run("copying", func(t *testing.T) {
		e := setup(t)
		e.stub("cp", "#!/bin/sh\nexit 1\n")
		e.want(1, "copying failed", "prepare", "--timer")
		e.want(0, "the timer waits", "prepare", "--timer")
	})
	t.Run("notes", func(t *testing.T) {
		e := setup(t)
		e.patcher("fail", "200")
		e.want(7, "the patcher failed", "prepare")
		write(t, e.own+"/failed", "", 0o644)
		e.want(0, "the timer waits", "prepare", "--timer")
		future := time.Now().Add(48 * time.Hour)
		if err := os.Chtimes(e.own+"/failed", future, future); err != nil {
			t.Fatal(err)
		}
		e.want(7, "the patcher failed", "prepare", "--timer")
	})
}

func TestRollbackMessages(t *testing.T) {
	e := setup(t)
	e.want(0, "updated", "apply")
	// a rollback was cut off before its first rename, and the game is damaged: it is not enough to undo it
	if err := os.Remove(filepath.Join(e.game, "Binaries/Win64/UDK.exe")); err != nil {
		t.Fatal(err)
	}
	write(t, e.own+"/swap", "rollback 200\n", 0o644)
	e.want(0, "went back from build 200 to 100", "rollback")
	e.want(2, "build 100 is in place and the server can be started", "rollback")
}

func TestMarkerIsWrittenOnce(t *testing.T) {
	e := setup(t)
	e.want(0, "is prepared", "prepare")
	e.has(e.own, marker, "belongs to the update script")
	write(t, filepath.Join(e.own, marker), "a remark of the owner", 0o644)
	e.want(0, "is prepared", "prepare")
	e.has(e.own, marker, "a remark of the owner")
}

func TestDamagedLists(t *testing.T) {
	e := setup(t)
	e.want(0, "is prepared", "prepare")
	write(t, e.own+"/work/ta-manifest.json", "{", 0o644)
	e.want(0, "its ta-manifest.json is damaged", "prepare")
	e.write("ta-manifest.json", "{")
	e.want(2, "move it out of the game folder and set PRODUCT", "apply")
	if err := os.Remove(filepath.Join(e.game, "ta-manifest.json")); err != nil {
		t.Fatal(err)
	}
	e.config("PRODUCT=firestorm")
	e.want(0, "updated", "apply") // the way out works
}

func TestFolderWithoutReadPermission(t *testing.T) {
	e := setup(t)
	closed := filepath.Join(e.game, "UDKGame/closed")
	if err := os.Mkdir(closed, 0o300); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(closed, 0o700) })
	e.want(1, "cannot read the folder "+closed+":", "check")
}

// The old version is gone after a cut: the one before it is not deleted then.
func TestOlderStaysWithoutAPrevious(t *testing.T) {
	e := setup(t)
	e.want(0, "updated", "apply")
	if err := os.Rename(e.own+"/previous", e.own+"/older"); err != nil {
		t.Fatal(err)
	}
	write(t, e.own+"/swap", "update 200\n", 0o644)
	e.want(0, "build 200 is in place", "recover")
	e.has(e.own+"/previous", version, "=100")
}

func TestBracketInThePath(t *testing.T) {
	e := setup(t)
	game := filepath.Join(e.home, "ga[m]e *")
	logs := filepath.Join(e.home, "logs")
	if err := errors.Join(os.Rename(e.game, game), os.Rename(game+"/UDKGame/Logs", logs), os.Symlink(logs, game+"/UDKGame/Logs")); err != nil {
		t.Fatal(err)
	}
	e.game, e.own = game, game+".wine-update"
	e.config("")
	e.want(0, "updated", "apply")
	e.updated()
}

// Carried over by an apply that then fails, then deleted by its owner: it does not come back.
func TestCarriedFileDeletedAfterAFailedApply(t *testing.T) {
	e := setup(t)
	e.want(0, "is prepared", "prepare")
	e.write("UDKGame/CookedPC/New.upk", "new")
	e.stub("sync", "#!/usr/bin/env bash\n[[ ! -f \"$GAME.wine-update/swap.new\" ]] || echo active >\"$(dirname \"$0\")/active\"\nPATH=$REAL_PATH exec sync \"$@\"\n")
	e.want(3, "stop it first", "apply")
	os.Remove(filepath.Join(e.bin, "sync"))
	e.stub("active", "inactive\n")
	if err := os.Remove(filepath.Join(e.game, "UDKGame/CookedPC/New.upk")); err != nil {
		t.Fatal(err)
	}
	e.want(0, "updated", "apply")
	e.has(e.game, "UDKGame/CookedPC/New.upk", "")
}

func TestStarterReturnsTheResult(t *testing.T) {
	e := setup(t)
	e.stub("unit", "#!/bin/sh\nexec \"$HOME/scripts/"+script+"\" apply home\n")
	e.patcher("fail", "200")
	if code, out := e.run(starter); code != 7 || !strings.Contains(out, "from the journal") {
		t.Fatalf("%d\n%s", code, out)
	}
	for _, args := range [][]string{{}, {"other.service"}, {"../home"}, {""}, {"home", "x"}} {
		if code, out := e.finish(exec.Command(filepath.Join(e.scripts, starter), args...)); code != 2 {
			t.Fatalf("%q is taken: %d %s", args, code, out)
		}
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
	files := []string{script, starter}
	for _, f := range files {
		if out, err := exec.Command("bash", "-n", f).CombinedOutput(); err != nil {
			t.Errorf("%s: %s", f, out)
		}
	}
	if _, err := exec.LookPath("shellcheck"); err != nil {
		t.Skip("shellcheck is not installed")
	}
	if out, err := exec.Command("shellcheck", "-S", "warning", files[0], files[1]).CombinedOutput(); err != nil {
		t.Errorf("%s", out)
	}
}

// KEEP_MINE can name the file that holds the build: then the old number comes back with the carry-over, and the copy
// must not take the place of the installation.
func TestCopyIsCheckedAgainAfterTheCarryOver(t *testing.T) {
	e := setup(t)
	e.config("KEEP_MINE=" + version)
	e.want(8, "after the carry-over", "apply")
	e.has(e.game, version, "GameVersionNumber=100")
	e.has(e.own+"/previous", version, "")
}
