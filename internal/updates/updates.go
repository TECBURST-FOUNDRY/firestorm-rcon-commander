// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Package updates polls the game's version manifest and compares each
// server's build (from its RCON banner) with the latest release.
package updates

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// DefaultManifestURL is the public Firestorm version manifest.
const DefaultManifestURL = "https://version.totemarts.services/launcher_data/version/u52gfDsdDn35J8CJaaXH.json"

// Latest is the newest release.
type Latest struct {
	Build     int       `json:"build"`
	Name      string    `json:"name"`
	CheckedAt time.Time `json:"checkedAt"`
}

// ServerStatus is one server's comparison.
type ServerStatus struct {
	ID       string `json:"id"`
	Build    *int   `json:"build"`
	Outdated bool   `json:"outdated"`
}

// Status is what the API returns.
type Status struct {
	Latest  *Latest        `json:"latest"`
	Error   *string        `json:"error"`
	Servers []ServerStatus `json:"servers"`
}

// ServerBuild is the input from the fleet.
type ServerBuild struct {
	ID    string
	Build *int
}

// Source lists the servers and their builds.
type Source interface {
	ServerBuilds() []ServerBuild
}

// Service polls the manifest.
type Service struct {
	URL      string
	Client   *http.Client
	Interval time.Duration
	Src      Source
	// OnChange is called after a check changed the latest build.
	OnChange func()

	mu     sync.Mutex
	latest *Latest
	err    *string
}

// New creates a service; url "" means the default manifest.
func New(url string, src Source) *Service {
	if url == "" {
		url = DefaultManifestURL
	}
	return &Service{URL: url, Client: &http.Client{Timeout: 20 * time.Second}, Interval: 15 * time.Minute, Src: src}
}

type manifest struct {
	Game struct {
		VersionNumber json.Number `json:"version_number"`
		VersionName   string      `json:"version_name"`
	} `json:"game"`
}

// ParseManifest extracts the build and name.
func ParseManifest(b []byte) (int, string, error) {
	var m manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return 0, "", err
	}
	n, err := strconv.Atoi(m.Game.VersionNumber.String())
	if err != nil || n <= 0 {
		return 0, "", errors.New("manifest has no game.version_number")
	}
	return n, m.Game.VersionName, nil
}

// Check fetches the manifest now and returns the new status.
func (s *Service) Check(ctx context.Context) Status {
	build, name, err := s.fetch(ctx)
	s.mu.Lock()
	changed := false
	if err != nil {
		msg := err.Error()
		s.err = &msg
	} else {
		s.err = nil
		changed = s.latest == nil || s.latest.Build != build
		s.latest = &Latest{Build: build, Name: name, CheckedAt: time.Now().UTC().Truncate(time.Second)}
	}
	s.mu.Unlock()
	if changed && s.OnChange != nil {
		s.OnChange()
	}
	return s.Status()
}

func (s *Service) fetch(ctx context.Context) (int, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.URL, nil)
	if err != nil {
		return 0, "", err
	}
	resp, err := s.Client.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, "", fmt.Errorf("manifest: HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return 0, "", err
	}
	return ParseManifest(b)
}

// LatestBuild returns the latest known build, 0 if unknown.
func (s *Service) LatestBuild() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.latest == nil {
		return 0
	}
	return s.latest.Build
}

// Outdated reports whether a build is behind the latest.
func Outdated(build *int, latest int) bool {
	return build != nil && latest > 0 && *build < latest
}

// Status builds the current status.
func (s *Service) Status() Status {
	s.mu.Lock()
	st := Status{Error: s.err}
	if s.latest != nil {
		l := *s.latest
		st.Latest = &l
	}
	latest := 0
	if s.latest != nil {
		latest = s.latest.Build
	}
	s.mu.Unlock()
	st.Servers = []ServerStatus{}
	if s.Src != nil {
		for _, b := range s.Src.ServerBuilds() {
			st.Servers = append(st.Servers, ServerStatus{ID: b.ID, Build: b.Build, Outdated: Outdated(b.Build, latest)})
		}
	}
	return st
}

// Run checks at once and then every Interval until ctx ends.
func (s *Service) Run(ctx context.Context) {
	s.Check(ctx)
	t := time.NewTicker(s.Interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.Check(ctx)
		}
	}
}
