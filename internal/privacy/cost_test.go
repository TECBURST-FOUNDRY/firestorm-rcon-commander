// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package privacy

import (
	"strings"
	"testing"
	"time"
)

// best is the shortest of three runs: a busy machine slows a run, it does not make it faster.
func best(k *Keyer, text string) time.Duration {
	d := time.Hour
	for range 3 {
		start := time.Now()
		k.RedactLine(text)
		d = min(d, time.Since(start))
	}
	return d
}

// Redacting a long text must cost time in proportion to its length. It used to grow with the square: every address
// searched the whole text before it for a version word (64 KB took seconds). The test compares the time for 8 KB
// with the time for 32 KB: four times the text is about four times the time, not sixteen. (On an idle machine 64 KB
// takes about 10 ms; an absolute limit would fail on a busy runner.)
func TestRedactLongTextIsLinear(t *testing.T) {
	k := NewKeyerFromSecret("x")
	shapes := map[string]func(n int) string{
		"addresses":        func(n int) string { return strings.Repeat("1.2.3.4 ", n/8) },
		"words+addresses":  func(n int) string { return strings.Repeat("host 10.0.0.1 ", n/14) },
		"letters":          func(n int) string { return strings.Repeat("a", n-8) + " 1.2.3.4" },
		"spaces":           func(n int) string { return strings.Repeat(" ", n-8) + "1.2.3.4" },
		"separators":       func(n int) string { return strings.Repeat(":", n/2) + strings.Repeat("1.2.3.4:", n/16) },
		"dots":             func(n int) string { return strings.Repeat("1.", n/2) },
		"hex":              func(n int) string { return strings.Repeat("deadbeef0123", n/12) },
		"colons+hex":       func(n int) string { return strings.Repeat("ab:", n/3) },
		"letters-in-parts": func(n int) string { return strings.Repeat("abcdefghijklmnopqrstuvwxyz 1.2.3.4 ", n/36) },
	}
	for name, gen := range shapes {
		small, large := best(k, gen(8<<10)), best(k, gen(32<<10))
		t.Logf("%s: 8 KB %v, 32 KB %v", name, small, large)
		if large > 9*small+30*time.Millisecond {
			t.Errorf("%s: 8 KB took %v, 32 KB took %v (more than linear)", name, small, large)
		}
	}
	if out := k.RedactLine(strings.Repeat("1.2.3.4 ", 8192)); strings.Contains(out, "1.2.3.4") {
		t.Error("an address was left")
	}
}

func TestVersionWordDirectlyBeforeStillCounts(t *testing.T) {
	k := NewKeyerFromSecret("x")
	for _, s := range []string{"patch 1.0.0.12", "v5.0.0.1", "build: 4.2.1.0", "Version=1.2.3.4", "xxxxxxxxxxxxxxxxxxxxxxx   version 9.9.9.9"} {
		if got := k.RedactLine(s); got != s {
			t.Errorf("%q became %q", s, got)
		}
	}
	if got := k.RedactLine("host 1.2.3.4"); got != "host [ip]" {
		t.Errorf("got %q", got)
	}
}
