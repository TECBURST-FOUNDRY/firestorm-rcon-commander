// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package chatmod

import (
	"context"
	"encoding/json"
	"strconv"
)

func jsonDecode(b []byte, v any) error { return json.Unmarshal(b, v) }

func contextBackground() context.Context { return context.Background() }

func itoa(n int) string { return strconv.Itoa(n) }
