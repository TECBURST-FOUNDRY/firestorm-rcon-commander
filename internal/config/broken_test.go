// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package config

import (
	"errors"
	"strings"
	"testing"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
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
				if got := m.Owned(); len(got) != 2 || m.BrokenOwners() != key {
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
			if key == SettingServerPins {
				_, ps := e.run(file)
				wantUnconfirmed(t, ps, "server:EU One")
				if _, err := ConfirmNames(e.st, []string{"server:EU One"}); err != nil {
					t.Fatal(err)
				}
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

// damagePins cuts the stored pins off before the pair of name, and repairs them: the pairs before it stay.
func (e *env) damagePins(key, name string) {
	e.t.Helper()
	raw := e.st.Setting(key)
	i := strings.Index(raw, `"`+name+`"`)
	if i < 0 {
		e.t.Fatalf("%s is not pinned: %s", name, raw)
	}
	if err := e.st.SetSetting(key, raw[:i]+`"`+name); err != nil {
		e.t.Fatal(err)
	}
	if was, err := RepairState(e.st); err != nil || len(was) != 1 {
		e.t.Fatalf("repaired: %v %v", was, err)
	}
}

func wantUnconfirmed(t *testing.T, ps []Problem, arg string) {
	t.Helper()
	if len(ps) != 1 || ps[0].Code != "name_unconfirmed" || ps[0].Line == 1 || !strings.Contains(ps[0].Hint, `-confirm-config-names "`+arg+`"`) {
		t.Fatalf("problems: %+v, want name_unconfirmed for %s alone", ps, arg)
	}
}

// A role name whose pin was lost is not bound to the role that has the name now, until a person says so.
func TestLostRolePinGivesNoOtherRole(t *testing.T) {
	e := newEnv(t)
	bob := e.user("bob")
	role := func(name string, perms ...rbac.Perm) rbac.Role {
		r, err := e.rb.CreateRole(nil, name, perms)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	ops, staff := role("Ops", rbac.ServersView), role("Staff", rbac.ServersView)
	src := "version: 1\nbindings:\n  - role: Ops\n    user: bob\n    scope: {kind: all}\n  - role: Staff\n    user: bob\n    scope: {kind: all}\n"
	e.mustRun(src)
	crew := "Crew"
	if err := e.rb.UpdateRole(nil, staff.ID, &crew, nil); err != nil {
		t.Fatal(err)
	}
	strong := role("Staff", rbac.ServersView, rbac.PlayersKick)
	e.damagePins(SettingRolePins, "staff")
	holds := func(id string) bool {
		for _, b := range e.rb.BindingsOf(rbac.UserSubject(bob.ID)) {
			if b.RoleID == id {
				return true
			}
		}
		return false
	}
	_, ps := e.run(src)
	wantUnconfirmed(t, ps, "role:Staff")
	if holds(strong.ID) || !holds(staff.ID) || !holds(ops.ID) {
		t.Fatal("the bindings moved")
	}
	if _, err := ConfirmNames(e.st, []string{"role:Ops"}); err == nil {
		t.Error("a name whose pin is there was tied anew")
	}
	if _, err := ConfirmNames(e.st, []string{"role:Staff", "role:Nobody"}); err == nil || strings.Contains(e.st.Setting(SettingRolePins), strong.ID) {
		t.Errorf("one bad name, and the others were written: %v", err)
	}
	// the file follows the rename: still a name without a pin, so it is asked for
	follows := strings.Replace(src, "Staff", "Crew", 1)
	_, ps = e.run(follows)
	wantUnconfirmed(t, ps, "role:Crew")
	if out, err := ConfirmNames(e.st, []string{"role:Crew"}); err != nil || len(out) != 1 || !strings.Contains(out[0], staff.ID) {
		t.Fatalf("%v %v", out, err)
	}
	e.mustRun(follows)
	if holds(strong.ID) || !holds(staff.ID) {
		t.Error("the confirmed role is not the one that is bound")
	}
	if e.st.Setting(SettingLostPins) != "" {
		t.Error("names are still asked for after a successful apply")
	}
}

// A new server with the name of a deleted one does not get its entry when the tombstone was lost.
func TestLostServerPinGivesNoTagsToAnotherServer(t *testing.T) {
	e := newEnv(t)
	e.server("AA")
	old := e.server("EU One")
	src := "version: 1\nserverTags:\n  - server: AA\n    tags: [aa]\n  - server: EU One\n    tags: [eu]\n"
	e.mustRun(src)
	if err := e.fl.Remove(old); err != nil {
		t.Fatal(err)
	}
	e.damagePins(SettingServerPins, "eu one")
	// also while no server has the name: an apply would forget that the name is not a new one
	_, ps := e.run(src)
	wantUnconfirmed(t, ps, "server:EU One")
	id := e.server("EU One")
	_, ps = e.run(src)
	wantUnconfirmed(t, ps, "server:EU One")
	tags := func() int { in, _ := e.fl.Get(id); return len(in.Config().Tags) }
	if tags() != 0 {
		t.Fatal("the new server has the tags of the old one")
	}
	if _, err := ConfirmNames(e.st, []string{"server:eu one"}); err != nil {
		t.Fatal(err)
	}
	e.mustRun(src)
	if tags() != 1 {
		t.Error("confirmed, and the entry does not apply")
	}
}

// A confirmed name that no server has waits like a new one.
func TestConfirmedNameWithoutAServerWaits(t *testing.T) {
	e := newEnv(t)
	old := e.server("EU One")
	src := "version: 1\nserverTags:\n  - server: EU One\n    tags: [eu]\n"
	e.mustRun(src)
	if err := e.fl.Remove(old); err != nil {
		t.Fatal(err)
	}
	e.damagePins(SettingServerPins, "eu one")
	if _, err := ConfirmNames(e.st, []string{"server:EU One"}); err != nil {
		t.Fatal(err)
	}
	if res := e.mustRun(src); len(res.Pending) != 1 {
		t.Errorf("pending: %+v", res.Pending)
	}
}

// An empty text, null or an entry without an id is damage, too: nothing of it was written by this program. Taken for
// "no pins", bob would get the stronger role, and the UI could change what the file owns.
func TestEmptyStateIsBroken(t *testing.T) {
	src := "version: 1\nsettings:\n  identifierRetentionDays: 5\nserverTags:\n  - server: EU One\n    tags: [eu]\nbindings:\n  - role: Staff\n    user: bob\n    scope: {kind: all}\n"
	for key, values := range map[string][]string{
		SettingOwners:     {"", " ", "null", `[null]`, `[""]`},
		SettingServerPins: {"", "null", `{"eu one":null}`, `{"eu one":""}`},
		SettingRolePins:   {"", "null", `{"staff":null}`, `{"staff":""}`},
		SettingLostPins:   {"", "null", `{}`, `{"roles":null}`, `{"roles":null,"servers":[]}`, `{"roles":[null]}`},
	} {
		for _, value := range values {
			t.Run(key+"="+value, func(t *testing.T) {
				e := newEnv(t)
				e.user("bob")
				e.server("EU One")
				role, err := e.rb.CreateRole(nil, "Staff", []rbac.Perm{rbac.ServersView})
				if err != nil {
					t.Fatal(err)
				}
				e.mustRun(src)
				if err := e.st.SetSetting(key, value); err != nil {
					t.Fatal(err)
				}
				if _, ps := e.run(src); len(ps) != 1 || ps[0].Code != "broken_state" || !strings.Contains(ps[0].Message, key) {
					t.Fatalf("problems: %+v", ps)
				}
				if key == SettingOwners && !e.manager("").Owns(SettingRetention) {
					t.Error("the UI may change what the file owns")
				}
				if was, err := RepairState(e.st); err != nil || len(was) != 1 {
					t.Fatalf("repaired: %v %v", was, err)
				}
				if was, err := RepairState(e.st); err != nil || len(was) != 0 {
					t.Fatalf("still broken after the repair: %v %v", was, err)
				}
				_, ps := e.run(src)
				switch key {
				case SettingServerPins:
					wantUnconfirmed(t, ps, "server:EU One")
				case SettingRolePins:
					wantUnconfirmed(t, ps, "role:Staff")
					if _, err := ConfirmNames(e.st, []string{"role:Staff"}); err != nil || !strings.Contains(e.st.Setting(key), role.ID) {
						t.Errorf("confirmed: %v, pins %s", err, e.st.Setting(key))
					}
					e.mustRun(src)
				default: // the pins themselves are all there
					if len(ps) != 0 {
						t.Errorf("problems after the repair: %+v", ps)
					}
				}
			})
		}
	}
}
