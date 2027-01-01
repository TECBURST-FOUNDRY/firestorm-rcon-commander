// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package main

import (
	"os"
	"syscall"
	"unsafe"
)

var (
	kernel32                = syscall.NewLazyDLL("kernel32.dll")
	procGetConsoleMode      = kernel32.NewProc("GetConsoleMode")
	procGetConsoleProcesses = kernel32.NewProc("GetConsoleProcessList")
)

// isTerminal reports whether f is a console window.
func isTerminal(f *os.File) bool {
	var mode uint32
	r, _, _ := procGetConsoleMode.Call(f.Fd(), uintptr(unsafe.Pointer(&mode))) //nolint:gosec // G103: Windows writes into mode, which lives until it returns
	return r != 0
}

// ownConsole reports whether this program is the only one in its console window: Windows made the window for it
// (a double-click), so the window closes when the program ends. Started from a command prompt there are two.
func ownConsole() bool {
	var list [4]uint32
	n, _, _ := procGetConsoleProcesses.Call(uintptr(unsafe.Pointer(&list[0])), uintptr(len(list))) //nolint:gosec // G103: Windows writes into list, which lives until it returns
	return n == 1
}
