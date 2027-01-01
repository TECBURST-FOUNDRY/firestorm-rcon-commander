// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package config

import (
	"errors"
	"fmt"
	"log"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

// What the commander remembers of earlier runs of the file: three settings, each a JSON value. A broken one is never
// taken for an empty one. Without the pins a name of the file could mean another server or role than before, so the file
// waits until a person at the host looked at it and ran -repair-config-state.

// RepairHint says what to do about a broken value.
const RepairHint = "on the computer of the commander run rcon-commander -repair-config-state with its -data or database options, then reload the file"

// BrokenStateError is a setting of the above that cannot be read.
type BrokenStateError struct {
	Key string
	Err error
}

func (e *BrokenStateError) Error() string { return fmt.Sprintf("the setting %s: %v", e.Key, e.Err) }
func (e *BrokenStateError) Unwrap() error { return e.Err }

// stateKeys are the settings, with a place to read each into.
func stateKeys() map[string]any {
	return map[string]any{SettingOwners: &[]string{}, SettingServerPins: &map[string]string{}, SettingRolePins: &map[string]string{}}
}

// readState reads one of them into v. A broken value is a BrokenStateError, every other error the database not answering.
func readState(db *store.Store, key string, v any) error {
	raw, _, err := db.SettingErr(key)
	if err != nil {
		return err
	}
	if err := store.ReadJSON(raw, v); err != nil {
		return &BrokenStateError{Key: key, Err: err}
	}
	return nil
}

// logBrokenState names the broken values in the log, also when there is no file whose apply would stop at them: the UI
// may not change what the file may own.
func logBrokenState(db *store.Store) {
	for key, v := range stateKeys() {
		var broken *BrokenStateError
		if errors.As(readState(db, key, v), &broken) {
			log.Printf("config: %v: %s", broken, RepairHint)
		}
	}
}

// RepairState writes the values that cannot be read anew, as empty ones, and returns what they were. Values that can be
// read stay. The next apply fills them: the names of the file are then looked up as if it was applied for the first time.
func RepairState(db *store.Store) (map[string]string, error) {
	repaired := map[string]string{}
	for key, v := range stateKeys() {
		err := readState(db, key, v)
		var broken *BrokenStateError
		if err != nil && !errors.As(err, &broken) {
			return repaired, err
		}
		if broken == nil {
			continue
		}
		was, _, err := db.SettingErr(key)
		if err != nil {
			return repaired, err
		}
		empty := "{}"
		if key == SettingOwners {
			empty = "[]"
		}
		if err := db.SetSetting(key, empty); err != nil {
			return repaired, err
		}
		repaired[key] = was
	}
	return repaired, nil
}
