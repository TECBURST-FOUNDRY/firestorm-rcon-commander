// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

// What the commander remembers of earlier runs of the file: settings, each a JSON value. A broken one is never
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
	return map[string]any{SettingOwners: &[]string{}, SettingServerPins: &map[string]string{}, SettingRolePins: &map[string]string{},
		SettingLostPins: &lostPins{}}
}

// readState reads one of them into v. A broken value is a BrokenStateError, every other error the database not answering.
// Only a setting that is not there means "none": an empty text, null or an entry without a value is never written by this
// program, so something was there and is lost.
func readState(db *store.Store, key string, v any) error {
	raw, found, err := db.SettingErr(key)
	if err != nil || !found {
		return err
	}
	if err := store.ReadJSON(raw, v); err != nil {
		return &BrokenStateError{Key: key, Err: err}
	}
	if !complete(raw, v) {
		return &BrokenStateError{Key: key, Err: fmt.Errorf("%w: it is empty, or an entry is", store.ErrBroken)}
	}
	return nil
}

// complete says whether a value that was read has everything this program writes into it.
func complete(raw string, v any) bool {
	if raw = strings.TrimSpace(raw); raw == "" || raw == "null" {
		return false
	}
	switch v := v.(type) {
	case *[]string:
		return !slices.Contains(*v, "")
	case *map[string]string:
		for name, id := range *v {
			if name == "" || id == "" {
				return false
			}
		}
	case *lostPins:
		var kinds map[string]*[]*string
		if json.Unmarshal([]byte(raw), &kinds) != nil || v.Roles == nil && v.Servers == nil {
			return false
		}
		for _, names := range kinds {
			if names == nil || slices.Contains(*names, nil) {
				return false
			}
		}
	}
	return true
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

// RepairState writes the values that cannot be read anew, with what can be read of them, and returns what they were.
// Values that can be read stay. When pins were broken, some may be lost: SettingLostPins says so, and the next apply
// refuses every name of the file that has no pin until ConfirmNames.
func RepairState(db *store.Store) (map[string]string, error) {
	repaired := map[string]string{}
	broken := map[string]any{} // key -> the value to write
	for key, v := range stateKeys() {
		err := readState(db, key, v)
		var b *BrokenStateError
		if err != nil && !errors.As(err, &b) {
			return repaired, err
		}
		if b == nil {
			continue
		}
		was, _, err := db.SettingErr(key)
		if err != nil {
			return repaired, err
		}
		repaired[key] = was
		switch key {
		case SettingOwners:
			part, _ := store.ReadStrings(was)
			broken[key] = slices.DeleteFunc(append([]string{}, part...), func(s string) bool { return s == "" })
		case SettingLostPins: // which names were confirmed is not known: none
			broken[key] = lostPins{Roles: &[]string{}, Servers: &[]string{}}
		default:
			pairs := map[string]string{}
			part, _ := store.ReadStringMap(was)
			for name, id := range part {
				if name != "" && id != "" {
					pairs[name] = id
				}
			}
			broken[key] = pairs
		}
	}
	_, roles := broken[SettingRolePins]
	_, servers := broken[SettingServerPins]
	if _, all := broken[SettingLostPins]; !all && (roles || servers) {
		var l lostPins
		if err := readState(db, SettingLostPins, &l); err != nil {
			return map[string]string{}, err
		}
		if roles {
			l.Roles = &[]string{}
		}
		if servers {
			l.Servers = &[]string{}
		}
		broken[SettingLostPins] = l
	}
	// that pins were lost is written before the pins: a crash in between must not leave them looking complete
	for _, key := range []string{SettingLostPins, SettingServerPins, SettingRolePins, SettingOwners} {
		v, ok := broken[key]
		if !ok {
			continue
		}
		raw, err := json.Marshal(v)
		if err != nil {
			return map[string]string{}, err
		}
		if err := db.SetSetting(key, string(raw)); err != nil {
			return map[string]string{}, err
		}
	}
	return repaired, nil
}

// SettingLostPins is the settings key that says that pins were lost (lostPins). It goes with the next successful apply:
// every name of the file has its pin again then.
const SettingLostPins = "config_lost_pins"

// lostPins: nil = no pin of this kind was lost; else the names (lower case) a person confirmed although nothing has
// them now: they wait, as a new name does.
type lostPins struct {
	Roles   *[]string `json:"roles,omitempty"`
	Servers *[]string `json:"servers,omitempty"`
}

func confirmed(names *[]string, key string) bool {
	return names == nil || slices.Contains(*names, key)
}

// checkLostPins refuses the names of the file whose pin may have been lost. Looked up by name they could mean another
// role or server than before, one with more rights.
func (p *plan) checkLostPins() {
	seen := map[string]bool{}
	refuse := func(kind, name, path string) {
		arg := kind + ":" + strings.TrimSpace(name)
		if seen[strings.ToLower(arg)] {
			return
		}
		seen[strings.ToLower(arg)] = true
		p.add(path, "name_unconfirmed", fmt.Sprintf("it is not known any more which %s the name %q stood for, because stored values were damaged", kind, strings.TrimSpace(name)),
			fmt.Sprintf("if that %s has another name now, write the new one here. Then confirm the name on the computer of the commander: rcon-commander -confirm-config-names %q, and reload the file", kind, arg))
	}
	server := func(name, path string) {
		key := strings.ToLower(strings.TrimSpace(name))
		if _, pinned := p.pins[key]; !pinned && !confirmed(p.lost.Servers, key) {
			refuse("server", name, path)
		}
	}
	for i, st := range p.f.ServerTags {
		server(st.Server, fmt.Sprintf("serverTags[%d].server", i))
	}
	_, roles := p.e.RBAC.Snapshot()
	for i, b := range p.f.Bindings {
		for j, name := range b.Scope.Servers {
			server(name, fmt.Sprintf("bindings[%d].scope.servers[%d]", i, j))
		}
		key := strings.ToLower(strings.TrimSpace(b.Role))
		if confirmed(p.lost.Roles, key) || fileDefines(p.f, b.Role) || ownName(roles, b.Role) {
			continue
		}
		if _, pinned := pinnedRole(p.rolePins, key, roles); !pinned {
			refuse("role", b.Role, fmt.Sprintf("bindings[%d].role", i))
		}
	}
}

// ownName says whether a name belongs to a built-in role or one of the file: those need no pin.
func ownName(roles map[string]rbac.Role, name string) bool {
	for _, r := range roles {
		if strings.EqualFold(r.Name, strings.TrimSpace(name)) {
			return r.Builtin || r.Managed
		}
	}
	return false
}

// ConfirmNames ties names of the file ("role:NAME", "server:NAME") to what has them now, after pins were lost: the
// explicit word of the person at the host. It returns a line for each. Nothing is written unless all are good.
func ConfirmNames(db *store.Store, names []string) ([]string, error) {
	var lost lostPins
	if err := readState(db, SettingLostPins, &lost); err != nil {
		return nil, err
	}
	rolePins, err := loadPinsOf(db, SettingRolePins)
	if err != nil {
		return nil, err
	}
	serverPins, err := loadPins(db)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, arg := range names {
		kind, name, _ := strings.Cut(arg, ":")
		name = strings.TrimSpace(name)
		key := strings.ToLower(name)
		switch {
		case name == "" || kind != "role" && kind != "server":
			return nil, fmt.Errorf("%q: write role:NAME or server:NAME", arg)
		case kind == "role" && lost.Roles == nil, kind == "server" && lost.Servers == nil:
			return nil, fmt.Errorf("%q: no %s name waits for a confirmation", arg, kind)
		}
		if _, pinned := serverPins[key]; kind == "server" && pinned {
			return nil, fmt.Errorf("%q: what this name stands for is known, it needs no confirmation", arg)
		}
		if kind == "role" && rolePins[key] != "" {
			var n int
			if err := db.DB.QueryRow(`SELECT COUNT(*) FROM roles WHERE id=? AND managed_by=''`, rolePins[key]).Scan(&n); err != nil {
				return nil, err
			}
			if n > 0 {
				return nil, fmt.Errorf("%q: what this name stands for is known, it needs no confirmation", arg)
			}
		}
		id, more, err := findByName(db, kind, name)
		switch {
		case err != nil:
			return nil, err
		case id == "" && kind == "role":
			return nil, fmt.Errorf("%q: no role made in the UI has this name", arg)
		case id == "":
			*lost.Servers = append(*lost.Servers, key)
			out = append(out, fmt.Sprintf("%s: no server has this name now; the entries wait for one", arg))
			continue
		case kind == "role":
			rolePins[key] = id
		default:
			serverPins[key] = id
		}
		out = append(out, fmt.Sprintf("%s is the %s with the id %s%s", arg, kind, id, more))
	}
	for key, v := range map[string]any{SettingRolePins: rolePins, SettingServerPins: serverPins, SettingLostPins: lost} {
		raw, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		if err := db.SetSetting(key, string(raw)); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// findByName finds a server, or a role made in the UI, by name (case-insensitive); more describes it. "" = none.
func findByName(db *store.Store, kind, name string) (id, more string, err error) {
	q := `SELECT id,name,'' FROM servers`
	if kind == "role" {
		q = `SELECT id,name,permissions FROM roles WHERE managed_by=''`
	}
	rows, err := db.DB.Query(q)
	if err != nil {
		return "", "", err
	}
	defer rows.Close()
	for rows.Next() {
		var i, n, perms string
		if err := rows.Scan(&i, &n, &perms); err != nil {
			return "", "", err
		}
		if strings.EqualFold(n, name) {
			id, more = i, ""
			if kind == "role" {
				more = ", with the permissions " + perms
			}
		}
	}
	return id, more, rows.Err()
}
