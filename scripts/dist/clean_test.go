// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// `make clean` removes what was built and keeps the data of a commander that was started from there.
func TestCleanKeepsTheDataOfAStartedBinary(t *testing.T) {
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("no make")
	}
	dir := t.TempDir()
	makefile, err := os.ReadFile("../../Makefile")
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"Makefile": string(makefile), ".gitignore": "/bin/\n/dist/\nweb/dist/*\n!web/dist/.gitkeep\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	kept := []string{"bin/data/panel.db", "dist/data/panel.db", "dist/bin/linux-amd64/data/panel.db", "web/dist/.gitkeep"}
	built := []string{"bin/rcon-commander", "dist/rcon-commander_1_linux_amd64.tar.gz", "dist/rcon-commander_1_windows_amd64.zip", "dist/SHA256SUMS",
		"dist/bin/linux-amd64/rcon-commander", "dist/bin/windows-amd64/rcon-commander.exe", "web/dist/assets/index.js"}
	for _, list := range [][]string{kept, built} {
		for _, f := range list {
			p := filepath.Join(dir, filepath.FromSlash(f))
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, args := range [][]string{{"git", "init", "-q"}, {"make", "clean"}} {
		c := exec.Command(args[0], args[1:]...)
		c.Dir = dir
		for _, v := range os.Environ() { // a GIT_DIR of a hook would point at the real repository
			if !strings.HasPrefix(v, "GIT_") {
				c.Env = append(c.Env, v)
			}
		}
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
	for _, f := range kept {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(f))); err != nil {
			t.Errorf("gone: %v", err)
		}
	}
	for _, f := range append(built, "dist/bin/windows-amd64") {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(f))); err == nil {
			t.Errorf("still there: %s", f)
		}
	}
}
