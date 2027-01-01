// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package idp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"time"

	"golang.org/x/oauth2"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

// Discord's OAuth2 endpoints (docs: developers/topics/oauth2). The scopes are
// identify (who) and guilds.members.read (the member's roles in one guild); no
// bot is needed.
const (
	defaultDiscordAuth  = "https://discord.com/oauth2/authorize"
	defaultDiscordToken = "https://discord.com/api/oauth2/token" //nolint:gosec // G101: an address, not a token
	defaultDiscordAPI   = "https://discord.com/api/v10"
	maxBody             = 1 << 20
)

// DiscordScopes are the scopes asked for.
var DiscordScopes = []string{"identify", "guilds.members.read"}

func orDefault(v, d string) string {
	if v != "" {
		return v
	}
	return d
}

func (s *Service) discordConfig(p Provider) (*oauth2.Config, error) {
	secret, err := s.secret(p.ID)
	if err != nil {
		return nil, ErrProvider
	}
	return &oauth2.Config{ClientID: p.Config.ClientID, ClientSecret: secret, RedirectURL: s.RedirectURI(p.ID), Scopes: DiscordScopes,
		Endpoint: oauth2.Endpoint{AuthURL: orDefault(s.DiscordAuthURL, defaultDiscordAuth), TokenURL: orDefault(s.DiscordTokenURL, defaultDiscordToken), AuthStyle: oauth2.AuthStyleInHeader}}, nil
}

func (s *Service) discordAuthURL(p Provider, f Flow) (string, error) {
	cfg, err := s.discordConfig(p)
	if err != nil {
		return "", err
	}
	opts := []oauth2.AuthCodeOption{oauth2.S256ChallengeOption(f.Verifier)}
	if f.ReauthSID != "" { // Discord has no max_age: the consent screen asks the person again
		opts = append(opts, oauth2.SetAuthURLParam("prompt", "consent"))
	}
	return cfg.AuthCodeURL(f.State, opts...), nil
}

func (s *Service) discordGet(ctx context.Context, tok *oauth2.Token, path string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, orDefault(s.DiscordAPIURL, defaultDiscordAPI)+path, nil)
	if err != nil {
		return 0, nil, ErrProvider
	}
	req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	req.Header.Set("Accept", "application/json")
	resp, err := s.httpClient(orDefault(s.DiscordAPIURL, defaultDiscordAPI)).Do(req)
	if err != nil {
		return 0, nil, ErrProvider
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return 0, nil, ErrProvider
	}
	return resp.StatusCode, b, nil
}

// discordMember reads the user and the member's roles in the configured guild.
// A user who is not in the guild (404) is ErrNotInGuild; 401 and 403 say the
// token is no longer good (ErrRevoked); anything else is a provider error.
func (s *Service) discordMember(ctx context.Context, p Provider, tok *oauth2.Token) (Identity, error) {
	code, body, err := s.discordGet(ctx, tok, "/users/@me")
	if err != nil {
		return Identity{}, err
	}
	switch {
	case code == http.StatusUnauthorized || code == http.StatusForbidden:
		return Identity{}, ErrRevoked
	case code != http.StatusOK:
		return Identity{}, ErrProvider
	}
	var u struct {
		ID         string `json:"id"`
		Username   string `json:"username"`
		GlobalName string `json:"global_name"`
	}
	if json.Unmarshal(body, &u) != nil || !snowflake.MatchString(u.ID) {
		return Identity{}, ErrProvider
	}
	code, body, err = s.discordGet(ctx, tok, "/users/@me/guilds/"+url.PathEscape(p.Config.GuildID)+"/member")
	if err != nil {
		return Identity{}, err
	}
	switch {
	case code == http.StatusNotFound:
		return Identity{Subject: u.ID}, ErrNotInGuild
	case code == http.StatusUnauthorized || code == http.StatusForbidden:
		return Identity{}, ErrRevoked
	case code != http.StatusOK:
		return Identity{}, ErrProvider
	}
	var m struct {
		Roles   []string `json:"roles"`
		Pending bool     `json:"pending"`
	}
	if json.Unmarshal(body, &m) != nil {
		return Identity{}, ErrProvider
	}
	if m.Pending { // still in membership screening: not yet a member for the guild's own rules
		return Identity{Subject: u.ID}, ErrNotInGuild
	}
	id := Identity{Subject: u.ID, Name: u.GlobalName}
	if id.Name == "" {
		id.Name = u.Username
	}
	// the guild id is the id of @everyone, which member.roles does not list:
	// it stands for "is a member", so a host can bind everyone in the guild
	id.Groups = []string{rbac.DiscordSubject(p.Config.GuildID, p.Config.GuildID)}
	seen := map[string]bool{p.Config.GuildID: true}
	for _, r := range m.Roles {
		if snowflake.MatchString(r) && !seen[r] && len(id.Groups) < maxGroups {
			seen[r] = true
			id.Groups = append(id.Groups, rbac.DiscordSubject(p.Config.GuildID, r))
		}
	}
	return id, nil
}

func (s *Service) discordComplete(ctx context.Context, p Provider, f Flow, code string) (Identity, error) {
	cfg, err := s.discordConfig(p)
	if err != nil {
		return Identity{}, err
	}
	tok, err := cfg.Exchange(ctx, code, oauth2.VerifierOption(f.Verifier))
	if err != nil {
		if e := exchangeErr(err); !errors.Is(e, ErrRevoked) {
			return Identity{}, e
		}
		return Identity{}, ErrExchange
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	id, err := s.discordMember(ctx, p, tok)
	if err != nil {
		if errors.Is(err, ErrRevoked) {
			err = ErrExchange
		}
		return id, err
	}
	id.Refresh = tok.RefreshToken
	return id, nil
}

// refreshDiscord: keep is called with the rotated refresh token as soon as the token request has answered.
func (s *Service) refreshDiscord(ctx context.Context, p Provider, subject, refresh string, keep func(rotated string)) (Identity, error) {
	cfg, err := s.discordConfig(p)
	if err != nil {
		return Identity{}, err
	}
	tok, err := cfg.TokenSource(ctx, &oauth2.Token{RefreshToken: refresh, Expiry: time.Unix(1, 0)}).Token()
	if err != nil {
		return Identity{}, exchangeErr(err)
	}
	keep(tok.RefreshToken) // Discord rotates refresh tokens: the old one is spent now, whatever happens next
	id, err := s.discordMember(ctx, p, tok)
	id.Refresh = tok.RefreshToken
	if err != nil {
		return id, err
	}
	if id.Subject != subject {
		return Identity{Refresh: tok.RefreshToken}, ErrRevoked
	}
	return id, nil
}
