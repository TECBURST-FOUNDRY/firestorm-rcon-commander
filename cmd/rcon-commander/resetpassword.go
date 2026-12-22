// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/auth"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

// resetPassword is -reset-password NAME. Next to -reset-two-factor and -restore-admin it is the way back in for an
// owner who forgot the password or whose password somebody else changed.
var resetPassword = flag.String("reset-password", "", "make a one-time link (valid 7 days) with which this local user chooses a new password, stop the old password at once, turn passkey login off (a passkey stays as a second factor), end its sessions and API tokens, print the link and exit: the way back in for an owner who forgot the password; run it on the host, with the commander stopped or running, and again if the link is lost; the address in the link is -public-url if you give it")

// resetUserPassword makes the host's invite for a local account and prints its link. It never prints or sets a
// password: the person sets one through the link. The old password stops working at once and the sessions and API
// tokens of the account end, because the old password may be known to someone else. It can be run again when the
// link is lost. It needs a commander's database (it never starts an install).
func resetUserPassword(dataDir, dbURL, publicURL, username string, out io.Writer) error {
	st, err := openForRecovery(dataDir, dbURL)
	if err != nil {
		return err
	}
	defer closeRecovery(st)
	var users int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&users); err != nil {
		return err
	}
	if users == 0 {
		return fmt.Errorf("%s holds no users: this command repairs an install, it never makes one", dataDir)
	}
	au, _, err := auth.NewWithOptions(st, dataDir, auth.Options{Recovery: true})
	if err != nil {
		return err
	}
	u, ok, err := au.UserByNameErr(strings.TrimSpace(username))
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("no user %q", username)
	}
	addAudit, done := commandLineAudit(st, au)
	defer done()
	token, inv, err := au.HostPasswordReset(u.ID)
	switch {
	case errors.Is(err, auth.ErrProviderUser):
		return fmt.Errorf("%s logs in at a login provider and has no password here", u.Username)
	case errors.Is(err, auth.ErrAccountDisabled):
		return fmt.Errorf("%s is disabled: nobody can use a new password until it is enabled (for the account admin: -restore-admin)", u.Username)
	case errors.Is(err, auth.ErrNoPasswordLogin):
		return fmt.Errorf("password login is off and %s is not the break-glass account: switch it on first (-enable-local-login)", u.Username)
	case err != nil:
		return err
	}
	addAudit(audit.InviteCreate, u.Username, "password reset: one-time link made; the old password stopped, sessions and API tokens ended")
	base := strings.TrimRight(strings.TrimSpace(publicURL), "/")
	fmt.Fprintf(out, "one-time link for %s to choose a new password (works once, until %s):\n\n  %s/invite#%s\n\n", u.Username, inv.ExpiresAt.Format("2006-01-02 15:04 MST"), base, token)
	if base == "" {
		fmt.Fprintln(out, "put the address of the commander in front of it, for example http://127.0.0.1:8790")
	}
	fmt.Fprintf(out, "the old password of %s stopped working just now, and its sessions and API tokens have ended; a running commander reads the change by itself\n", u.Username)
	fmt.Fprintln(out, "if the link is lost, run the command again: it makes a new link and the old one stops")
	return nil
}

// commandLineAudit writes what a recovery command does into the audit log, as "the command line" (no account): the
// tokens it ends (through the service's hook) and, with add, the command's own row. done writes what still waits and
// says so when the database refused it.
func commandLineAudit(st *store.Store, au *auth.Service) (add func(action, target, detail string), done func()) {
	lg := audit.New(st)
	add = func(action, target, detail string) {
		lg.Add(audit.Entry{Actor: auth.HostInviteBy, Action: action, Target: target, Detail: detail})
	}
	au.OnTokensRevoked = func(ids []string) {
		for _, id := range ids {
			add(audit.TokenRevoke, id, "ended by a recovery command on the command line")
		}
	}
	return add, func() {
		if n := lg.Flush(); n > 0 {
			fmt.Fprintf(os.Stderr, "warning: %d audit row(s) could not be written\n", n)
		}
	}
}
