// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package store

import (
	"strings"
	"syscall"
	"time"
)

// tcpUserTimeout is how long sent data may stay unacknowledged before the kernel closes the connection.
const tcpUserTimeout = 20 * time.Second

// tcpUserTimeoutOpt is TCP_USER_TIMEOUT of linux/tcp.h (the syscall package does not name it).
const tcpUserTimeoutOpt = 0x12

// setUserTimeout sets TCP_USER_TIMEOUT on a TCP socket: unacknowledged data closes the connection after
// tcpUserTimeout instead of after the kernel's retransmission limit (about 15 minutes).
func setUserTimeout(network, _ string, c syscall.RawConn) error {
	if !strings.HasPrefix(network, "tcp") {
		return nil
	}
	var serr error
	if err := c.Control(func(fd uintptr) {
		serr = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_TCP, tcpUserTimeoutOpt, int(tcpUserTimeout.Milliseconds()))
	}); err != nil {
		return err
	}
	return serr
}
