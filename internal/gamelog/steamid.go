// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package gamelog

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// steamBase is the SteamID64 of account number 0 of an individual account (0x0110000100000000).
const steamBase uint64 = 0x0110000100000000

var (
	steamDecimalRe = regexp.MustCompile(`^[0-9]{17,20}$`)
	steamLegacyRe  = regexp.MustCompile(`^(?i)STEAM_[0-5]:([01]):([0-9]{1,10})$`)
	steamU1Re      = regexp.MustCompile(`^\[U:1:([0-9]{1,10})\]$`)
)

// NormalizeSteamID turns what a person types, a decimal SteamID64, 0x0110..., STEAM_x:y:z or [U:1:n], into the form the
// game writes in its log and the history keeps: 0x and 16 hexadecimal digits (0x0110000100ABCDEF). ok is false for
// anything else, and for a number that is no individual account.
func NormalizeSteamID(s string) (string, bool) {
	s = strings.TrimSpace(s)
	var v uint64
	var err error
	switch {
	case steamU1Re.MatchString(s):
		n, e := strconv.ParseUint(steamU1Re.FindStringSubmatch(s)[1], 10, 32)
		v, err = steamBase+n, e
	case steamLegacyRe.MatchString(s):
		m := steamLegacyRe.FindStringSubmatch(s)
		y, _ := strconv.ParseUint(m[1], 10, 32)
		z, e := strconv.ParseUint(m[2], 10, 32)
		v, err = steamBase+z*2+y, e
	case steamIDRe.MatchString(s):
		v, err = strconv.ParseUint(s[2:], 16, 64)
	case steamDecimalRe.MatchString(s):
		v, err = strconv.ParseUint(s, 10, 64)
	default:
		return "", false
	}
	if err != nil || v < steamBase || v > steamBase+0xFFFFFFFF {
		return "", false
	}
	return fmt.Sprintf("0x%016X", v), true
}
