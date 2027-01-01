# Firestorm RCON Commander — working rules

The Firestorm RCON Commander (short name **FRC**: home screen, browser tab) is a web panel for many Firestorm dedicated servers: one Go binary
(`cmd/rcon-commander`, `internal/...`) with an embedded Vue 3 + TypeScript UI (`web/`).
Design: `docs/design.md`. API contract: `docs/api.md` (change it together with
`internal/api` and `web/src/api`).

## Rules

- `VERSION` holds the number of the newest or next release. The pull request that prepares a release raises it to what `make next-version` says (from the commit titles, so they follow Conventional Commits), and the image of that commit already carries the number. Once that commit is on `main` and everything is green, CI tags it, attaches the archives to a draft release and gives the image its version, `<major>.<minor>` and `latest`. So the decision to release is the push to `main`: from then on `latest` is the new version; the draft only holds back the release page with its text and downloads. Nobody pushes a tag by hand. `lint` refuses a `VERSION` that is too low.
- Branches: `feature/...` -> PR into `dev` -> squash on green CI. `main` is
  production; `dev` -> `main` only by fast-forward. Signed commits.
- CI (`.github/workflows/ci.yml`) runs on a pull request what the change can break, on `dev` all quick jobs (the expensive ones only when their inputs changed and the pull request did not have them green with the same content); `scripts/ci_plan.py` decides, its self-test runs in every CI run. A new job, a new folder, or a test that reads a file outside its package goes into its tables. `main` runs everything once per commit, and a release needs that run. Jobs run on our own runners (`make check-runners`), on the smallest class that fits; an exception says why on its `runs-on` line. Tools and their checksums: `.github/actions/tool`. Above `jobs:` in `ci.yml` stands what must never happen and which test stops it: a new risk or a new expensive check gets a row there, seen red with a real fault.
- Go: standard library first. Allowed deps: `modernc.org/sqlite`, `github.com/jackc/pgx/v5` (PostgreSQL as the other database, through `database/sql`; `docs/database.md`),
  `golang.org/x/crypto`, `golang.org/x/sys` (the lock of the data folder on Windows), `github.com/coreos/go-oidc/v3` and `golang.org/x/oauth2` (login providers; go-jose comes with go-oidc), `github.com/go-webauthn/webauthn` (passkeys; the spec names it), `rsc.io/qr` (the QR code of the enrolment, made locally), `go.yaml.in/yaml/v3` (the configuration file; MIT/Apache-2.0, already part of the module graph through the passkey library; only its node tree is used, so every error has a line and column). TOTP is written with the standard library; `github.com/descope/virtualwebauthn` is for tests only. Anything else needs a reason in the PR.
- Before a push: `make check` (one to two minutes: format, vet, linters, secrets, types, the tests the change can reach). The whole suite, builds and containers run in CI. Everything a workflow stores has a lifetime (`make check-cleanup`). Tests next to the code;
  real game log lines live in `internal/gamelog/testdata/`.
- UI: every user-facing string goes through vue-i18n; keys in
  `web/src/locales/en.json` first, then every other locale file (14 in all, listed
  in `web/src/i18n/languages.json`; all always complete, with the plural forms
  of the language; `npm run i18n:check` fails on missing keys). Only `en` is in
  the initial bundle, the others load on demand.
- Direction: start and end, never left and right (`src/lib/direction.test.ts` fails on them); names and game text
  stand in `dir="auto"` or `<bdi>` and go through `bidiSafe()`, in a text put together in a script in `iso()`. `docs/design.md`, "Direction".
- The API returns error codes, never sentences (see `docs/api.md`).
- Sensitive player data (IP, HWID, UUID, SteamID) is rendered only through
  the `Sensitive` component or the text masker, so privacy mode covers it.
- Phone first: check every screen at 360 px, 375 px and 414 px wide, then at 1440 px. Narrower than 360 px is not supported (`NarrowNotice.vue`). Layout rules, sizes and building blocks (`.list`, `FilterSheet`, `usePicked`): `docs/design.md`, "Layout"; from 1024 px (shell, `DataTable`, `DetailPane`, address state, shortcuts, bulk actions) its part "Desktop".
- CSS classes of our own go into `@layer components`, resets into `@layer base`: unlayered CSS beats every Tailwind utility.
- Every route is registered through `Server.route` with its permission and scope source (`internal/api/authz.go`); a test fails on any other registration. Identifiers go to a principal only with `players.view_identifiers` on that server, else as opaque keys (`internal/privacy`).
- Every query runs on both databases (SQLite and PostgreSQL): one SQL text, `?` markers, `RETURNING id` (`store.InsertID`) instead of `LastInsertId`, `store.IsUnique` instead of matching an error text, `st.JSONEach` where SQLite has `json_each` (`st.AmongEach` for a column that has to be found through an index); no `rowid`, no `INSERT OR`, no SQLite-only functions. A database error is never read as "none", "off" or "first start": decide with the `...Err` variant (`Store.SettingErr`, `UserOfErr`, `HasSecondFactorErr`) and let the API answer 503 `internal` (`writeInternal`). Tests open databases through `storetest.Open`; `storetest.Fail`/`FailTable` make exactly one lookup fail, `FailNth`/`FailNthTable` the nth one only (the others pass), `FailRows` a read that breaks halfway, `FailCommit` a commit whose answer is lost, `Hang` a database that does not answer (a statement with a deadline ends at it), `PauseAfter` a read whose answer is held back while the test changes something. Free text of players and requests goes through `store.CleanText` before it is stored (NUL and invalid UTF-8 are refused by PostgreSQL). Nothing waits for the database without a deadline (`internal/store/pgdriver.go`); enforcing a ban never waits for it.
- Never log or return RCON passwords, the admin password or session tokens.
- Linters find mistakes, not taste: `.golangci.yml` (Go), `web/eslint.config.js` (UI), zero findings. The format is made by gofmt and Prettier (`make fmt`), never by hand; an event handler in a template with more than one statement is a function (`() => { … }`), Prettier breaks the other form. A space between two elements that has to be seen is `{{ ' ' }}`: at a line break Vue drops a plain one. A finding is fixed; a wrong one gets `//nolint:name // reason` or `eslint-disable-next-line rule -- reason` on its line, a whole class an exclusion with its reason in the configuration. A test value that looks like a secret gets an entry for that value in that file in `.gitleaks.toml`; real ones never enter the repository, its history is public.

## Commands

- `make dev` — Go API on :8790 + Vite dev server with proxy
- `make build` — UI build, then `go build` with the UI embedded -> `bin/rcon-commander`
- `make go-test-postgres` — the Go tests on PostgreSQL (needs `PANEL_TEST_DATABASE_URL`, a throwaway database)
- `make deploy-check` — the deployment files (needs hadolint, kubectl and docker compose; no cluster); `make stack-test` and `make k8s-test` run them for real (Docker, kind): CI does both when their inputs change and on `main`
- `make browser-test` — operates the UI in a browser against the real program, with a simulated game server (`scripts/browsertest`; the browser once: `cd scripts/browsertest && npm ci && npx playwright install --only-shell chromium`, or `BROWSERTEST_BROWSER=/path/to/chromium`). `BROWSERTEST_IMAGE=...` tests an image instead (Docker), as CI does. One path per flow that matters; a rule gets a Go or unit test. Any error in the page fails it, an answer like 401 has to be named in its step
- `make licenses` — writes `THIRD_PARTY_LICENSES.md` after a dependency changed (`make licenses-check` in CI)
- `make lint` — golangci-lint (the version of `.github/actions/tool`), ESLint, actionlint, gitleaks; `make help` lists all targets, `make clean` removes what they built
- `make test` — Go tests, UI type check, unit tests, i18n check
