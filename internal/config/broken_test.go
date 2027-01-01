// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package config

import "testing"

// What the file owns and which names it is tied to is unknown when the stored value is broken, not "nothing".
func TestBrokenOwnersAndPinsAreErrors(t *testing.T) {
	e := newEnv(t)
	for _, k := range []string{SettingOwners, SettingServerPins} {
		if err := e.st.SetSetting(k, "{broken"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := OwnedSettings(e.st); err == nil {
		t.Error("OwnedSettings: every setting is free")
	}
	if _, err := loadPins(e.st); err == nil {
		t.Error("loadPins: no name is tied to a server")
	}
}
