// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package store

import (
	"net"
	"time"
)

// Timings that make a dead connection noticeable. A server that vanishes without closing the connection (a firewall
// drops packets, a node dies) would otherwise be believed for hours: Go's default keepalive probes first after 15
// seconds but gives up only after minutes, and pgx sets 5 minutes.
const (
	keepAliveIdle     = 15 * time.Second
	keepAliveInterval = 5 * time.Second
	keepAliveCount    = 3
	// tcpUserTimeout is how long sent data may stay unacknowledged before the kernel closes the connection (Linux).
	tcpUserTimeout = 20 * time.Second
)

// newDialer is the dialer of every PostgreSQL connection: a connect timeout, TCP keepalive and, where the system
// has it, TCP_USER_TIMEOUT (dial_linux.go).
func newDialer(connect time.Duration) *net.Dialer {
	return &net.Dialer{
		Timeout: connect,
		KeepAliveConfig: net.KeepAliveConfig{
			Enable: true, Idle: keepAliveIdle, Interval: keepAliveInterval, Count: keepAliveCount,
		},
		Control: setUserTimeout,
	}
}
