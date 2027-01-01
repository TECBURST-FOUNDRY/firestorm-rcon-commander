// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Package mfa has the second-factor primitives: TOTP (RFC 6238: HMAC-SHA1, 6 digits, 30 seconds, written here with
// the standard library, no TOTP library), recovery codes and the QR code of the enrolment (made locally).
package mfa

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1" //nolint:gosec // G505: RFC 6238; authenticator apps know nothing else for sure
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/url"
	"strings"
	"time"

	"rsc.io/qr"
)

// Parameters of the codes.
const (
	Period     = 30 // seconds
	Digits     = 6
	SecretSize = 20 // bytes (160 bits)
	window     = 1  // steps accepted before and after the current one
)

// NewSecret returns a random TOTP secret.
func NewSecret() []byte {
	b := make([]byte, SecretSize)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}

// Base32 is the secret as an authenticator app takes it (no padding).
func Base32(secret []byte) string {
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(secret)
}

// Step is the time step of t.
func Step(t time.Time) int64 { return t.Unix() / Period }

func codeAt(secret []byte, step int64) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(step)) //nolint:gosec // G115: 30 second steps since 1970, never negative
	m := hmac.New(sha1.New, secret)
	m.Write(msg[:])
	sum := m.Sum(nil)
	off := sum[len(sum)-1] & 0xf
	v := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	return fmt.Sprintf("%0*d", Digits, v%1000000)
}

// Code is the code valid at t.
func Code(secret []byte, t time.Time) string { return codeAt(secret, Step(t)) }

// Match checks a typed code against the steps around now. A code is accepted
// only for a step newer than lastStep (the last step used for this secret): a
// code works once, and an older step cannot be used after a newer one. The
// caller stores the returned step atomically (compare-and-set on lastStep), so
// two parallel requests cannot both use the same code.
func Match(secret []byte, code string, now time.Time, lastStep int64) (step int64, ok bool) {
	if len(code) != Digits {
		return 0, false
	}
	for i := 0; i < len(code); i++ {
		if code[i] < '0' || code[i] > '9' {
			return 0, false
		}
	}
	cur := Step(now)
	found := int64(-1)
	for s := cur - window; s <= cur+window; s++ { // all steps are compared, so the time does not tell which matched
		if subtle.ConstantTimeCompare([]byte(codeAt(secret, s)), []byte(code)) == 1 && s > lastStep {
			found = s
		}
	}
	return found, found >= 0
}

// URI is the otpauth:// address that authenticator apps read from the QR code.
func URI(issuer, account string, secret []byte) string {
	q := url.Values{"secret": {Base32(secret)}, "issuer": {issuer}, "algorithm": {"SHA1"}, "digits": {"6"}, "period": {"30"}}
	label := (&url.URL{Path: issuer + ":" + account}).EscapedPath()
	return "otpauth://totp/" + label + "?" + q.Encode()
}

// QRDataURL draws text as a QR code PNG and returns it as a data: URL (the CSP allows img-src data:).
func QRDataURL(text string) (string, error) {
	c, err := qr.Encode(text, qr.M)
	if err != nil {
		return "", err
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(c.PNG()), nil
}

// ---- recovery codes ----

// RecoveryCount is the number of codes made at a time.
const RecoveryCount = 10

const recoveryAlphabet = "abcdefghjkmnpqrstuvwxyz23456789" // no look-alikes (i, l, o, 0, 1)

// NewRecoveryCodes returns 10 codes of the form xxxx-xxxx-xxxx (12 characters of 31, about 59 bits each).
func NewRecoveryCodes() []string {
	out := make([]string, RecoveryCount)
	for i := range out {
		raw := make([]byte, 12)
		if _, err := rand.Read(raw); err != nil {
			panic(err)
		}
		var b strings.Builder
		for j, c := range raw {
			if j > 0 && j%4 == 0 {
				b.WriteByte('-')
			}
			b.WriteByte(recoveryAlphabet[int(c)%len(recoveryAlphabet)])
		}
		out[i] = b.String()
	}
	return out
}

// NormalizeRecovery turns what a person typed (any case, spaces or dashes or none) into the stored form.
func NormalizeRecovery(in string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(in) {
		if r != '-' && r != ' ' {
			b.WriteRune(r)
		}
	}
	s := b.String()
	if len(s) != 12 {
		return ""
	}
	return s[:4] + "-" + s[4:8] + "-" + s[8:]
}

// HashCode is what is stored of a recovery code: an HMAC under the key of the mfa key file, so a stolen database alone
// does not let anyone test guesses offline.
func HashCode(key []byte, code string) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte("recovery\x00" + code))
	return hex.EncodeToString(m.Sum(nil))
}
