// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package fleet

import (
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"strings"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

// The tags of a server have one owner: the UI (servers.tags) or the config file. The config apply writes them in
// its own transaction (SetTagsTx), then calls ReloadTags once it committed.

// ValidTag says whether a tag is acceptable (the UI's rule).
func ValidTag(t string) bool { return tagRe.MatchString(t) }

// TagsManaged says whether the config file owns the tags of a server.
//
// A database that does not answer reads as "managed": the careful answer for the UI, which then does not change the
// tags. A decision that changes tags (the config apply) uses TagsManagedErr.
func (f *Fleet) TagsManaged(id string) bool {
	m, err := f.TagsManagedErr(id)
	if err != nil {
		return !errors.Is(err, sql.ErrNoRows)
	}
	return m
}

// TagsManagedErr is TagsManaged with the error: a failed read is never an answer.
func (f *Fleet) TagsManagedErr(id string) (bool, error) {
	var n int
	if err := f.db.DB.QueryRow(`SELECT tags_managed FROM servers WHERE id=?`, id).Scan(&n); err != nil {
		return false, err
	}
	return n != 0, nil
}

// IDByName finds a server by name (case-insensitive).
func (f *Fleet) IDByName(name string) (string, bool) { return f.nameTaken(name, "") }

// SetTagsTx stores the tags of a server and who owns them. The tags are validated like the UI's.
func (f *Fleet) SetTagsTx(tx *sql.Tx, id string, tags []string, managed bool) error {
	tags = NormTags(tags)
	for _, t := range tags {
		if !tagRe.MatchString(t) || strings.TrimSpace(t) != t {
			return &InvalidError{"tags"}
		}
	}
	if len(tags) > 20 {
		return &InvalidError{"tags"}
	}
	raw, _ := json.Marshal(tags)
	_, err := tx.Exec(`UPDATE servers SET tags=?, tags_managed=? WHERE id=?`, string(raw), boolInt(managed), id)
	return err
}

// ReloadTags re-reads the tags of the given servers from the database into the running instances, after a
// transaction wrote them, and tells the fleet's listeners (a tag change ends the sessions that depend on tags).
func (f *Fleet) ReloadTags(ids []string) {
	changed := false
	for _, id := range ids {
		in, ok := f.Get(id)
		if !ok {
			continue
		}
		var raw string
		var managed int
		var tags []string
		err := f.db.DB.QueryRow(`SELECT tags,tags_managed FROM servers WHERE id=?`, id).Scan(&raw, &managed)
		if err == nil {
			err = store.ReadJSON(raw, &tags)
		}
		if err != nil {
			// the running instance keeps the tags it has (the last known): permissions of tag-scoped users follow them
			log.Printf("fleet: cannot re-read the tags of server %s: %v", id, err)
			continue
		}
		c := in.Config()
		if sameTags(c.Tags, tags) && c.TagsManaged == (managed != 0) {
			continue
		}
		tagsChanged := !sameTags(c.Tags, tags)
		c.Tags, c.TagsManaged = NormTags(tags), managed != 0
		if in.Reconfigure(c) == nil {
			changed = changed || tagsChanged
			f.publish(Event{Name: "server", Data: in.Summary()})
		}
	}
	if changed && f.OnTagsChange != nil {
		f.OnTagsChange()
	}
}
