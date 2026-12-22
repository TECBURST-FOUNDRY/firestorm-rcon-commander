// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Every icon named in the web manifest exists and has the pixel size it states.
func TestManifestIcons(t *testing.T) {
	t.Parallel()
	pub := filepath.Join("..", "..", "web", "public")
	raw, err := os.ReadFile(filepath.Join(pub, "manifest.webmanifest"))
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		ID, Scope string
		Icons     []struct{ Src, Sizes, Type, Purpose string }
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if m.ID == "" || m.Scope == "" {
		t.Errorf("id %q scope %q", m.ID, m.Scope)
	}
	maskable := false
	for _, ic := range m.Icons {
		f, err := os.Open(filepath.Join(pub, filepath.FromSlash(strings.TrimPrefix(ic.Src, "/"))))
		if err != nil {
			t.Errorf("%s: %v", ic.Src, err)
			continue
		}
		cfg, err := png.DecodeConfig(f)
		f.Close()
		if err != nil {
			t.Errorf("%s: %v", ic.Src, err)
			continue
		}
		if got := fmt.Sprintf("%dx%d", cfg.Width, cfg.Height); got != ic.Sizes {
			t.Errorf("%s: file is %s, manifest says %s", ic.Src, got, ic.Sizes)
		}
		maskable = maskable || ic.Purpose == "maskable"
	}
	if !maskable {
		t.Error("no maskable icon")
	}
}
