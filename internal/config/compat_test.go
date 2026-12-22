// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package config

// one drops the error of a call whose test checks the result (the database of a test does not fail).
func one[T any](v T, _ error) T { return v }
