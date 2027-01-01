// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package store

import (
	"errors"
	"slices"
	"testing"
)

func TestReadStringsKeepsWhatCanBeRead(t *testing.T) {
	for raw, want := range map[string][]string{
		`["eu", 7]`:                        {"eu"},
		`[7, "eu", {"a":"b"}, null, "us"]`: {"eu", "us"},
		`["eu", "us`:                       {"eu"},
		`{"a":"eu"}`:                       nil,
		`broken`:                           nil,
	} {
		if got, err := ReadStrings(raw); !errors.Is(err, ErrBroken) || !slices.Equal(got, want) {
			t.Errorf("%s: %q %v, want %q", raw, got, err, want)
		}
	}
	for raw, want := range map[string][]string{"": nil, `[]`: {}, `["eu","us"]`: {"eu", "us"}} {
		if got, err := ReadStrings(raw); err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: %q %v, want %q", raw, got, err, want)
		}
	}
}
