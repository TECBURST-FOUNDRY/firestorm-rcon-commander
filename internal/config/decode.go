// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package config

import (
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// yamlName is the key of a struct field in the file; "" for fields that are not part of the format.
func yamlName(sf reflect.StructField) string {
	n, _, _ := strings.Cut(sf.Tag.Get("yaml"), ",")
	return n
}

func fieldsOf(t reflect.Type) map[string]int {
	m := map[string]int{}
	for i := 0; i < t.NumField(); i++ {
		if n := yamlName(t.Field(i)); n != "" && n != "-" {
			m[n] = i
		}
	}
	return m
}

func (d *decoder) decode(n *yaml.Node, v reflect.Value, path string) {
	d.f.pos[path] = Pos{n.Line, n.Column}
	if n.Anchor != "" || n.Kind == yaml.AliasNode {
		d.add(n, path, "yaml", "anchors and aliases are not allowed in a configuration file", "write the value out")
		return
	}
	if n.Kind == yaml.ScalarNode && n.Tag == "!!null" {
		return // an empty value keeps the zero value
	}
	switch v.Kind() {
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		d.decode(n, v.Elem(), path)
	case reflect.Struct:
		d.decodeStruct(n, v, path)
	case reflect.Slice:
		if n.Kind != yaml.SequenceNode {
			d.add(n, path, "type", "expected a list", "")
			return
		}
		v.Set(reflect.MakeSlice(v.Type(), len(n.Content), len(n.Content)))
		for i, c := range n.Content {
			d.decode(c, v.Index(i), fmt.Sprintf("%s[%d]", path, i))
		}
	case reflect.String:
		if n.Kind != yaml.ScalarNode {
			d.add(n, path, "type", "expected text", "")
			return
		}
		v.SetString(n.Value)
	case reflect.Bool:
		if n.Kind != yaml.ScalarNode || n.Tag != "!!bool" {
			d.add(n, path, "type", "expected true or false", "")
			return
		}
		b, _ := strconv.ParseBool(n.Value)
		v.SetBool(b)
	case reflect.Int:
		if n.Kind != yaml.ScalarNode || n.Tag != "!!int" {
			d.add(n, path, "type", "expected a whole number", "")
			return
		}
		i, err := strconv.ParseInt(n.Value, 0, 32)
		if err != nil {
			d.add(n, path, "type", "expected a whole number", "")
			return
		}
		v.SetInt(i)
	}
}

func (d *decoder) decodeStruct(n *yaml.Node, v reflect.Value, path string) {
	if n.Kind != yaml.MappingNode {
		d.add(n, path, "type", "expected a mapping of fields", "")
		return
	}
	idx := fieldsOf(v.Type())
	seen := map[string]bool{}
	join := func(k string) string {
		if path == "" {
			return k
		}
		return path + "." + k
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, val := n.Content[i], n.Content[i+1]
		key := k.Value
		fi, ok := idx[key]
		if !ok {
			names := make([]string, 0, len(idx))
			for name := range idx {
				names = append(names, name)
			}
			sort.Strings(names)
			d.add(k, join(key), "unknown_field", fmt.Sprintf("unknown field %q", key), "known fields here: "+strings.Join(names, ", "))
			continue
		}
		if seen[key] {
			d.add(k, join(key), "duplicate_key", fmt.Sprintf("the field %q appears twice", key), "")
			continue
		}
		seen[key] = true
		d.f.pos[join(key)+"#key"] = Pos{k.Line, k.Column}
		d.decode(val, v.Field(fi), join(key))
	}
}
