<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
# Security policy

## Which versions get fixes

Only the newest release. A fix comes out as a new release; older ones are not patched. Update first, then check
whether the problem is still there.

## How to report a problem

Do not open a public issue or discussion. Use GitHub's private vulnerability reporting: on the repository open
the **Security** tab, then **Report a vulnerability**. Only the maintainers see the report.

Please include:

- the version (`rcon-commander -version`, or the image tag) and how it runs (Windows, Linux, container; SQLite or
  PostgreSQL);
- what you did, what you expected and what happened, with the smallest steps that show it;
- what an attacker gains (for example: read a password, act without a login, take over an account);
- whether you need credit in the release notes, and under what name.

Leave out real passwords, tokens and player identifiers. Do not test against a server you do not own.

## What to expect

We aim to answer within two weeks, and to tell you when a fix is released. A fix is published together with its
release notes; credit goes to you if you want it. We ask you to keep the details private until the fix is out.

What the program stores and how it is protected is described in [docs/database.md](docs/database.md) and
[docs/player-data.md](docs/player-data.md).
