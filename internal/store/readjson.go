// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package store

import (
	"encoding/json"
	"fmt"
)

// ReadJSON reads a JSON value this program stored. "" is a value that was never stored: v stays as it is. A broken one
// is an error and never the same as an empty one.
func ReadJSON(raw string, v any) error {
	if raw == "" {
		return nil
	}
	if err := json.Unmarshal([]byte(raw), v); err != nil {
		return fmt.Errorf("broken value in the database: %w", err)
	}
	return nil
}
