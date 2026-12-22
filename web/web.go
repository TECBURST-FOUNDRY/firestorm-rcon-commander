// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Package web embeds the built UI (web/dist).
package web

import "embed"

// FS holds the built UI under dist/. Without a UI build it contains only
// .gitkeep.
//
//go:embed all:dist
var FS embed.FS
