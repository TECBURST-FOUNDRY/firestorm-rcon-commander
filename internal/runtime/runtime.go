// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Package runtime controls the service a game server runs in. Drivers: none
// (RCON only) and systemd. The Driver interface is the seam for docker later.
package runtime

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// Kinds of runtime.
const (
	KindNone    = "none"
	KindSystemd = "systemd"
)

// Service states as the API reports them.
const (
	Active     = "active"
	Inactive   = "inactive"
	Failed     = "failed"
	Activating = "activating"
	Unknown    = "unknown"
)

// ErrUnavailable is returned by drivers that cannot control a service.
var ErrUnavailable = errors.New("runtime: unavailable")

// ErrDeactivating comes with the state Inactive while the service is still on its way down (a restart passes through
// it): shown as stopped, but no proof that it stays so.
var ErrDeactivating = errors.New("runtime: deactivating")

// ActionError carries the command output of a failed action.
type ActionError struct {
	Output string
	Err    error
}

func (e *ActionError) Error() string { return "runtime: " + e.Err.Error() }
func (e *ActionError) Unwrap() error { return e.Err }

// Driver controls one service.
type Driver interface {
	Kind() string
	// Status returns one of the service states.
	Status(ctx context.Context) (string, error)
	// Do runs start, stop or restart and returns the output.
	Do(ctx context.Context, action string) (string, error)
}

// Config selects and configures a driver.
type Config struct {
	Kind     string
	Unit     string
	UserUnit bool
}

var unitRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.@:\-]{0,199}$`)

// ValidUnit reports whether s is an acceptable systemd unit name.
func ValidUnit(s string) bool { return unitRe.MatchString(s) }

// ValidKind reports whether a runtime kind is implemented.
func ValidKind(k string) bool { return k == KindNone || k == KindSystemd }

// New builds a driver; the config must be valid.
func New(c Config) (Driver, error) {
	switch c.Kind {
	case KindNone, "":
		return None{}, nil
	case KindSystemd:
		if !ValidUnit(c.Unit) {
			return nil, fmt.Errorf("runtime: invalid unit name")
		}
		return &Systemd{Unit: c.Unit, User: c.UserUnit}, nil
	}
	return nil, fmt.Errorf("runtime: unknown kind %q", c.Kind)
}

// None is the driver for servers the panel only reaches over RCON.
type None struct{}

func (None) Kind() string                               { return KindNone }
func (None) Status(context.Context) (string, error)     { return Unknown, nil }
func (None) Do(context.Context, string) (string, error) { return "", ErrUnavailable }

// Runner runs a command without a shell; replaceable in tests.
type Runner func(ctx context.Context, name string, args ...string) (string, error)

// ExecRunner runs the command with os/exec and returns combined output.
func ExecRunner(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // G204: systemctl and the like, without a shell; ValidUnit checks the unit
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return strings.TrimSpace(out.String()), err
}

// Systemd drives a unit with systemctl.
type Systemd struct {
	Unit string
	User bool
	Run  Runner // nil = ExecRunner
}

func (s *Systemd) Kind() string { return KindSystemd }

func (s *Systemd) args(verb string) []string {
	var a []string
	if s.User {
		a = append(a, "--user")
	}
	return append(a, verb, "--", s.Unit)
}

func (s *Systemd) run(ctx context.Context, verb string) (string, error) {
	r := s.Run
	if r == nil {
		r = ExecRunner
	}
	return r(ctx, "systemctl", s.args(verb)...)
}

// Status runs systemctl is-active; a non-zero exit still prints the state.
func (s *Systemd) Status(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, _ := s.run(ctx, "is-active")
	switch out {
	case "active", "reloading":
		return Active, nil
	case "inactive":
		return Inactive, nil
	case "deactivating":
		return Inactive, ErrDeactivating
	case "failed":
		return Failed, nil
	case "activating":
		return Activating, nil
	}
	return Unknown, nil
}

// Do runs start, stop or restart.
func (s *Systemd) Do(ctx context.Context, action string) (string, error) {
	switch action {
	case "start", "stop", "restart":
	default:
		return "", fmt.Errorf("runtime: unknown action %q", action)
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	out, err := s.run(ctx, action)
	if err != nil {
		return out, &ActionError{Output: out, Err: err}
	}
	return out, nil
}
