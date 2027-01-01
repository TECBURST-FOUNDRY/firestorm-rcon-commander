// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package store

import (
	"errors"
	"maps"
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

func TestReadStringMapKeepsWhatCanBeRead(t *testing.T) {
	for raw, want := range map[string]map[string]string{
		`{"a":"1","b":7,"c":"3"}`: {"a": "1", "c": "3"},
		`{"a":"1","b":"2`:         {"a": "1"},
		`["a"]`:                   {},
		`broken`:                  {},
	} {
		if got, err := ReadStringMap(raw); !errors.Is(err, ErrBroken) || !maps.Equal(got, want) {
			t.Errorf("%s: %v %v, want %v", raw, got, err, want)
		}
	}
	if got, err := ReadStringMap(`{"a":"1"}`); err != nil || len(got) != 1 {
		t.Errorf("%v %v", got, err)
	}
}
