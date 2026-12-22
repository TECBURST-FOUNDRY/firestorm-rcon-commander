// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

//go:build !linux

package store

import "syscall"

// setUserTimeout: TCP_USER_TIMEOUT is Linux only; the keepalive probes still find a dead connection.
func setUserTimeout(string, string, syscall.RawConn) error { return nil }
