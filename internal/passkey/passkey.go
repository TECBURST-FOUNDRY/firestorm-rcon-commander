// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Package passkey is the WebAuthn side of the second factor and of the passwordless sign-in (go-webauthn). The
// relying party ID and the origin come from -public-url; user verification is required, attestation is "none", the
// sign counter is checked (a counter that does not grow is refused), and every passkey is a discoverable credential.
package passkey

import (
	"bytes"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"strings"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
)

// Errors.
var (
	// ErrUnavailable: there is no usable public URL (none set, or an IP address: a relying party ID must be a name).
	ErrUnavailable = errors.New("passkey: needs -public-url with a host name")
	// ErrCloned: the sign counter did not grow, so the passkey may have been copied.
	ErrCloned = errors.New("passkey: sign counter did not grow")
	// ErrUnknown: no passkey for this credential and user handle.
	ErrUnknown = errors.New("passkey: unknown credential")
)

// Service builds ceremonies for one relying party.
type Service struct {
	wa     *webauthn.WebAuthn
	RPID   string
	Origin string
}

// New makes the service for a public URL (https, or http on a loopback name such as localhost; host only).
func New(publicURL, displayName string) (*Service, error) {
	u, err := url.Parse(publicURL)
	if err != nil || u.Host == "" || u.Hostname() == "" {
		return nil, ErrUnavailable
	}
	host := strings.ToLower(u.Hostname())
	if _, err := netip.ParseAddr(host); err == nil { // an IP literal is no relying party ID
		return nil, ErrUnavailable
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && (host == "localhost" || strings.HasSuffix(host, ".localhost"))) {
		return nil, ErrUnavailable
	}
	origin := u.Scheme + "://" + u.Host
	wa, err := webauthn.New(&webauthn.Config{
		RPID: host, RPDisplayName: displayName, RPOrigins: []string{origin},
		AttestationPreference: protocol.PreferNoAttestation,
		AuthenticatorSelection: protocol.AuthenticatorSelection{
			RequireResidentKey: protocol.ResidentKeyRequired(), ResidentKey: protocol.ResidentKeyRequirementRequired,
			UserVerification: protocol.VerificationRequired,
		},
	})
	if err != nil {
		return nil, ErrUnavailable
	}
	return &Service{wa: wa, RPID: host, Origin: origin}, nil
}

// Account is who a ceremony is for. The user handle is the account id (random, no personal data).
type Account struct{ ID, Name, Display string }

type user struct {
	a     Account
	creds []webauthn.Credential
}

func (u *user) WebAuthnID() []byte                         { return []byte(u.a.ID) }
func (u *user) WebAuthnName() string                       { return u.a.Name }
func (u *user) WebAuthnDisplayName() string                { return u.a.Display }
func (u *user) WebAuthnCredentials() []webauthn.Credential { return u.creds }

// Session is the state of a ceremony that the server keeps between begin and finish (it holds the challenge).
type Session = webauthn.SessionData

// BeginRegistration starts adding a passkey: options for navigator.credentials.create.
func (s *Service) BeginRegistration(a Account, creds []webauthn.Credential) (*protocol.CredentialCreation, *Session, error) {
	return s.wa.BeginRegistration(&user{a, creds},
		webauthn.WithConveyancePreference(protocol.PreferNoAttestation),
		webauthn.WithExclusions(webauthn.Credentials(creds).CredentialDescriptors()))
}

// FinishRegistration checks the browser's answer (the body of r) and returns the new credential.
func (s *Service) FinishRegistration(a Account, creds []webauthn.Credential, sd Session, r *http.Request) (*webauthn.Credential, error) {
	return s.wa.FinishRegistration(&user{a, creds}, sd, r)
}

// BeginLogin starts a second-factor check of a known account.
func (s *Service) BeginLogin(a Account, creds []webauthn.Credential) (*protocol.CredentialAssertion, *Session, error) {
	return s.wa.BeginLogin(&user{a, creds}, webauthn.WithUserVerification(protocol.VerificationRequired))
}

// FinishLogin checks the assertion (the body of r). A sign counter that did not grow is refused.
func (s *Service) FinishLogin(a Account, creds []webauthn.Credential, sd Session, r *http.Request) (*webauthn.Credential, error) {
	c, err := s.wa.FinishLogin(&user{a, creds}, sd, r)
	if err != nil {
		return nil, err
	}
	if c.Authenticator.CloneWarning {
		return nil, ErrCloned
	}
	return c, nil
}

// BeginDiscoverable starts a passwordless sign-in: the passkey says which account it belongs to.
func (s *Service) BeginDiscoverable() (*protocol.CredentialAssertion, *Session, error) {
	return s.wa.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
}

// Lookup finds the account and credentials a credential id and user handle belong to.
type Lookup func(credID, userHandle []byte) (Account, []webauthn.Credential, error)

// FinishDiscoverable checks a passwordless assertion; the lookup decides who it is (by credential id; the user
// handle must be that account's).
func (s *Service) FinishDiscoverable(find Lookup, sd Session, r *http.Request) (Account, *webauthn.Credential, error) {
	var who Account
	u, c, err := s.wa.FinishPasskeyLogin(func(rawID, handle []byte) (webauthn.User, error) {
		a, creds, err := find(rawID, handle)
		if err != nil {
			return nil, err
		}
		if !bytes.Equal([]byte(a.ID), handle) {
			return nil, ErrUnknown
		}
		who = a
		return &user{a, creds}, nil
	}, sd, r)
	if err != nil {
		return Account{}, nil, err
	}
	_ = u
	if c.Authenticator.CloneWarning {
		return Account{}, nil, ErrCloned
	}
	return who, c, nil
}
