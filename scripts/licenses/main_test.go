// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestFenceIsLongerThanTheTextInside(t *testing.T) {
	got := fence("a ``` b")
	if !strings.HasPrefix(got, "````\n") || !strings.HasSuffix(got, "\n````") {
		t.Errorf("%q", got)
	}
}

func TestGoModuleWithoutALicenceFileIsAnError(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "x.go"), "package x")
	if _, err := licenceFiles(dir); err == nil {
		t.Fatal("a Go module without licence text was accepted")
	}
	write(t, filepath.Join(dir, "LICENSE"), "MIT")
	write(t, filepath.Join(dir, "NOTICE.txt"), "n")
	write(t, filepath.Join(dir, "licenses.go"), "package x")
	got, err := licenceFiles(dir)
	if err != nil || len(got) != 2 || got[0] != "LICENSE" || got[1] != "NOTICE.txt" {
		t.Errorf("%v %v", got, err)
	}
}

// npm: the closure of dependencies (not devDependencies) through the lock file, the nested copy a package really
// uses, and a missing install is an error that says what to run.
func TestNPMClosureFollowsProductionDependencies(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "web/package.json"), `{"dependencies":{"a":"1"},"devDependencies":{"tool":"1","flag-icons":"1"}}`)
	write(t, filepath.Join(root, "web/package-lock.json"), `{"packages":{
		"":{},
		"node_modules/a":{"version":"1.0.0","dependencies":{"b":"2"}},
		"node_modules/b":{"version":"1.0.0"},
		"node_modules/a/node_modules/b":{"version":"2.0.0"},
		"node_modules/tool":{"version":"1.0.0","dev":true},
		"node_modules/flag-icons":{"version":"7.9.0","dev":true}}}`)
	for _, p := range []string{"a", "a/node_modules/b", "flag-icons"} {
		write(t, filepath.Join(root, "web/node_modules", p, "LICENSE"), p)
	}
	got, err := npmPackages(root)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, p := range got {
		names = append(names, p.name+"@"+p.version)
	}
	if strings.Join(names, " ") != "a@1.0.0 a/node_modules/b@2.0.0 flag-icons@7.9.0" && strings.Join(names, " ") != "a@1.0.0 b@2.0.0 flag-icons@7.9.0" {
		t.Errorf("packages: %v", names)
	}
	os.RemoveAll(filepath.Join(root, "web/node_modules/a"))
	if _, err := npmPackages(root); err == nil || !strings.Contains(err.Error(), "npm --prefix web ci") {
		t.Errorf("a package that is not installed: %v", err)
	}
}

// An update that keeps the licence text must not change the file; another text of the same package must be in it.
func TestSectionNamesNoVersionAndKeepsEveryText(t *testing.T) {
	dir := func(text string) string {
		d := t.TempDir()
		if err := os.WriteFile(filepath.Join(d, "LICENSE"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return d
	}
	write := func(pkgs ...pkg) string {
		var b bytes.Buffer
		if err := section(&b, pkgs); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	before := write(pkg{"a", "1.0.0", dir("MIT")})
	if after := write(pkg{"a", "1.0.1", dir("MIT")}); after != before {
		t.Errorf("an update changed the list:\n%s\n%s", before, after)
	}
	if twice := write(pkg{"a", "1.0.0", dir("MIT")}, pkg{"a", "2.0.0", dir("MIT")}); twice != before {
		t.Errorf("the same text twice:\n%s", twice)
	}
	if both := write(pkg{"a", "1.0.0", dir("MIT")}, pkg{"a", "2.0.0", dir("ISC")}); !strings.Contains(both, "MIT") || !strings.Contains(both, "ISC") {
		t.Errorf("a licence text is missing:\n%s", both)
	}
	if two := write(pkg{"a", "1", dir("MIT")}, pkg{"b", "1", dir("MIT")}); !strings.Contains(two, "### a\n") || !strings.Contains(two, "### b\n") {
		t.Errorf("a package is missing:\n%s", two)
	}
}
