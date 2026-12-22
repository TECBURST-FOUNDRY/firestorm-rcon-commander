// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func repo(t *testing.T) (root, bin string) {
	root = t.TempDir()
	os.MkdirAll(filepath.Join(root, "packaging/windows"), 0o755)
	os.MkdirAll(filepath.Join(root, "deploy/systemd"), 0o755)
	for p, c := range map[string]string{"LICENSE": "l\n", "THIRD_PARTY_LICENSES.md": "t\n", "packaging/START-HERE.txt": "a\nb\n", "deploy/systemd/rcon-commander.service": "[Service]\n", "packaging/windows/Start for phone access.bat": "@echo off\nrcon-commander.exe -lan\n"} {
		os.WriteFile(filepath.Join(root, p), []byte(c), 0o644)
	}
	bin = filepath.Join(t.TempDir(), "prog")
	os.WriteFile(bin, []byte("binary"), 0o755)
	return
}

func TestPackWindowsZip(t *testing.T) {
	root, bin := repo(t)
	out := t.TempDir()
	p, err := pack(root, bin, out, "v1.2.3", "windows", "amd64")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(p) != "rcon-commander_1.2.3_windows_amd64.zip" {
		t.Fatal(p)
	}
	zr, err := zip.OpenReader(p)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	got := map[string]string{}
	for _, f := range zr.File {
		r, _ := f.Open()
		b, _ := io.ReadAll(r)
		r.Close()
		got[f.Name] = string(b)
	}
	d := "rcon-commander_1.2.3_windows_amd64/"
	if _, ok := got[d+"rcon-commander.service"]; ok {
		t.Fatal("the Windows archive has a systemd unit")
	}
	if got[d+"rcon-commander.exe"] != "binary" || len(got) != 5 {
		t.Fatalf("%v", got)
	}
	if got[d+"Start for phone access.bat"] != "@echo off\r\nrcon-commander.exe -lan\r\n" || !strings.Contains(got[d+"START-HERE.txt"], "\r\n") {
		t.Fatalf("line ends: %q", got)
	}
}

func TestPackLinuxTarAndSums(t *testing.T) {
	root, bin := repo(t)
	out := t.TempDir()
	p, err := pack(root, bin, out, "v1.2.3", "linux", "arm64")
	if err != nil {
		t.Fatal(err)
	}
	f, _ := os.Open(p)
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	modes := map[string]int64{}
	for {
		h, err := tr.Next()
		if err != nil {
			break
		}
		modes[h.Name] = h.Mode
	}
	d := "rcon-commander_1.2.3_linux_arm64/"
	if modes[d+"rcon-commander"] != 0o755 || modes[d+"LICENSE"] != 0o644 || len(modes) != 6 { // dir + 5 files
		t.Fatalf("%v", modes)
	}
	// the service file of docs/getting-started.md, section 8, is in the archive (and only in the Linux ones)
	if modes[d+"rcon-commander.service"] != 0o644 {
		t.Fatalf("no service file in the Linux archive: %v", modes)
	}
	if _, err := pack(root, bin, out, "v1.2.3", "windows", "amd64"); err != nil {
		t.Fatal(err)
	}
	s, err := sums(out)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) != 2 || !strings.HasSuffix(lines[0], "  rcon-commander_1.2.3_linux_arm64.tar.gz") || len(strings.Fields(lines[0])[0]) != 64 {
		t.Fatal(s)
	}
	// the same input gives the same bytes
	p2, _ := pack(root, bin, t.TempDir(), "v1.2.3", "linux", "arm64")
	a, _ := os.ReadFile(p)
	b, _ := os.ReadFile(p2)
	if !bytes.Equal(a, b) {
		t.Fatal("archive is not reproducible")
	}
}

// docs/getting-started.md, section 8, must name files that the archive holds, and a folder name that the person has
// (the archive's own, which carries the version): it copies the unit from the unpacked folder, not from the repository.
func TestGettingStartedLinuxStepsUseTheArchive(t *testing.T) {
	doc, err := os.ReadFile("../../docs/getting-started.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(doc)
	i := strings.Index(s, "## 8.")
	j := strings.Index(s, "## 9.")
	if i < 0 || j < i {
		t.Fatal("section 8 not found")
	}
	sec := s[i:j]
	if strings.Contains(sec, "deploy/systemd") {
		t.Fatal("section 8 copies the unit from the repository, which a download does not have")
	}
	if !strings.Contains(sec, "rcon-commander.service") || !strings.Contains(sec, "$PWD") {
		t.Fatal("section 8 must use the unit in the unpacked folder and that folder's real path")
	}
	// and the unit's own program path is the one the doc rewrites
	unit, err := os.ReadFile("../../" + unitFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(unit), "ExecStart=%h/rcon-commander/rcon-commander -data %h/rcon-commander/data") {
		t.Fatal("the unit's ExecStart changed: adjust the sed line of section 8")
	}
}
