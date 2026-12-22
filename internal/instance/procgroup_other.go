// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

//go:build !unix

package instance

import "os/exec"

// ownProcessGroup: only the direct child is killed on this system (WaitDelay still ends the wait for its output).
func ownProcessGroup(*exec.Cmd) {}
