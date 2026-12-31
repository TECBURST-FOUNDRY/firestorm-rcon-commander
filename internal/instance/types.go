// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package instance

import (
	"slices"
	"strings"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/bans"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/privacy"
)

// Config is the stored configuration of one server.
type Config struct {
	ID                  string
	Name                string
	Host                string
	RconPort            int
	GamePort            *int
	Password            string
	PasswordUnreadable  bool // a password is stored, but it cannot be opened (Password is "")
	PasswordFile        string
	Runtime             string
	Unit                string
	UserUnit            bool
	UpdateCommand       string
	AutoUpdateWhenEmpty bool
	Tags                []string
	// TagsManaged: the config file owns the tags.
	TagsManaged bool
	// TagSince says when the server got a tag, for those it got while the commander runs (TagsSince). Not stored: a
	// tag that is missing here was there before.
	TagSince map[string]time.Time
}

// TagsSince is Config.TagSince of a server that had the config old and has these tags from now on.
func TagsSince(old Config, tags []string, now time.Time) map[string]time.Time {
	had := map[string]bool{}
	for _, t := range old.Tags {
		had[t] = true
	}
	since := map[string]time.Time{}
	for _, t := range tags {
		if !had[t] {
			since[t] = now
		} else if at, ok := old.TagSince[t]; ok {
			since[t] = at
		}
	}
	return since
}

// reachedSince is when a ban began to reach the server: when it was made or, for a ban on tags, when the server got
// the first of them that it has. In whole seconds, as the times of bans and sessions are stored.
func (c Config) reachedSince(b *bans.Ban) time.Time {
	if b.Reach != bans.ReachTags {
		return b.CreatedAt
	}
	var first time.Time
	for _, t := range c.Tags {
		if !slices.Contains(b.Tags, t) {
			continue
		}
		at, ok := c.TagSince[t]
		if !ok {
			return b.CreatedAt
		}
		if first.IsZero() || at.Before(first) {
			first = at
		}
	}
	if first = first.Truncate(time.Second); first.After(b.CreatedAt) {
		return first
	}
	return b.CreatedAt
}

// SameConnection reports whether two configs reach the server the same way.
func (c Config) SameConnection(o Config) bool {
	return strings.EqualFold(c.Host, o.Host) && c.RconPort == o.RconPort && c.Password == o.Password && c.PasswordFile == o.PasswordFile
}

// PendingAction is a queued restart or update.
type PendingAction struct {
	Kind  string    `json:"kind"` // restart | update
	When  string    `json:"when"` // empty
	Since time.Time `json:"since"`
}

// Summary is the cached list entry (api.md ServerSummary).
type Summary struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	ServerName string `json:"serverName"`
	State      string `json:"state"`
	Host       string `json:"host"`
	RconPort   int    `json:"rconPort"`
	GamePort   *int   `json:"gamePort"`
	Map        string `json:"map"`
	Players    int    `json:"players"`
	// PlayersKnown: the game has sent its player list since it came online. Without it Players is 0 and says nothing.
	PlayersKnown    bool           `json:"playersKnown"`
	MaxPlayers      int            `json:"maxPlayers"`
	Bots            int            `json:"bots"`
	Build           *int           `json:"build"`
	VersionName     string         `json:"versionName"`
	UpdateAvailable bool           `json:"updateAvailable"`
	Service         string         `json:"service"`
	Runtime         string         `json:"runtime"`
	Pending         *PendingAction `json:"pending"`
	Tags            []string       `json:"tags"`
	// TagsManaged: the config file owns the tags (read-only in the UI).
	TagsManaged bool `json:"tagsManaged"`
	// UpdateCommandSet: there is an update command. The command itself is only in the detail, for who may see it.
	UpdateCommandSet bool `json:"updateCommandSet"`
}

// Player is one row of the player list (api.md Player).
type Player struct {
	ID       string     `json:"id"`
	Name     string     `json:"name"`
	Team     string     `json:"team"`
	Ping     int        `json:"ping"`
	Score    int        `json:"score"`
	Kills    int        `json:"kills"`
	Deaths   int        `json:"deaths"`
	Credits  int        `json:"credits"`
	Admin    bool       `json:"admin"`
	Muted    bool       `json:"muted"`
	Bot      bool       `json:"bot"`
	IP       string     `json:"ip"`
	HWID     string     `json:"hwid"`
	SteamID  string     `json:"steamId"`
	UUID     string     `json:"uuid"`
	JoinedAt *time.Time `json:"joinedAt"`
	// Keys are the opaque keys of the identifiers, sent instead of the
	// values to principals without players.view_identifiers.
	Keys *privacy.Keys `json:"keys,omitempty"`
}

// Redacted replaces the identifier values with their opaque keys.
func (p Player) Redacted(k *privacy.Keyer) Player {
	p.Keys = k.KeysOf(p.IP, p.HWID, p.UUID, p.SteamID)
	p.IP, p.HWID, p.UUID, p.SteamID = "", "", "", ""
	return p
}

// ServerConfig is the config the API returns (no password).
type ServerConfig struct {
	Name                string   `json:"name"`
	Host                string   `json:"host"`
	RconPort            int      `json:"rconPort"`
	GamePort            *int     `json:"gamePort"`
	PasswordSet         bool     `json:"passwordSet"`
	Runtime             string   `json:"runtime"`
	Unit                string   `json:"unit"`
	UserUnit            bool     `json:"userUnit"`
	UpdateCommand       string   `json:"updateCommand"`
	UpdateCommandSet    bool     `json:"updateCommandSet"` // true when there is one, even if UpdateCommand is hidden
	AutoUpdateWhenEmpty bool     `json:"autoUpdateWhenEmpty"`
	Tags                []string `json:"tags"`
}

// Detail is Summary plus live state (api.md ServerDetail).
type Detail struct {
	Summary
	Game       map[string]string `json:"game"`
	Info       map[string]string `json:"info"`
	Rotation   []string          `json:"rotation"`
	PlayerList []Player          `json:"playerList"`
	Config     ServerConfig      `json:"config"`
}

// WithoutUpdateCommand hides the update command (a program the host runs).
func (d Detail) WithoutUpdateCommand() Detail {
	d.Config.UpdateCommand = ""
	return d
}

// Redacted returns the detail without identifier values.
func (d Detail) Redacted(k *privacy.Keyer) Detail {
	pl := make([]Player, len(d.PlayerList))
	for n, p := range d.PlayerList {
		pl[n] = p.Redacted(k)
	}
	d.PlayerList = pl
	return d
}

// LogLine is one line of the per-server log ring.
type LogLine struct {
	Seq   int64     `json:"seq"`
	TS    time.Time `json:"ts"`
	Kind  string    `json:"kind"`
	Text  string    `json:"text"`
	Actor string    `json:"actor,omitempty"` // user behind a panel line
}

// Redacted returns the line with identifiers replaced.
func (l LogLine) Redacted(k *privacy.Keyer) LogLine {
	l.Text = k.RedactLine(l.Text)
	return l
}
