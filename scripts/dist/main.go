// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Command dist packs a built program into the archive of a release and writes the checksum file. It uses the
// standard library only, so that the same command runs on a developer's computer, on Windows and in CI (there is
// no zip or sha256sum to install). `make dist` calls it; see docs/getting-started.md for what the archives hold.
//
//	go run ./scripts/dist pack -version v1.2.3 -os windows -arch amd64 -bin bin/rcon-commander.exe -out dist
//	go run ./scripts/dist sums -out dist
package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// stamp is the modification time of every file in an archive: the same build gives the same bytes.
var stamp = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// file is one entry of an archive.
type file struct {
	name string
	data []byte
	exec bool
}

func main() {
	if len(os.Args) < 2 {
		fail("usage: dist pack|sums ...")
	}
	var err error
	switch os.Args[1] {
	case "pack":
		err = packCmd(os.Args[2:])
	case "sums":
		err = sumsCmd(os.Args[2:])
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		fail(err.Error())
	}
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, "dist:", msg)
	os.Exit(1)
}

func packCmd(args []string) error {
	fs := flag.NewFlagSet("pack", flag.ExitOnError)
	version := fs.String("version", "", "version, e.g. v1.2.3 (a leading v is dropped from the file name)")
	goos := fs.String("os", "", "linux or windows")
	arch := fs.String("arch", "", "amd64 or arm64")
	bin := fs.String("bin", "", "the built program")
	out := fs.String("out", "dist", "output folder")
	root := fs.String("root", ".", "repository root (LICENSE, THIRD_PARTY_LICENSES.md, packaging/)")
	_ = fs.Parse(args) // ends the program itself (ExitOnError)
	if *version == "" || *goos == "" || *arch == "" || *bin == "" {
		return fmt.Errorf("pack needs -version, -os, -arch and -bin")
	}
	path, err := pack(*root, *bin, *out, *version, *goos, *arch)
	if err != nil {
		return err
	}
	fmt.Println(path)
	return nil
}

// unitFile is the systemd user service that the Linux archives carry next to the program.
const unitFile = "deploy/systemd/rcon-commander.service"

// pack writes <out>/rcon-commander_<version>_<os>_<arch>.zip (windows) or .tar.gz and returns its path.
func pack(root, bin, out, version, goos, arch string) (string, error) {
	name := fmt.Sprintf("rcon-commander_%s_%s_%s", strings.TrimPrefix(version, "v"), goos, arch)
	prog := "rcon-commander"
	if goos == "windows" {
		prog += ".exe"
	}
	read := func(p string) ([]byte, error) { return os.ReadFile(filepath.Join(root, p)) }
	exe, err := os.ReadFile(bin)
	if err != nil {
		return "", err
	}
	files := []file{{name: prog, data: exe, exec: true}}
	for _, p := range []string{"LICENSE", "THIRD_PARTY_LICENSES.md", "packaging/START-HERE.txt"} {
		b, err := read(p)
		if err != nil {
			return "", err
		}
		files = append(files, file{name: filepath.Base(p), data: b})
	}
	if goos == "linux" {
		// the service file of "Start it with Linux" (docs/getting-started.md): one file, shared with deploy/systemd
		b, err := read(unitFile)
		if err != nil {
			return "", err
		}
		files = append(files, file{name: filepath.Base(unitFile), data: b})
	}
	if goos == "windows" {
		b, err := read("packaging/windows/Start for phone access.bat")
		if err != nil {
			return "", err
		}
		files = append(files, file{name: "Start for phone access.bat", data: crlf(b)})
		// a text file for Notepad on older Windows versions, which do not understand a bare line feed
		for i := range files {
			if files[i].name == "START-HERE.txt" {
				files[i].data = crlf(files[i].data)
			}
		}
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return "", err
	}
	if goos == "windows" {
		p := filepath.Join(out, name+".zip")
		return p, writeZip(p, name, files)
	}
	p := filepath.Join(out, name+".tar.gz")
	return p, writeTar(p, name, files)
}

// crlf makes every line end CRLF (Windows batch files need it).
func crlf(b []byte) []byte {
	b = bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
	return bytes.ReplaceAll(b, []byte("\n"), []byte("\r\n"))
}

func writeZip(path, dir string, files []file) error {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, f := range files {
		h := &zip.FileHeader{Name: dir + "/" + f.name, Method: zip.Deflate, Modified: stamp}
		h.SetMode(0o644)
		if f.exec {
			h.SetMode(0o755)
		}
		w, err := zw.CreateHeader(h)
		if err != nil {
			return err
		}
		if _, err := w.Write(f.data); err != nil {
			return err
		}
	}
	if err := zw.Close(); err != nil {
		return err
	}
	return os.WriteFile(path, buf.Bytes(), 0o644)
}

func writeTar(path, dir string, files []file) error {
	var buf bytes.Buffer
	gz, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: dir + "/", Typeflag: tar.TypeDir, Mode: 0o755, ModTime: stamp}); err != nil {
		return err
	}
	for _, f := range files {
		mode := int64(0o644)
		if f.exec {
			mode = 0o755
		}
		if err := tw.WriteHeader(&tar.Header{Name: dir + "/" + f.name, Size: int64(len(f.data)), Mode: mode, ModTime: stamp, Format: tar.FormatPAX}); err != nil {
			return err
		}
		if _, err := tw.Write(f.data); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	if err := gz.Close(); err != nil {
		return err
	}
	return os.WriteFile(path, buf.Bytes(), 0o644)
}

func sumsCmd(args []string) error {
	fs := flag.NewFlagSet("sums", flag.ExitOnError)
	out := fs.String("out", "dist", "folder with the archives")
	_ = fs.Parse(args) // ends the program itself (ExitOnError)
	text, err := sums(*out)
	if err != nil {
		return err
	}
	fmt.Print(text)
	return os.WriteFile(filepath.Join(*out, "SHA256SUMS"), []byte(text), 0o644)
}

// sums is the content of SHA256SUMS: "<hash>  <name>" per archive, sorted by name (the format of sha256sum -c).
func sums(dir string) (string, error) {
	var names []string
	for _, pat := range []string{"*.zip", "*.tar.gz"} {
		m, err := filepath.Glob(filepath.Join(dir, pat))
		if err != nil {
			return "", err
		}
		names = append(names, m...)
	}
	if len(names) == 0 {
		return "", fmt.Errorf("no archives in %s", dir)
	}
	sort.Strings(names)
	var sb strings.Builder
	for _, n := range names {
		f, err := os.Open(n)
		if err != nil {
			return "", err
		}
		h := sha256.New()
		_, err = io.Copy(h, f)
		_ = f.Close() // only read
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&sb, "%x  %s\n", h.Sum(nil), filepath.Base(n))
	}
	return sb.String(), nil
}
