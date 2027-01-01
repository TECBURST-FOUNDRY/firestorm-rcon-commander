// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package config

import (
	"errors"
	"strings"
	"testing"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// What the file owns and which names it is tied to is unknown when the stored value is broken, not "nothing": the file
// is refused, and the problem names the value. -repair-config-state (RepairState) is the way on.
func TestBrokenStateIsNamedAndCanBeRepaired(t *testing.T) {
	const file = "version: 1\nserverTags:\n  - server: EU One\n    tags: [eu]\nsettings:\n  identifierRetentionDays: 5\n"
	for _, key := range []string{SettingOwners, SettingServerPins, SettingRolePins} {
		t.Run(key, func(t *testing.T) {
			e := newEnv(t)
			e.server("EU One")
			e.mustRun(file)
			if err := e.st.SetSetting(key, "{broken"); err != nil {
				t.Fatal(err)
			}
			m := e.manager("")
			if key == SettingOwners {
				owned, err := m.OwnsErr(SettingLocalLogin)
				var broken *BrokenStateError
				if !owned || !errors.As(err, &broken) || broken.Key != key {
					t.Errorf("the UI may change the setting: %v %v", owned, err)
				}
				if got := m.Owned(); len(got) != 2 {
					t.Errorf("shown as owned: %v", got)
				}
			}
			_, ps := e.run(file)
			if len(ps) != 1 || ps[0].Code != "broken_state" || !strings.Contains(ps[0].Message, key) || !strings.Contains(ps[0].Hint, "-repair-config-state") {
				t.Fatalf("problems: %+v", ps)
			}
			was, err := RepairState(e.st)
			if err != nil || len(was) != 1 || was[key] != "{broken" {
				t.Fatalf("repaired: %v %v", was, err)
			}
			e.mustRun(file)
			if key == SettingServerPins && !strings.Contains(e.st.Setting(key), "eu one") {
				t.Errorf("the pins were not written again: %s", e.st.Setting(key))
			}
			if !m.Owns(SettingRetention) || m.Owns(SettingLocalLogin) {
				t.Error("the apply did not say again what the file owns")
			}
			if was, err := RepairState(e.st); err != nil || len(was) != 0 {
				t.Errorf("values that can be read were touched: %v %v", was, err)
			}
		})
	}
}

// A database that does not answer is no broken value: nothing is repaired, and the problem says to try again.
func TestNoAnswerIsNotABrokenState(t *testing.T) {
	e := newEnv(t)
	storetest.FailTable(t, e.st, "settings")
	if _, ps := e.run("version: 1\n"); len(ps) != 1 || ps[0].Code != "database" {
		t.Errorf("problems: %+v", ps)
	}
	if was, err := RepairState(e.st); err == nil || len(was) != 0 {
		t.Errorf("repaired without reading: %v %v", was, err)
	}
}
