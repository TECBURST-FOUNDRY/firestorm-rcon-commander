// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package chatmod

import (
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"strings"
)

// The settings of chat moderation are rows of the settings table, written through the UI only (never the config file).
const (
	// SettingKey holds {"enabled": bool, "url": string}.
	SettingKey = "chat_moderation"
	// KeySetting holds the key of the service, sealed.
	KeySetting = "chat_moderation_key_enc"
	// ClientSetting holds the name the service gave at the first success (GET /v1/status): the checks belong to it.
	ClientSetting = "chat_moderation_client"
	// UsedSetting holds the origin of the service a check was last sent to: the lasting mark that a service holds something.
	UsedSetting = "chat_moderation_used"
	// ReviewedSetting holds the origin a verdict was last delivered to (reviewed messages stay there); "" once the
	// operator chose a new service.
	ReviewedSetting = "chat_moderation_reviewed"
	// KeyAAD binds the sealed key to this row and field, so it cannot be moved to another.
	KeyAAD = "setting:" + KeySetting
)

// Settings are what the operator chose.
type Settings struct {
	Enabled bool   `json:"enabled"`
	URL     string `json:"url"`
}

// Address is the address of the service, as stored.
func (s Settings) Address() string { return s.URL }

// The reasons a save is refused.
var (
	// ErrURL: the address is no https address, or http to this computer only; no user name, query or fragment.
	ErrURL = errors.New("chatmod: the address must be https (http only to this computer) without user name, query or fragment")
	// ErrKeyNeeded: the address changes its origin (or there was none), and a stored key never goes to a new host: the key
	// must come in the same request.
	ErrKeyNeeded = errors.New("chatmod: a new address needs the key in the same request")
	// ErrDeletionsPending: deletions have not reached the service yet. They would "succeed" at another service that never
	// knew the person, so the address, the key and the name of the service stay.
	ErrDeletionsPending = errors.New("chatmod: deletions are still outstanding")
	// ErrServiceInUse: the address moves to another origin while the service holds checks or reviewed messages that stay there.
	// The operator confirms with NewService.
	ErrServiceInUse = errors.New("chatmod: the service holds checks or reviewed messages that stay there")
	// ErrOff: a check that was given up is not sent again while the feature is off, so a verdict on it is refused.
	ErrOff = errors.New("chatmod: switched off")
	// ErrIncomplete: it cannot be switched on without address and key.
	ErrIncomplete = errors.New("chatmod: address and key are needed")
)

// ParseURL checks the address of the service: https, or http to this computer (the name localhost or a loopback address); no
// user name, no query, no fragment. A path stays (a service behind a prefix); a slash at its end goes.
func ParseURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsAny(raw, "?#") || strings.ContainsAny(raw, " \t\r\n\\") {
		return nil, ErrURL
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return nil, ErrURL
	}
	host := u.Hostname()
	if host == "" {
		return nil, ErrURL
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
	case "http":
		if !loopback(host) {
			return nil, ErrURL
		}
	default:
		return nil, ErrURL
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return u, nil
}

func loopback(host string) bool {
	// only the literal name: a subdomain of localhost is resolved by the resolver of the system, which may send it anywhere
	if strings.EqualFold(host, "localhost") {
		return true
	}
	a, err := netip.ParseAddr(host)
	return err == nil && a.Unmap().IsLoopback()
}

// Origin is scheme, host and port of an address, in one spelling (host in lower case, the port of the scheme made
// explicit): two addresses with the same origin reach the same server.
func Origin(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = "443"
		if u.Scheme == "http" {
			port = "80"
		}
	}
	return u.Scheme + "://" + net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}

// originOf is Origin of an address text; "" for no or a bad address.
func originOf(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := ParseURL(raw)
	if err != nil {
		return ""
	}
	return Origin(u)
}

func encodeSettings(s Settings) string {
	b, _ := json.Marshal(s)
	return string(b)
}
