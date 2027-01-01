// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// ErrBroken: a stored value is there and cannot be read. Unlike a database that does not answer, trying again does not
// help: the value has to be written anew.
var ErrBroken = errors.New("broken value in the database")

// ReadJSON reads a JSON value this program stored. "" is a value that was never stored: v stays as it is. A broken one
// is an error and never the same as an empty one.
func ReadJSON(raw string, v any) error {
	if raw == "" {
		return nil
	}
	if err := json.Unmarshal([]byte(raw), v); err != nil {
		return fmt.Errorf("%w: %w", ErrBroken, err)
	}
	return nil
}

// ReadStringMap is ReadStrings for a JSON map of strings: of a broken one it returns the pairs that can be read.
func ReadStringMap(raw string) (map[string]string, error) {
	all := map[string]string{}
	err := ReadJSON(raw, &all)
	if err == nil {
		return all, nil
	}
	out := map[string]string{}
	d := json.NewDecoder(strings.NewReader(raw))
	if t, terr := d.Token(); terr != nil || t != json.Delim('{') {
		return out, err
	}
	for d.More() {
		k, kerr := d.Token()
		var v any
		if kerr != nil || d.Decode(&v) != nil {
			break
		}
		if s, ok := v.(string); ok {
			out[k.(string)] = s // the decoder takes nothing but a string for a key
		}
	}
	return out, err
}

// ReadStrings reads a stored JSON list of strings. Of a broken one it returns the strings that can be read, up to where
// the text stops being JSON, together with the error: for lists where less is worse than a part (the tags of a ban). Where
// a part could mean more access than was given, use ReadJSON and take nothing.
func ReadStrings(raw string) ([]string, error) {
	var all []string
	err := ReadJSON(raw, &all)
	if err == nil {
		return all, nil
	}
	var out []string
	d := json.NewDecoder(strings.NewReader(raw))
	if t, terr := d.Token(); terr != nil || t != json.Delim('[') {
		return nil, err
	}
	for d.More() {
		var v any
		if d.Decode(&v) != nil {
			break
		}
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out, err
}
