// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

//go:build unix

package instance

import (
	"os/exec"
	"syscall"
)

// ownProcessGroup lets the command run in a group of its own and makes a cancel kill the whole group: an update
// script that starts children (a download, a shell pipeline) would otherwise leave them running and holding its
// output open.
func ownProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}
