// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Package idp is the login with other identity systems: provider
// configuration (client secrets encrypted at rest), the authorization-code
// flow with PKCE for generic OIDC and Discord, the linked identities with
// their time-bounded groups, and the hourly refresh.
package idp

import (
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/textsafe"
)

// Kinds of provider.
const (
	KindOIDC    = "oidc"
	KindDiscord = "discord"
)

// DiscordID is the id of the (only) Discord provider: its subjects carry the
// guild, not a provider id. It is reserved for the Discord kind.
const DiscordID = "discord"

// Errors of provider administration.
var (
	ErrInvalid      = errors.New("idp: invalid")
	ErrNotFound     = errors.New("idp: not found")
	ErrIDTaken      = errors.New("idp: id taken")
	ErrNameTaken    = errors.New("idp: name taken")
	ErrIssuerLocked = errors.New("idp: the issuer cannot change while accounts are linked")
	ErrNoPublicURL  = errors.New("idp: public url not set")
)

// Config is the non-secret configuration of a provider (stored as JSON).
type Config struct {
	// OIDC
	Issuer       string   `json:"issuer,omitempty"`
	Scopes       []string `json:"scopes,omitempty"`
	GroupClaim   string   `json:"groupClaim,omitempty"`
	EmailDomains []string `json:"emailDomains,omitempty"`
	// shared
	ClientID string `json:"clientId"`
	// Discord
	GuildID string `json:"guildId,omitempty"`
}

// Provider is one configured login provider. The client secret is never part
// of it: SecretSet says there is one.
type Provider struct {
	ID        string
	Kind      string
	Name      string
	Enabled   bool
	Config    Config
	SecretSet bool
	// Managed: the config file owns the provider.
	Managed   bool
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Input creates or changes a provider. A nil pointer keeps the stored value;
// ClientSecret is write-only (empty keeps the stored one).
type Input struct {
	ID           string
	Kind         string
	Name         *string
	Enabled      *bool
	Issuer       *string
	ClientID     *string
	ClientSecret string
	Scopes       *[]string
	GroupClaim   *string
	EmailDomains *[]string
	GuildID      *string
}

var (
	idRe      = regexp.MustCompile(`^[a-z][a-z0-9-]{1,23}$`)
	snowflake = regexp.MustCompile(`^[0-9]{5,25}$`)
	scopeRe   = regexp.MustCompile(`^[A-Za-z0-9:/._-]{1,100}$`)
	domainRe  = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?$`)
	claimRe   = regexp.MustCompile(`^[A-Za-z0-9_:./-]{1,100}$`)
)

// Limits.
const (
	MaxName      = 48
	MaxSecretLen = 512
	MaxClientID  = 200
)

// DefaultScopes are the scopes of a generic OIDC provider.
var DefaultScopes = []string{"openid", "profile", "email"}

// ValidProviderID says whether id may name a provider ("local" is the
// password login, "discord" is the Discord provider).
func ValidProviderID(id string) bool { return idRe.MatchString(id) && id != "local" }

// ParseIssuer accepts the issuer URL or its discovery URL and returns the
// issuer: https (http only on a loopback host, for tests and development), no
// credentials, query or fragment.
func ParseIssuer(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	raw = strings.TrimSuffix(raw, "/.well-known/openid-configuration")
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" || strings.ContainsAny(raw, " \t\r\n") {
		return "", ErrInvalid
	}
	switch {
	case u.Scheme == "https":
	case u.Scheme == "http" && isLoopbackHost(u.Hostname()):
	default:
		return "", ErrInvalid
	}
	return raw, nil
}

func isLoopbackHost(h string) bool {
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

// ParsePublicURL validates -public-url: https, or http on localhost for
// development; a host, no path (the UI uses absolute /api paths), no
// credentials, query or fragment. It returns the URL without a trailing slash.
func ParsePublicURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") || strings.ContainsAny(raw, " \t\r\n") {
		return "", errors.New("public-url: want https://host[:port] without a path")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && isLoopbackHost(u.Hostname())) {
		return "", errors.New("public-url: must be https (http only for localhost)")
	}
	return u.Scheme + "://" + u.Host, nil
}

// Service owns the providers and the identities.
type Service struct {
	db  *store.Store
	box *Box
	// Now is the clock (tests).
	Now func() time.Time
	// PublicURL is -public-url ("" = not set: provider login is refused).
	PublicURL string

	// HTTP is the client for every call to a provider (nil: 10 s timeout).
	HTTP *http.Client
	// Discord endpoints; only tests change them (never a setting: that would
	// be a request forgery lever).
	DiscordAuthURL, DiscordTokenURL, DiscordAPIURL string
	// OnLost is called when a user's groups changed or ended because of a
	// refresh, a lapse or a definitive answer of the provider: the caller ends
	// that user's sessions and streams and writes the audit row.
	OnLost func(userID, reason string)
	// AfterSweep runs at the end of every pass of the refresher (housekeeping of the caller).
	AfterSweep func()

	mu    sync.RWMutex
	provs map[string]Provider

	started time.Time // when the identities were loaded (unanswered)

	gmu    sync.RWMutex
	idents map[string]ident
	ulocks sync.Map // user id -> *sync.Mutex (one refresh or login save at a time)

	fmu   sync.Mutex
	flows map[string]Flow

	dmu  sync.Mutex
	disc map[string]*oidcState
}

// New loads the providers.
func New(db *store.Store, box *Box, publicURL string) (*Service, error) {
	s := &Service{db: db, box: box, Now: time.Now, started: time.Now(), PublicURL: publicURL, provs: map[string]Provider{}, idents: map[string]ident{}, flows: map[string]Flow{}, disc: map[string]*oidcState{}}
	if err := s.load(); err != nil {
		return nil, err
	}
	// a failed read of the identities is not "nobody is refused": the start stops
	if err := s.reloadGroups(); err != nil {
		return nil, err
	}
	return s, nil
}

// httpClient is the client for every call to a provider, whatever s.HTTP is: its transport is wrapped by the
// guard (https only, answers size-limited) and a redirect of a POST (the token exchange) is never followed. anchor
// is the address the provider is configured with (the issuer, or Discord's API): plain http to a loopback host is
// allowed only when the anchor is itself such an address (development and tests), never for a remote provider.
func (s *Service) httpClient(anchor string) *http.Client {
	base := s.HTTP
	if base == nil {
		base = &http.Client{Timeout: 10 * time.Second}
	}
	c := *base
	c.Transport = guardTransport{next: base.Transport, loopbackHTTP: isLoopbackHTTP(anchor)}
	prev := base.CheckRedirect
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > 0 && via[0].Method == http.MethodPost {
			return http.ErrUseLastResponse
		}
		if prev != nil {
			return prev(req, via)
		}
		if len(via) >= 10 {
			return errors.New("idp: too many redirects")
		}
		return nil
	}
	return &c
}

// anchorOf is the address a provider is configured with, see httpClient.
func (s *Service) anchorOf(p Provider) string {
	if p.Kind == KindDiscord {
		return orDefault(s.DiscordAPIURL, defaultDiscordAPI)
	}
	return p.Config.Issuer
}

func isLoopbackHTTP(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "http" && isLoopbackHost(u.Hostname())
}

// RedirectURI is the callback of one provider, the exact URI to register at it. Every provider has its own, so a
// callback that arrives at the path of another provider than the one the login started at is refused (the IdP
// mix-up attack redeems a code at the wrong provider otherwise).
func (s *Service) RedirectURI(providerID string) string {
	if s.PublicURL == "" {
		return ""
	}
	return s.PublicURL + CallbackPath + "/" + providerID
}

// CallbackBase is RedirectURI without the provider id (the setup UI adds the id being typed).
func (s *Service) CallbackBase() string {
	if s.PublicURL == "" {
		return ""
	}
	return s.PublicURL + CallbackPath + "/"
}

// CallbackPath is the public callback route; the provider id follows.
const CallbackPath = "/api/auth/callback"

func (s *Service) load() error {
	rows, err := s.db.DB.Query(`SELECT id,kind,name,enabled,config,CASE WHEN secret_enc!='' THEN 1 ELSE 0 END,created_at,updated_at,managed_by FROM providers`)
	if err != nil {
		return err
	}
	defer rows.Close()
	m := map[string]Provider{}
	for rows.Next() {
		var p Provider
		var en, set int
		var raw, c, u, owner string
		if err := rows.Scan(&p.ID, &p.Kind, &p.Name, &en, &raw, &set, &c, &u, &owner); err != nil {
			return err
		}
		if err := store.ReadJSON(raw, &p.Config); err != nil {
			log.Printf("idp: provider %s does not work: its configuration (providers.config): %v. Save it again in the UI, or in the configuration file that owns it", p.ID, err)
			p.Config = Config{}
		}
		p.Enabled, p.SecretSet = en != 0, set != 0
		p.Managed = owner == "config"
		p.CreatedAt, p.UpdatedAt = store.ParseTime(c), store.ParseTime(u)
		m[p.ID] = p
	}
	if err := rows.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	s.provs = m
	s.mu.Unlock()
	return nil
}

// List returns every provider by name.
func (s *Service) List() []Provider {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Provider, 0, len(s.provs))
	for _, p := range s.provs {
		out = append(out, p)
	}
	sortProviders(out)
	return out
}

func sortProviders(ps []Provider) {
	for i := 1; i < len(ps); i++ {
		for j := i; j > 0 && strings.ToLower(ps[j].Name) < strings.ToLower(ps[j-1].Name); j-- {
			ps[j], ps[j-1] = ps[j-1], ps[j]
		}
	}
}

// Get returns one provider.
func (s *Service) Get(id string) (Provider, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, ok := s.provs[id]
	return p, ok
}

// Usable says whether logins through the provider work: it exists, is enabled
// and the public URL is set. The lockout rule counts provider users only then.
func (s *Service) Usable(id string) bool {
	p, ok := s.Get(id)
	return ok && p.Enabled && s.PublicURL != ""
}

// Enabled lists the providers a login page offers.
func (s *Service) Enabled() []Provider {
	var out []Provider
	for _, p := range s.List() {
		if p.Enabled && s.PublicURL != "" {
			out = append(out, p)
		}
	}
	return out
}

func cleanList(in []string, ok func(string) bool, lower bool, max int) ([]string, error) {
	seen := map[string]bool{}
	out := []string{}
	for _, v := range in {
		v = strings.TrimSpace(v)
		if lower {
			v = strings.ToLower(v)
		}
		if v == "" || seen[v] {
			continue
		}
		if !ok(v) || len(out) >= max {
			return nil, ErrInvalid
		}
		seen[v] = true
		out = append(out, v)
	}
	return out, nil
}

func validName(n string) bool {
	return n != "" && utf8.RuneCountInString(n) <= MaxName && textsafe.Plain(n)
}

// apply validates the fields of in over cfg.
func apply(kind string, cfg Config, in Input) (Config, error) {
	if in.ClientID != nil {
		id := strings.TrimSpace(*in.ClientID)
		if id == "" || len(id) > MaxClientID || !textsafe.Plain(id) {
			return cfg, ErrInvalid
		}
		cfg.ClientID = id
	}
	switch kind {
	case KindOIDC:
		if in.Issuer != nil {
			iss, err := ParseIssuer(*in.Issuer)
			if err != nil {
				return cfg, err
			}
			cfg.Issuer = iss
		}
		if in.Scopes != nil {
			sc, err := cleanList(*in.Scopes, scopeRe.MatchString, false, 20)
			if err != nil {
				return cfg, err
			}
			cfg.Scopes = sc
		}
		if len(cfg.Scopes) == 0 {
			cfg.Scopes = append([]string{}, DefaultScopes...)
		}
		hasOpenID := false
		for _, sc := range cfg.Scopes {
			hasOpenID = hasOpenID || sc == "openid"
		}
		if !hasOpenID {
			cfg.Scopes = append([]string{"openid"}, cfg.Scopes...)
		}
		if in.GroupClaim != nil {
			c := strings.TrimSpace(*in.GroupClaim)
			if c != "" && !claimRe.MatchString(c) {
				return cfg, ErrInvalid
			}
			cfg.GroupClaim = c
		}
		if cfg.GroupClaim == "" {
			cfg.GroupClaim = "groups"
		}
		if in.EmailDomains != nil {
			d, err := cleanList(*in.EmailDomains, domainRe.MatchString, true, 50)
			if err != nil {
				return cfg, err
			}
			cfg.EmailDomains = d
		}
		if cfg.Issuer == "" {
			return cfg, ErrInvalid
		}
	case KindDiscord:
		if in.GuildID != nil {
			g := strings.TrimSpace(*in.GuildID)
			if !snowflake.MatchString(g) {
				return cfg, ErrInvalid
			}
			cfg.GuildID = g
		}
		if cfg.GuildID == "" {
			return cfg, ErrInvalid
		}
	default:
		return cfg, ErrInvalid
	}
	if cfg.ClientID == "" {
		return cfg, ErrInvalid
	}
	return cfg, nil
}

// retiredErr says whether a provider id was once used; an error is the database not answering.
func (s *Service) retiredErr(id string) (bool, error) {
	var one int
	switch err := s.db.DB.QueryRow(`SELECT 1 FROM retired_providers WHERE id=?`, id).Scan(&one); {
	case err == nil:
		return true, nil
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	default:
		return false, err
	}
}

// retired is retiredErr for rules where "retired" is the careful answer: a database that does not answer reads as
// retired, so an id is never given out twice.
func (s *Service) retired(id string) bool {
	r, err := s.retiredErr(id)
	return r || err != nil
}

type execer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

// Create adds a provider (disabled). The client secret is required.
func (s *Service) Create(in Input) (Provider, error) {
	id, err := s.create(s.db.DB, in, "", false)
	if err != nil {
		return Provider{}, err
	}
	if err := s.load(); err != nil {
		return Provider{}, err
	}
	p, _ := s.Get(id)
	return p, nil
}

// CreateTx is Create inside a transaction, owned by the config file when owner is "config", and enabled at once when
// enabled is set (the caller has checked the public URL): the in-memory providers are not touched (call Reload
// after the commit). It returns the new id.
func (s *Service) CreateTx(tx *sql.Tx, in Input, owner string, enabled bool) (string, error) {
	return s.create(tx, in, owner, enabled)
}

// Retired says whether a provider id belonged to a provider that was removed: such an id is never reused.
func (s *Service) Retired(id string) bool { return id != DiscordID && s.retired(id) }

// Reload re-reads the providers (after a transaction made through the Tx methods).
func (s *Service) Reload() error {
	if err := s.load(); err != nil {
		return err
	}
	return s.reloadGroups()
}

func (s *Service) create(ex execer, in Input, owner string, enabled bool) (string, error) {
	id := in.ID
	if in.Kind == KindDiscord {
		id = DiscordID
	}
	if !ValidProviderID(id) || (in.Kind != KindDiscord && id == DiscordID) || in.Name == nil || !validName(strings.TrimSpace(*in.Name)) || in.ClientSecret == "" || len(in.ClientSecret) > MaxSecretLen {
		return "", ErrInvalid
	}
	cfg, err := apply(in.Kind, Config{}, in)
	if err != nil {
		return "", err
	}
	// Discord can be set up again after it was deleted: its subjects carry the guild, not the provider id
	if _, taken := s.Get(id); taken {
		return "", ErrIDTaken
	}
	if id != DiscordID {
		retired, err := s.retiredErr(id)
		if err != nil {
			return "", err
		}
		if retired {
			return "", ErrIDTaken
		}
	}
	sealed, err := s.box.Seal(in.ClientSecret, secretAAD(id))
	if err != nil {
		return "", err
	}
	raw, _ := json.Marshal(cfg)
	now := store.Time(s.Now())
	if _, err := ex.Exec(`INSERT INTO providers(id,kind,name,enabled,config,secret_enc,created_at,updated_at,managed_by) VALUES(?,?,?,?,?,?,?,?,?)`,
		id, in.Kind, strings.TrimSpace(*in.Name), boolInt(enabled), string(raw), sealed, now, now, owner); err != nil {
		if store.IsUnique(err) {
			if _, taken := s.Get(id); taken {
				return "", ErrIDTaken
			}
			return "", ErrNameTaken
		}
		return "", err
	}
	return id, nil
}

// LinkedCount is the number of accounts linked through the provider.
// An error is not "none": the issuer of a provider with linked accounts is locked.
func (s *Service) LinkedCount(id string) (int, error) {
	var n int
	err := s.db.DB.QueryRow(`SELECT COUNT(*) FROM users WHERE provider=?`, id).Scan(&n)
	return n, err
}

// ChangesIdentity says whether the input would change what identifies a person at the provider or which groups
// it reports: issuer, client id and secret, scopes, group claim, e-mail domains, guild. Values are compared as
// stored (after validation), so the form that sends every field on each save changes nothing by itself.
func (s *Service) ChangesIdentity(id string, in Input) (bool, error) {
	old, ok := s.Get(id)
	if !ok {
		return false, ErrNotFound
	}
	cfg, err := apply(old.Kind, old.Config, in)
	if err != nil {
		return false, err
	}
	return in.ClientSecret != "" || !equalConfig(cfg, old.Config), nil
}

// ChangesIssuer says whether the input would point the provider at another issuer (compared as stored). The stored
// client secret belongs to the old issuer: the caller must then ask for a new one in the same request.
func (s *Service) ChangesIssuer(id string, in Input) (bool, error) {
	old, ok := s.Get(id)
	if !ok {
		return false, ErrNotFound
	}
	cfg, err := apply(old.Kind, old.Config, in)
	if err != nil {
		return false, err
	}
	return cfg.Issuer != old.Config.Issuer, nil
}

func equalConfig(a, b Config) bool {
	same := func(x, y []string) bool {
		if len(x) != len(y) {
			return false
		}
		for i := range x {
			if x[i] != y[i] {
				return false
			}
		}
		return true
	}
	return a.Issuer == b.Issuer && a.ClientID == b.ClientID && a.GroupClaim == b.GroupClaim && a.GuildID == b.GuildID &&
		same(a.Scopes, b.Scopes) && same(a.EmailDomains, b.EmailDomains)
}

// Update changes a provider. The issuer cannot change while accounts are
// linked: the same subject at another issuer is another person.
func (s *Service) Update(id string, in Input) (Provider, error) {
	if err := s.update(s.db.DB, id, in, nil); err != nil {
		return Provider{}, err
	}
	if err := s.load(); err != nil {
		return Provider{}, err
	}
	s.forgetDiscovery(id)
	p, _ := s.Get(id)
	return p, nil
}

// UpdateTx is Update inside a transaction that also sets the owner ("config" or ""); call Reload after the commit.
func (s *Service) UpdateTx(tx *sql.Tx, id string, in Input, owner string) error {
	return s.update(tx, id, in, &owner)
}

func (s *Service) update(ex execer, id string, in Input, owner *string) error {
	old, ok := s.Get(id)
	if !ok {
		return ErrNotFound
	}
	cfg, err := apply(old.Kind, old.Config, in)
	if err != nil {
		return err
	}
	if cfg.Issuer != old.Config.Issuer {
		linked, err := s.LinkedCount(id)
		if err != nil {
			return err
		}
		if linked > 0 {
			return ErrIssuerLocked
		}
	}
	name := old.Name
	if in.Name != nil {
		name = strings.TrimSpace(*in.Name)
		if !validName(name) {
			return ErrInvalid
		}
	}
	enabled := old.Enabled
	if in.Enabled != nil {
		enabled = *in.Enabled
		if enabled && s.PublicURL == "" {
			return ErrNoPublicURL
		}
	}
	if len(in.ClientSecret) > MaxSecretLen {
		return ErrInvalid
	}
	raw, _ := json.Marshal(cfg)
	q, args := `UPDATE providers SET name=?,enabled=?,config=?,updated_at=?`, []any{name, boolInt(enabled), string(raw), store.Time(s.Now())}
	if owner != nil {
		q, args = q+`,managed_by=?`, append(args, *owner)
	}
	if in.ClientSecret != "" {
		sealed, err := s.box.Seal(in.ClientSecret, secretAAD(id))
		if err != nil {
			return err
		}
		q, args = q+`,secret_enc=?`, append(args, sealed)
	}
	if _, err := ex.Exec(q+` WHERE id=?`, append(args, id)...); err != nil {
		if store.IsUnique(err) {
			return ErrNameTaken
		}
		return err
	}
	return nil
}

// Delete removes a provider; its id is never reused. Linked accounts stay
// (they cannot log in) and so do bindings to its groups (they are inert).
func (s *Service) Delete(id string) error {
	if _, ok := s.Get(id); !ok {
		return ErrNotFound
	}
	tx, err := s.db.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.DeleteTx(tx, id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if err := s.load(); err != nil {
		return err
	}
	s.forgetDiscovery(id)
	return s.reloadGroups()
}

// DeleteTx is the writing part of Delete inside a transaction; call Reload after the commit.
func (s *Service) DeleteTx(tx *sql.Tx, id string) error {
	if _, err := tx.Exec(`DELETE FROM providers WHERE id=?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO retired_providers(id,retired_at) VALUES(?,?) ON CONFLICT DO NOTHING`, id, store.Time(s.Now())); err != nil {
		return err
	}
	_, err := tx.Exec(`DELETE FROM identities WHERE provider_id=?`, id)
	return err
}

// SecretEquals says whether the stored client secret of a provider is this one (the config reload replaces a
// secret only when it changed).
func (s *Service) SecretEquals(id, secret string) bool {
	cur, err := s.secret(id)
	return err == nil && cur == secret
}

// PrepareConfig validates the fields of in over cfg the way Create and Update do and returns the resulting
// configuration (the config file is checked with the same rules as the UI).
func PrepareConfig(kind string, cfg Config, in Input) (Config, error) { return apply(kind, cfg, in) }

// secret returns the client secret of a provider (never leaves the package).
func (s *Service) secret(id string) (string, error) {
	var sealed string
	if err := s.db.DB.QueryRow(`SELECT secret_enc FROM providers WHERE id=?`, id).Scan(&sealed); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", ErrNotFound
		}
		return "", err
	}
	return s.box.Open(sealed, secretAAD(id))
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
