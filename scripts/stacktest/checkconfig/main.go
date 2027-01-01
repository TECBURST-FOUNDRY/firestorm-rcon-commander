// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Command checkconfig runs `rcon-commander -check-config` on an example configuration file. The file names secret
// files that exist only on the host that uses it; this makes a placeholder for each in a scratch folder next to a
// copy of the file, so the check sees what an operator's check sees. Usage: go run ./scripts/stacktest/checkconfig FILE
package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
)

var secretRef = regexp.MustCompile(`(?m)^\s*(?:- )?clientSecretFile:\s*(\S+)\s*$`)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: checkconfig FILE")
		os.Exit(2)
	}
	if err := run(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, "checkconfig:", err)
		os.Exit(1)
	}
}

func run(file string) error {
	src, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "checkconfig-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	for _, m := range secretRef.FindAllSubmatch(src, -1) {
		p := filepath.Join(dir, string(m[1]))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(p, []byte("placeholder\n"), 0o600); err != nil {
			return err
		}
	}
	copyPath := filepath.Join(dir, filepath.Base(file))
	if err := os.WriteFile(copyPath, src, 0o600); err != nil {
		return err
	}
	cmd := exec.Command("go", "run", "./cmd/rcon-commander", "-check-config", copyPath) //nolint:gosec // G204: a copy this program made
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}
