// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Package privacy turns identifiers (IP, HWID, UUID, SteamID) into opaque
// keys for principals who may not see them. A key is a keyed hash of the
// kind and the value, so the same person's aliases still group together and
// "HWID known" can be shown, but nobody can read or guess a value from it.
package privacy

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/keyfile"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
)

// KeyFile is the name of the key file in the data directory.
const KeyFile = "identifier-key"

// Identifier kinds (the JSON names of the fields).
const (
	KindIP    = "ip"
	KindHWID  = "hwid"
	KindUUID  = "uuid"
	KindSteam = "steamId"
)

// Keys are the opaque keys of one person's identifiers; an empty key means
// the identifier is unknown.
type Keys struct {
	IP      string `json:"ip,omitempty"`
	HWID    string `json:"hwid,omitempty"`
	UUID    string `json:"uuid,omitempty"`
	SteamID string `json:"steamId,omitempty"`
}

// Keyer computes keys.
type Keyer struct{ key []byte }

// NewKeyer loads the key from <dir>/identifier-key or creates it (mode 0600).
func NewKeyer(dir string) (*Keyer, error) {
	b, err := keyfile.Load(dir, KeyFile)
	if err != nil {
		return nil, err
	}
	return &Keyer{key: b}, nil
}

// NewKeyerFromSecret builds a keyer from a fixed secret (tests).
func NewKeyerFromSecret(secret string) *Keyer {
	h := sha256.Sum256([]byte(secret))
	return &Keyer{key: h[:]}
}

func norm(v string) string { return strings.ToLower(strings.TrimSpace(v)) }

// Key returns the opaque key of a value of a kind ("" for an empty value).
func (k *Keyer) Key(kind, value string) string {
	v := norm(value)
	if v == "" {
		return ""
	}
	m := hmac.New(sha256.New, k.key)
	m.Write([]byte(kind))
	m.Write([]byte{0})
	m.Write([]byte(v))
	return "k_" + hex.EncodeToString(m.Sum(nil)[:8])
}

// authorPurpose separates the author keys of chat moderation from every other key made here: they are made from a
// key of their own, so the keys the API shows (Key) and these never meet, and the service that holds them cannot
// look a person up in the panel's views or the other way round.
const authorPurpose = "chat-author-v1"

// AuthorKey returns the lasting pseudonym of one identifier of a person (kind: KindUUID, KindHWID or KindSteam) for the
// chat moderation service: "k_" and 32 hex digits, "" for an empty value. It differs from Key of the same value.
func (k *Keyer) AuthorKey(kind, value string) string {
	v := norm(value)
	if v == "" {
		return ""
	}
	p := hmac.New(sha256.New, k.key)
	p.Write([]byte(authorPurpose))
	m := hmac.New(sha256.New, p.Sum(nil))
	m.Write([]byte(kind))
	m.Write([]byte{0})
	m.Write([]byte(v))
	return "k_" + hex.EncodeToString(m.Sum(nil)[:16])
}

// AuthorKeys returns the keys that stand for one person: the one of the UUID and the one of the SteamID where they are
// known, at most two. The key of the hardware id is made only for a person who has neither: a hardware id is text the client
// sends, so two people can show the same one, and a key that stood beside a UUID or SteamID would join them (the people of a
// request are told apart by their keys, and an erasure follows the keys that stand beside each other). Never the IP address,
// which people share. Nothing when the person has none of the three: such a person could never be found again, so nothing
// about them is sent.
func (k *Keyer) AuthorKeys(uuid, hwid, steam string) []string {
	var out []string
	if key := k.AuthorKey(KindUUID, uuid); key != "" {
		out = append(out, key)
	}
	if key := k.AuthorKey(KindSteam, steam); key != "" {
		out = append(out, key)
	}
	if len(out) == 0 {
		if key := k.AuthorKey(KindHWID, hwid); key != "" {
			out = append(out, key)
		}
	}
	return out
}

// KeysOf computes the keys of one set of values.
func (k *Keyer) KeysOf(ip, hwid, uuid, steam string) *Keys {
	out := &Keys{IP: k.Key(KindIP, ip), HWID: k.Key(KindHWID, hwid), UUID: k.Key(KindUUID, uuid), SteamID: k.Key(KindSteam, steam)}
	if *out == (Keys{}) {
		return nil
	}
	return out
}

var (
	ipv4Re  = regexp.MustCompile(`(?:\d{1,3}\.){3}\d{1,3}`)
	steamRe = regexp.MustCompile(`\b0x[0-9A-Fa-f]{8,}\b`)
	// SteamID64 in decimal (individual accounts run from 76561197960265728 to 76561202255233023), in hex with or without 0x (0110000100000000 + account id), and the
	// STEAM_0:1:n and [U:1:n] spellings
	steam64 = regexp.MustCompile(`\b76561(?:19[7-9]|20[0-2])\d{9}\b|\b0?1100001[0-9A-Fa-f]{8}\b|\bSTEAM_[0-5]:[01]:\d+|\[U:1:\d+\]`)
	hexRe   = regexp.MustCompile(`\b[g-zG-Z]?[0-9A-Fa-f]{20,}\b`)
	mHWIDRe = regexp.MustCompile(`\b[mM][0-9A-Fa-f]{16}\b`)
	idRe    = regexp.MustCompile(`\b[0-9A-Fa-f]{6,}(?:-[0-9A-Fa-f]{3,}){2,}\b`)
	v6Re    = regexp.MustCompile(`[0-9A-Fa-f:.]{3,}`)
)

// versionWords before a dotted number say it is a version, not an address.
var versionWords = map[string]bool{"v": true, "ver": true, "version": true, "build": true, "patch": true, "release": true, "rev": true, "revision": true}

// tag is what replaces an identifier in free text. It carries no key: a key
// computed from text anyone can write (chat, a player name, a console
// command) would let them confirm a guessed value against a player's key.
func (k *Keyer) tag(kind, _ string) string { return fmt.Sprintf("[%s]", kind) }

// RedactLine replaces identifiers in a raw game log line (fields joined by
// " | ") with key-less tags like "[ip]". Known field layouts are handled by
// key word (from, hwid, UUID); everything left over is caught by patterns, so
// a line of a shape nobody foresaw still loses addresses and ids.
func (k *Keyer) RedactLine(text string) string {
	f := strings.Split(text, " | ")
	for i := 0; i+1 < len(f); i++ {
		v := f[i+1]
		if strings.TrimSpace(v) == "" {
			continue
		}
		switch f[i] {
		case "from":
			f[i+1] = k.tag(KindIP, v)
		case "hwid", "HWID":
			if rest, ok := strings.CutPrefix(v, "steamid "); ok {
				f[i+1] = "steamid " + k.tag(KindSteam, rest)
			} else {
				f[i+1] = k.tag(KindHWID, v)
			}
		case "UUID":
			f[i+1] = k.tag(KindUUID, v)
		case "steamid", "steamId", "SteamID":
			f[i+1] = k.tag(KindSteam, v)
		}
	}
	s := strings.Join(f, " | ")
	s = redactIPv6(s, k.tag(KindIP, ""))
	s = replaceIPv4(s, k.tag(KindIP, ""))
	s = steamRe.ReplaceAllStringFunc(s, func(m string) string { return k.tag(KindSteam, m) })
	s = steam64.ReplaceAllStringFunc(s, func(m string) string { return k.tag(KindSteam, m) })
	s = idRe.ReplaceAllStringFunc(s, func(m string) string { return k.tag(KindHWID, m) })
	s = mHWIDRe.ReplaceAllStringFunc(s, func(m string) string { return k.tag(KindHWID, m) })
	s = hexRe.ReplaceAllStringFunc(s, func(m string) string {
		if !hasDigitAndLetter(m) { // a word like "deadbeef..." is not a hash
			return m
		}
		return k.tag(KindHWID, m)
	})
	return s
}

// RedactText is RedactLine for code that has no keyer: the tags carry no key, so none is needed.
func RedactText(text string) string { return (&Keyer{}).RedactLine(text) }

func isWordByte(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_'
}

// redactIPv6 replaces IPv6 addresses in s. "::" and ":" belong to C++ scopes and times as much as to addresses, so
// an address needs at least three colons; with only two ("2600::1") it needs a "::", a digit and no letter or
// digit next to it ("Vec3::Zero" is no address). Punctuation around it ("2001:db8::1.", "ip:2001:db8::1") is not
// part of it.
func redactIPv6(s, tag string) string {
	var b strings.Builder
	last := 0
	for _, loc := range v6Re.FindAllStringIndex(s, -1) {
		m := s[loc[0]:loc[1]]
		lead := len(m) - len(strings.TrimLeft(m, ".:"))
		for _, c := range []struct{ from, to int }{{0, len(m)}, {0, len(strings.TrimRight(m, ".:"))}, {lead, len(m)}, {lead, len(strings.TrimRight(m, ".:"))}} {
			if c.to <= c.from {
				continue
			}
			addr := m[c.from:c.to]
			a, err := netip.ParseAddr(addr)
			if err != nil || !a.Is6() {
				continue
			}
			switch n := strings.Count(addr, ":"); {
			case n >= 3:
			case n == 2 && strings.Contains(addr, "::") && strings.ContainsAny(addr, "0123456789"):
				start, end := loc[0]+c.from, loc[0]+c.to
				if start > 0 && isWordByte(s[start-1]) || end < len(s) && isWordByte(s[end]) {
					continue
				}
			default:
				continue
			}
			b.WriteString(s[last : loc[0]+c.from])
			b.WriteString(tag)
			last = loc[0] + c.to
			break
		}
	}
	b.WriteString(s[last:])
	return b.String()
}

func hasDigitAndLetter(m string) bool {
	d, l := false, false
	for _, c := range m {
		if c >= '0' && c <= '9' {
			d = true
		} else {
			l = true
		}
	}
	return d && l
}

// replaceIPv4 replaces dotted quads in s: not inside a longer number, and not
// after a version word ("patch 1.0.0.12", "v5.0.0.1", "build: 4.2.1.0").
func replaceIPv4(s, tag string) string {
	var b strings.Builder
	last := 0
	for _, loc := range ipv4Re.FindAllStringIndex(s, -1) {
		m := s[loc[0]:loc[1]]
		if !isIPv4(m) || loc[0] > 0 && (s[loc[0]-1] >= '0' && s[loc[0]-1] <= '9' || dotAfterDigit(s, loc[0])) ||
			loc[1] < len(s) && s[loc[1]] >= '0' && s[loc[1]] <= '9' ||
			versionWords[strings.ToLower(wordBefore(s, loc[0]))] {
			continue
		}
		b.WriteString(s[last:loc[0]])
		b.WriteString(tag)
		last = loc[1]
	}
	b.WriteString(s[last:])
	return b.String()
}

// wordBefore returns the run of letters directly before i, after any whitespace, ':', '#' and '=' between them.
// It reads backwards from i and stops at the word (at most as long as the longest version word, longer is none
// of them), so its cost does not depend on the text before: a regexp anchored at the end of s[:i] scanned all of it
// for every address.
func wordBefore(s string, i int) string {
	j := i
	for j > 0 && (s[j-1] == ' ' || s[j-1] == '\t' || s[j-1] == '\n' || s[j-1] == '\r' || s[j-1] == '\f' || s[j-1] == ':' || s[j-1] == '#' || s[j-1] == '=') {
		j--
	}
	k := j
	for k > 0 && j-k <= maxVersionWord && (s[k-1] >= 'a' && s[k-1] <= 'z' || s[k-1] >= 'A' && s[k-1] <= 'Z') {
		k--
	}
	if j-k > maxVersionWord {
		return ""
	}
	return s[k:j]
}

// maxVersionWord is the length of the longest entry of versionWords.
const maxVersionWord = len("revision")

// dotAfterDigit says whether the address at i sits behind a dot that closes a number ("1.2.3.4.5"): a version or a
// longer dotted chain. After a run of dots or a word ("connecting...", "host.") it is an address.
func dotAfterDigit(s string, i int) bool {
	if s[i-1] != '.' {
		return false
	}
	j := i - 1
	for j > 0 && s[j-1] == '.' {
		j--
	}
	return j == i-1 && j > 0 && s[j-1] >= '0' && s[j-1] <= '9'
}

// isIPv4 accepts four decimal octets of at most 255, leading zeros included
// (netip.ParseAddr refuses them, a game log may still print them).
func isIPv4(m string) bool {
	parts := strings.Split(m, ".")
	if len(parts) != 4 {
		return false
	}
	for _, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n > 255 {
			return false
		}
	}
	return true
}
