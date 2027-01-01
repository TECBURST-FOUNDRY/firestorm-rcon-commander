# Contributing to Firestorm RCON Commander

Thanks for wanting to help. This page says what the project is, what it is
not, and the rules every change follows. Read it before you open a pull
request. A pull request that ignores these rules is closed, not merged.

## What this project is

Firestorm RCON Commander is a self-hosted web app for people who run
Firestorm dedicated servers. One commander serves one server or a fleet of a
hundred and more:

- a live view of every server: state, map, players, game version
- moderation from the player row: kick, ban, mute, warn, message
- bans that work across servers and can always be lifted
- chat, live log, RCON console, map and round control
- a game update check, and service control where the commander runs next to the
  server
- a phone-first interface in 14 languages (English, German, French, Italian,
  Spanish, Brazilian Portuguese, Russian, Polish, Turkish, Japanese, Korean,
  Simplified Chinese, Hindi, Arabic)
- a privacy mode that hides player IPs and hardware IDs, for streaming and
  screen sharing

It ships as a single Go binary with the Vue UI embedded and stores its data in
SQLite or PostgreSQL. It talks to game servers only through their RCON port.

## What this project is not

- **Not an official Totem Arts product.** Firestorm and its assets belong to
  Totem Arts. This is an independent community tool; do not present it as
  anything else, and do not add their artwork or code.
- **Not a game server, installer or launcher.** The commander controls servers that
  already run. It does not download, patch or crack the game.
- **Not a cheat, anti-cheat or player-tracking tool.** It does not read game
  memory, inject anything into clients, or build profiles of players beyond
  what moderation needs (names, join times and the identifiers the server
  itself reports for bans).
- **Not a public website.** It is an admin tool. It listens on localhost by
  default; remote access goes through a VPN or a TLS reverse proxy the
  operator sets up.
- **Not a hosting business platform.** No billing, customer accounts or
  resale features.

Features outside these lines are declined even when the code is good. If you
are unsure whether an idea fits, open an issue and ask first.

## Ground rules

1. **Every change goes through a pull request into `dev`.** Nobody pushes to
   `dev` or `main` directly, maintainers included.
2. **The CI must be green.** The required check is `ci-ok`. A pull request
   with a red or missing `ci-ok` is not merged, with no exceptions and no
   "it only fails because of …". Fix it or explain in the pull request why the
   check itself is wrong. The CI runs only what your change can break
   (`scripts/ci_plan.py` holds the rules); a draft skips the image and the
   container tests until you mark it ready.
3. **Pull requests are squash-merged** by a maintainer after review. Keep one
   topic per pull request; split unrelated changes.
4. **`main` is the release branch.** It only moves forward from `dev` when a
   release is cut. Never target `main` with a pull request.
5. **Larger changes start with an issue.** New features, new dependencies,
   API changes and anything that touches auth, bans or player data: describe
   the problem and your plan in an issue first, so nobody wastes a weekend on
   something that will not be merged.
   Numbers such as `#92` in code comments that are older than version 0.3.0 mean the tracker from before the
   publication, not the issues here.
6. **Be respectful.** Review comments are about the code, not the person.
   Harassment or abuse ends your participation.

## How to contribute

1. Fork the repository and create a branch from `dev`:
   `feature/<topic>`, `fix/<topic>` or `docs/<topic>`.
2. Make your change, with tests (see below).
3. Run the light checks (one to two minutes; `npm --prefix web ci` once before):

   ```sh
   make check   # gofmt, go vet, linters, secrets, UI types and translations, the tests your change can reach
   ```

   It compares with `origin/dev`; with another name for this repository: `make check BASE=upstream/dev`.
   golangci-lint, gitleaks and actionlint run when they are installed (golangci-lint in the version of
   `.github/actions/tool/action.yml`); otherwise CI runs them.
   CI runs the rest: the whole suite, the builds and everything with containers.

4. Commit with a sign-off (see [Licensing of contributions](#licensing-of-contributions)):

   ```sh
   git commit -s -m "Short summary in the imperative"
   ```

5. Open a pull request against `dev` and fill in the template. Link the issue
   it closes (`Fixes #123`).
6. Answer review comments by pushing new commits to the same branch. Do not
   force-push after a review has started unless the reviewer asks for it.

## What every change needs

**Go (`cmd/`, `internal/`)**

- `gofmt`, `go vet ./...`, `make lint-go` and the tests pass.
- Standard library first. The allowed dependencies are listed in
  [`AGENTS.md`](AGENTS.md); a new one needs a strong reason in the pull request.
- Tests sit next to the code. A bug fix comes with a test that fails without
  the fix. Real game log lines used in tests live in
  `internal/gamelog/testdata/`.
- The API returns error codes, never sentences. Change
  [`docs/api.md`](docs/api.md), `internal/api` and `web/src/api` together.

**UI (`web/`)**

- `make lint-web` passes: ESLint and the format of Prettier (`make fmt` writes it).
- Every user-facing string goes through vue-i18n. Add the key to
  `web/src/locales/en.json` first, then to every other file in
  `web/src/locales/`. All 14 files stay complete; `npm run i18n:check` fails otherwise. If you cannot
  translate, copy the English text and say so in the pull request.
- Phone first: check every screen you touch at 375 px width, then on a wide
  desktop, in light and dark theme. The layout rules are in
  [`docs/design.md`](docs/design.md#layout).
- Player IPs, HWIDs, UUIDs and SteamIDs are rendered only through the
  `Sensitive` component or the text masker, so privacy mode covers them.
- Screenshots in a pull request use mock data or privacy mode. Never post real
  player identifiers.

**Security**

- Never log or return RCON passwords, account passwords or session tokens.
- Every API route checks the caller's permissions.
- GitHub Actions are pinned to a full commit SHA.

**Docs**

- Update the README, `docs/design.md` or `docs/api.md` when behaviour,
  flags or the API change.

## Translations

The UI speaks 14 languages. English is the source and German is maintained by
the project owner. All other translations (fr, it, es, pt-BR, ru, pl, tr, ja,
ko, zh-CN, hi, ar) were produced without review by a native speaker, so expect
wrong or clumsy wording, especially for game and moderation terms. Corrections
are welcome and need no code:

1. Edit the string in `web/src/locales/<code>.json`. Keep the `{placeholders}`
   exactly as they are, and keep the plural forms separated by ` | `: two for
   most languages, three for Russian and Polish (one | few | many), six for
   Arabic (zero | one | two | few | many | other), one for Japanese, Korean and
   Chinese. `\u2066`, `\u2068` and `\u2069` in `ar.json` keep a Latin piece such as a path
   or an option in its own order; leave them around it.
2. Run `npm --prefix web run i18n:check` (and `npm --prefix web test`).
3. Open a pull request into `dev` and say which language you speak.

A new language needs an entry in `web/src/i18n/languages.json` (name in its own
language, flag, number of plural forms; `"dir": "rtl"` for a language written
from right to left, `intl` for the tag that dates and numbers are written with, and
`comma` when lists are not joined with `, `), a flag from
[flag-icons](https://github.com/lipis/flag-icons) in `web/src/i18n/flags.ts`,
the plural rule in `web/src/i18n/plural.ts` if it is not one of those there, and
a complete locale file; open an issue first.

## Reporting bugs and ideas

Open an issue. For a bug, write what you did, what you expected and what
happened, plus the commander version (`rcon-commander -version`) and the relevant
log lines with player identifiers removed.

## Reporting security problems

Do **not** open a public issue. Use GitHub's private vulnerability reporting
(*Security* tab → *Report a vulnerability*). You will get an answer, and credit
in the release notes if you want it. Which versions get fixes, what to include and
when to expect an answer: [SECURITY.md](SECURITY.md).

## Licensing of contributions

The project is licensed under the [GNU AGPL-3.0](LICENSE) (`AGPL-3.0-only`).
By contributing you agree that your contribution is licensed under the same
terms.

Every commit needs a `Signed-off-by:` line (`git commit -s`). With it you
certify the [Developer Certificate of Origin](https://developercertificate.org/):
you wrote the change or have the right to submit it under this license.
Pull requests with unsigned-off commits are not merged.

New source files start with a license header:

```go
// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors
```

(`//` for Go and TypeScript, `<!-- … -->` for Vue templates and HTML.)
