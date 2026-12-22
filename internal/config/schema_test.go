// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package config

import (
	"encoding/json"
	"flag"
	"os"
	"testing"
)

var updateSchema = flag.Bool("update-schema", false, "rewrite docs/config.schema.json")

const schemaPath = "../../docs/config.schema.json"

// The published schema is the one generated from the Go types: a change of the format that forgets the schema fails.
func TestPublishedSchemaIsCurrent(t *testing.T) {
	got := Schema()
	if *updateSchema {
		if err := os.WriteFile(schemaPath, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(schemaPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(want) != string(got) {
		t.Fatal("docs/config.schema.json is out of date: go test ./internal/config -run PublishedSchema -update-schema")
	}
}

func TestSchemaShape(t *testing.T) {
	t.Parallel()
	var s map[string]any
	if err := json.Unmarshal(Schema(), &s); err != nil {
		t.Fatal(err)
	}
	props := s["properties"].(map[string]any)
	for _, k := range []string{"version", "settings", "roles", "bindings", "providers", "serverTags"} {
		if props[k] == nil {
			t.Fatalf("no property %s", k)
		}
	}
	if s["additionalProperties"] != false {
		t.Fatal("unknown keys must be refused")
	}
	perm := props["roles"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)["permissions"].(map[string]any)["items"].(map[string]any)
	if enum, _ := perm["enum"].([]any); len(enum) < 20 {
		t.Fatalf("permission enum %v", perm)
	}
}
