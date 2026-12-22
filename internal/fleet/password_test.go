// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package fleet

import (
	"errors"
	"strings"
	"testing"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rcon/rcontest"
)

// A password with a line break would send a second command to whatever listens on the address.
func TestPasswordWithControlCharactersOrTooLongIsRefused(t *testing.T) {
	f, _, _ := newFleet(t)
	srv := rcontest.New(t, "pw")
	bad := []string{"pw\nPING", "pw\rx", "pw\x00x", "pw\x1bx", "pw\x7f", strings.Repeat("p", 257)}
	for _, pw := range bad {
		in := input("Bad", srv.Port())
		in.Password = pw
		var ie *InvalidError
		if _, err := f.Add(in); !errors.As(err, &ie) || ie.Field != "password" {
			t.Errorf("add with %q: %v", pw, err)
		}
	}
	ok := input("Good", srv.Port())
	ok.Password = strings.Repeat("p", 256)
	sum, err := f.Add(ok)
	if err != nil {
		t.Fatalf("a password of 256 bytes: %v", err)
	}
	for _, pw := range bad {
		pw := pw
		var ie *InvalidError
		if _, err := f.Update(sum.ID, Patch{Password: &pw}); !errors.As(err, &ie) || ie.Field != "password" {
			t.Errorf("update to %q: %v", pw, err)
		}
	}
}
