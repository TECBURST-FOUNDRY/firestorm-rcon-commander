// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Package config is the configuration file of the commander: roles, bindings, login providers, server tags and a
// few settings defined as code (docs/config.md). Parse reads and validates the YAML with line-precise problems,
// Engine plans the change against the live state and applies it as one transaction, Manager owns the source (a file
// on disk or the one set in the UI), the reload triggers and the last error, Export writes the UI's own objects
// back in the file format.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Version is the format version this build reads.
const Version = 1

// MaxSize is the largest file read (a file of this size has thousands of entries).
const MaxSize = 256 << 10

// File is the content of a configuration file. The yaml and doc tags are the single definition of the format: the
// decoder, the JSON Schema (docs/config.schema.json) and the error hints all come from them.
type File struct {
	Version    int          `yaml:"version" doc:"Format version of this file. Must be 1." required:"true" min:"1" max:"1"`
	Settings   *Settings    `yaml:"settings,omitempty" doc:"Settings of the commander that the file owns while they are present."`
	Roles      []Role       `yaml:"roles,omitempty" doc:"Custom roles. The built-in roles (Viewer, Moderator, Admin, Super admin) are named in bindings, not defined here."`
	Bindings   []Binding    `yaml:"bindings,omitempty" doc:"Who holds which role, over which servers."`
	Providers  []Provider   `yaml:"providers,omitempty" doc:"Login providers (generic OIDC and Discord). Client secrets are only referenced."`
	ServerTags []ServerTags `yaml:"serverTags,omitempty" doc:"Tags of servers that already exist (servers are created in the UI). Tags grant access and ban reach."`

	pos map[string]Pos
}

// Settings are the settings the file can own.
type Settings struct {
	LocalLogin              *bool  `yaml:"localLogin,omitempty" doc:"Password login on or off for everyone but the break-glass admin."`
	PublicURL               string `yaml:"publicUrl,omitempty" doc:"https://host[:port] users reach the commander at; used only when -public-url is not set, read at start (a change needs a restart)." format:"uri"`
	IdentifierRetentionDays *int   `yaml:"identifierRetentionDays,omitempty" doc:"Days IP, HWID, UUID and SteamID are kept in player history; 0 keeps them forever." min:"0" max:"3650"`
}

// Role is a custom role.
type Role struct {
	Name             string   `yaml:"name" doc:"Role name, unique, case-insensitive." required:"true"`
	Permissions      []string `yaml:"permissions" doc:"Permissions of the role (see docs/config.md for the list)." enum:"perm" required:"true"`
	RequireTwoFactor bool     `yaml:"requireTwoFactor,omitempty" doc:"Holders must log in with a second factor."`
	Adopt            bool     `yaml:"adopt,omitempty" doc:"Take over a role of the same name that was made in the UI (the file becomes its owner)."`
}

// Binding gives a role to a subject over a scope.
type Binding struct {
	Role        string `yaml:"role" doc:"Name of the role: a built-in one, one from this file, or one made in the UI." required:"true"`
	User        string `yaml:"user,omitempty" doc:"User name. Users are not created by the file: a binding for an unknown user waits and is reported."`
	Group       string `yaml:"group,omitempty" doc:"A group of an OIDC provider as provider-id:group-name."`
	DiscordRole string `yaml:"discordRole,omitempty" doc:"A Discord role id of the guild of the Discord provider (the guild id itself means every member)."`
	Scope       Scope  `yaml:"scope" doc:"Which servers the binding covers." required:"true"`
	Adopt       bool   `yaml:"adopt,omitempty" doc:"Take over an identical binding that was made in the UI."`
}

// Scope is the reach of a binding.
type Scope struct {
	Kind    string   `yaml:"kind" doc:"all, servers or tags." enum:"all,servers,tags" required:"true"`
	Servers []string `yaml:"servers,omitempty" doc:"Server names (kind servers)."`
	Tags    []string `yaml:"tags,omitempty" doc:"Tags (kind tags): tags of this file or of servers that exist."`
}

// Provider is a login provider.
type Provider struct {
	ID                  string   `yaml:"id" doc:"Provider id (lower case, digits, dashes); never reused after it was removed. Discord is always discord." required:"true" pattern:"^[a-z][a-z0-9-]{1,23}$"`
	Kind                string   `yaml:"kind" doc:"oidc or discord." enum:"oidc,discord" required:"true"`
	Name                string   `yaml:"name" doc:"Name shown on the login page." required:"true"`
	Enabled             bool     `yaml:"enabled,omitempty" doc:"Whether people can log in with it (needs a public URL)."`
	Issuer              string   `yaml:"issuer,omitempty" doc:"OIDC issuer URL (oidc)." format:"uri"`
	ClientID            string   `yaml:"clientId" doc:"Client id at the provider." required:"true"`
	ClientSecret        string   `yaml:"clientSecret,omitempty" doc:"Only a reference of the form ${ENV_NAME}; a secret written here is refused."`
	ClientSecretFile    string   `yaml:"clientSecretFile,omitempty" doc:"Path of a file that holds the client secret (relative paths are relative to this file)."`
	Scopes              []string `yaml:"scopes,omitempty" doc:"OIDC scopes (default openid profile email)."`
	GroupClaim          string   `yaml:"groupClaim,omitempty" doc:"Claim that holds the groups (default groups)."`
	AllowedEmailDomains []string `yaml:"allowedEmailDomains,omitempty" doc:"Only these e-mail domains may log in (oidc)."`
	GuildID             string   `yaml:"guildId,omitempty" doc:"Discord guild (server) id (discord)." pattern:"^[0-9]{5,25}$"`
	Adopt               bool     `yaml:"adopt,omitempty" doc:"Take over a provider of the same id that was made in the UI."`
}

// ServerTags sets the tags of one server.
type ServerTags struct {
	Server string   `yaml:"server" doc:"Server name. A server that does not exist yet waits and is reported." required:"true"`
	Tags   []string `yaml:"tags" doc:"The tags of the server." required:"true"`
	Adopt  bool     `yaml:"adopt,omitempty" doc:"Take over tags that were set in the UI."`
}

// Pos is a position in the file (1-based).
type Pos struct{ Line, Column int }

// Problem is one thing wrong with a file, with its place.
type Problem struct {
	Line   int    `json:"line"`
	Column int    `json:"column"`
	Path   string `json:"path,omitempty"`
	Code   string `json:"code"`
	// Message is English text for the log and the CLI; the UI shows it as it is (config errors are for hosts).
	Message string `json:"message"`
	Hint    string `json:"hint,omitempty"`
}

// String is the file:line:column form.
func (p Problem) String(file string) string {
	if p.Line == 0 {
		return file + ": " + p.Message
	}
	return fmt.Sprintf("%s:%d:%d: %s", file, p.Line, p.Column, p.Message)
}

// Pos returns the place of a path such as "roles[0].permissions[1]" (the nearest known parent when the path itself
// is not in the file).
func (f *File) Pos(path string) Pos {
	for path != "" {
		if p, ok := f.pos[path]; ok {
			return p
		}
		if i := strings.LastIndexAny(path, ".["); i >= 0 {
			path = path[:i]
		} else {
			path = ""
		}
	}
	return f.pos[""]
}

// KeyPos is the place of the key of a field ("roles[0].name") rather than its value.
func (f *File) KeyPos(path string) Pos {
	if p, ok := f.pos[path+"#key"]; ok {
		return p
	}
	return f.Pos(path)
}

func (f *File) problem(path, code, msg string) Problem {
	p := f.Pos(path)
	return Problem{Line: p.Line, Column: p.Column, Path: path, Code: code, Message: msg}
}

// ---- decoding ----

type decoder struct {
	f     *File
	probs []Problem
}

func (d *decoder) add(n *yaml.Node, path, code, msg, hint string) {
	d.probs = append(d.probs, Problem{Line: n.Line, Column: n.Column, Path: path, Code: code, Message: msg, Hint: hint})
}

var yamlLine = regexp.MustCompile(`line (\d+)`)

// Parse reads and checks a file: syntax, types, unknown fields, and every rule that needs no other state. It
// returns all problems it finds (not just the first). The state-dependent checks (does the user exist, who owns
// the object, would this lock everyone out) are the Engine's.
func Parse(data []byte) (*File, []Problem) {
	f := &File{pos: map[string]Pos{}}
	if len(data) > MaxSize {
		return f, []Problem{{Line: 1, Column: 1, Code: "size", Message: fmt.Sprintf("the file is larger than %d KiB", MaxSize>>10)}}
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var root yaml.Node
	if err := dec.Decode(&root); err != nil {
		if errors.Is(err, io.EOF) {
			return f, []Problem{{Line: 1, Column: 1, Code: "empty", Message: "the file is empty: it needs at least version: 1"}}
		}
		return f, []Problem{syntaxProblem(err)}
	}
	var second yaml.Node
	if err := dec.Decode(&second); err == nil {
		return f, []Problem{{Line: second.Line, Column: second.Column, Code: "yaml", Message: "the file holds more than one YAML document"}}
	}
	if len(root.Content) == 0 {
		return f, []Problem{{Line: 1, Column: 1, Code: "empty", Message: "the file is empty: it needs at least version: 1"}}
	}
	d := &decoder{f: f}
	top := root.Content[0]
	f.pos[""] = Pos{top.Line, top.Column}
	d.decode(top, reflect.ValueOf(f).Elem(), "")
	if len(d.probs) == 0 {
		d.probs = append(d.probs, f.validate()...)
	}
	return f, d.probs
}

func syntaxProblem(err error) Problem {
	msg := strings.TrimPrefix(err.Error(), "yaml: ")
	line := 1
	if m := yamlLine.FindStringSubmatch(msg); m != nil {
		line, _ = strconv.Atoi(m[1])
	}
	return Problem{Line: line, Column: 1, Code: "yaml", Message: "not valid YAML: " + msg}
}
