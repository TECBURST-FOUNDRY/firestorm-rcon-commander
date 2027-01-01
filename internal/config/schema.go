// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package config

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strconv"
	"strings"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

// SchemaID names the schema in docs/config.schema.json.
const SchemaID = "https://github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/blob/main/docs/config.schema.json"

// Schema returns the JSON Schema (draft 2020-12) of the file, generated from the Go types of File so that the
// format has one definition. Editors use it for completion and validation (docs/config.md).
func Schema() []byte {
	root := schemaOf(reflect.TypeOf(File{}), reflect.StructField{})
	root["$schema"] = "https://json-schema.org/draft/2020-12/schema"
	root["$id"] = SchemaID
	root["title"] = "Firestorm RCON Commander configuration file"
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(root) // maps, strings and numbers into memory
	return buf.Bytes()
}

func schemaOf(t reflect.Type, sf reflect.StructField) map[string]any {
	out := map[string]any{}
	if doc := sf.Tag.Get("doc"); doc != "" {
		out["description"] = doc
	}
	switch t.Kind() {
	case reflect.Pointer:
		inner := schemaOf(t.Elem(), sf)
		return inner
	case reflect.Struct:
		out["type"] = "object"
		props := map[string]any{}
		var required []string
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			n := yamlName(f)
			if n == "" || n == "-" {
				continue
			}
			props[n] = schemaOf(f.Type, f)
			if f.Tag.Get("required") == "true" {
				required = append(required, n)
			}
		}
		out["properties"] = props
		out["additionalProperties"] = false
		if len(required) > 0 {
			out["required"] = required
		}
	case reflect.Slice:
		out["type"] = "array"
		item := schemaOf(t.Elem(), reflect.StructField{Tag: reflect.StructTag(`enum:"` + sf.Tag.Get("enum") + `"`)})
		out["items"] = item
	case reflect.String:
		out["type"] = "string"
		switch e := sf.Tag.Get("enum"); e {
		case "":
		case "perm":
			var perms []string
			for _, i := range rbac.Catalogue {
				perms = append(perms, string(i.Perm))
			}
			out["enum"] = perms
		default:
			out["enum"] = strings.Split(e, ",")
		}
		if p := sf.Tag.Get("pattern"); p != "" {
			out["pattern"] = p
		}
		if f := sf.Tag.Get("format"); f != "" {
			out["format"] = f
		}
	case reflect.Bool:
		out["type"] = "boolean"
	case reflect.Int:
		out["type"] = "integer"
		for _, k := range []struct{ tag, key string }{{"min", "minimum"}, {"max", "maximum"}} {
			if v := sf.Tag.Get(k.tag); v != "" {
				n, _ := strconv.Atoi(v)
				out[k.key] = n
			}
		}
	}
	return out
}
