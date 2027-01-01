.PHONY: help vet-windows dev ui build build-targets dist licenses licenses-check test fmt vet fmt-check go-test go-test-postgres web-check vuln check-pins check-runners check-cleanup next-version lint lint-go lint-go-version lint-web lint-workflows secrets secrets-history deploy-check stack-test browser-test k8s-test check ci clean

# One entrypoint per check: CI calls exactly these targets (.github/workflows/ci.yml).

# This list: every target with the first sentence of the comment above it.
help:
	@awk '/^# /{ c = c substr($$0, 2); next } /^[a-z][a-z0-9-]*:([^=]|$$)/{ sub(/:.*/, ""); sub(/^ /, "", c); i = index(c ". ", ". "); printf "%-18s %s\n", $$0, substr(c, 1, i - 1); c = "" } /^$$/{ c = "" }' Makefile

# Version stamped into the binary: the tag on release builds, else tag-commits-hash.
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

# API on :8790 plus the Vite dev server (proxy to the API) when the UI exists.
dev:
	mkdir -p data
	@if [ -f web/package.json ]; then npm --prefix web run dev & fi; \
	go run ./cmd/rcon-commander -listen 127.0.0.1:8790 -data ./data

# The platforms of a release (os/arch). Built without cgo: the program is pure Go. Windows gets a zip, the others a tar.gz.
TARGETS ?= linux/amd64 linux/arm64 windows/amd64
LDFLAGS = -s -w -X main.version=$(VERSION)

# UI build (only when web/package.json exists).
ui:
	@if [ -f web/package.json ]; then npm --prefix web ci && npm --prefix web run build; fi

# The binary with the UI embedded, for this computer.
build: ui
	go build -trimpath -ldflags "$(LDFLAGS)" -o bin/rcon-commander ./cmd/rcon-commander

# Proof that every release platform still compiles (go build only, nothing is written). CI runs it on every change.
build-targets:
	@set -e; for t in $(TARGETS); do \
		echo "go build $$t"; \
		CGO_ENABLED=0 GOOS=$${t%/*} GOARCH=$${t#*/} go build -trimpath -ldflags "$(LDFLAGS)" -o /dev/null ./cmd/rcon-commander; \
	done

# The release downloads: one archive per target in dist/ plus SHA256SUMS. release.yml and developers run this same
# target, with the flags and the version stamp of `make build`. When web/dist is current, skip the UI build: make -o ui dist
dist: ui licenses-check
	@set -e; mkdir -p dist/bin; rm -f dist/*.zip dist/*.tar.gz dist/SHA256SUMS; for t in $(TARGETS); do \
		os=$${t%/*}; arch=$${t#*/}; exe=rcon-commander; if [ "$$os" = windows ]; then exe=rcon-commander.exe; fi; \
		echo "build $$t"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -trimpath -ldflags "$(LDFLAGS)" -o dist/bin/$$os-$$arch/$$exe ./cmd/rcon-commander; \
		go run ./scripts/dist pack -version "$(VERSION)" -os $$os -arch $$arch -bin dist/bin/$$os-$$arch/$$exe -out dist; \
	done
	@$(CLEAN_DIST_BIN)
	go run ./scripts/dist sums -out dist

# THIRD_PARTY_LICENSES.md: the licence texts of the Go modules linked into the program, of the Go standard library and of
# the npm packages in the UI bundle (scripts/licenses). It reads web/node_modules: run `npm --prefix web ci` first.
licenses:
	go run ./scripts/licenses

# Fails when THIRD_PARTY_LICENSES.md is not what `make licenses` writes now (a dependency came or went, or its
# licence text changed).
licenses-check:
	go run ./scripts/licenses -check

# Go tests with the race detector, and the checks of the UI.
test:
	go vet ./...
	go test -race ./...
	@if [ -f web/package.json ]; then npm --prefix web run typecheck && npm --prefix web test && npm --prefix web run i18n:check; fi

# Writes the format: gofmt for Go, Prettier for the UI and the browser test. Twice: after the first run Prettier still changes a few templates.
fmt:
	gofmt -w cmd internal web
	npm --prefix web run format

# go vet on every package.
vet:
	go vet ./...

# Fails when a Go file is not formatted.
fmt-check:
	@test -z "$$(gofmt -l cmd internal web)" || { gofmt -l cmd internal web; echo "gofmt: files above need formatting"; exit 1; }

# The Go tests of PACKAGES with the race detector. CI passes the packages a change can break (scripts/ci_plan.py packages).
PACKAGES ?= ./...
RACE ?= -race
go-test:
	go test $(RACE) $(PACKAGES)

# The same suite on PostgreSQL 15 or later: every test directory gets its own schema in the database of
# PANEL_TEST_DATABASE_URL (a throwaway database; the tests drop what they make).
go-test-postgres:
	@test -n "$$PANEL_TEST_DATABASE_URL" || { echo "go-test-postgres: set PANEL_TEST_DATABASE_URL, e.g. postgres://user:password@127.0.0.1:5432/rcon_test?sslmode=disable"; exit 1; }
	go test $(RACE) $(PACKAGES)

# ESLint, Prettier, typecheck, unit tests and the i18n key check of the UI (no build; `make build` builds it).
web-check: lint-web
	npm --prefix web run typecheck
	npm --prefix web test
	npm --prefix web run i18n:check

# Vulnerable dependencies reachable from this code (Go) and shipped UI packages (npm).
vuln:
	go run golang.org/x/vuln/cmd/govulncheck@v1.8.0 ./...
	npm --prefix web audit --omit=dev --audit-level=high

# Every non-local action is pinned to a full commit SHA.
check-pins:
	@bad="$$(grep -rnE 'uses: [^./][^@]*@' .github/workflows .github/actions | grep -vE '@[0-9a-f]{40}( |$$)' || true)"; \
	if [ -n "$$bad" ]; then echo "unpinned actions:"; echo "$$bad"; exit 1; fi

# actionlint reads a copy (in the temp folder of the system) in which our own actions stand as "./...": 1.7.12, the
# latest, does not know GitHub's "$/..." and would not check their inputs. The second run proves that it does: a wrong
# input name has to be found. Once actionlint knows "$/", this is `actionlint` alone.
lint-workflows:
	@set -e; t="$$(mktemp -d)"; mkdir "$$t/.git"; cp -R .github "$$t/"; \
	find "$$t/.github" -name '*.yml' -exec sed -i 's#uses: \$$/#uses: ./#' {} +; \
	cd "$$t"; actionlint; \
	printf 'on: push\njobs:\n  a:\n    runs-on: ubuntu-24.04\n    steps:\n      - uses: ./.github/actions/tool\n        with: {nmae: x}\n' > .github/workflows/planted.yml; \
	actionlint .github/workflows/planted.yml 2>&1 | grep -q 'input "nmae" is not defined' || { echo "actionlint does not check the inputs of our own actions"; exit 1; }

# Every job runs on our own runners. An exception says why on the same line ("# hosted: ...").
check-runners:
	python3 scripts/ci_plan.py runners

# Everything a workflow stores has a lifetime, and the check itself finds what it should.
check-cleanup:
	@r="$$(python3 scripts/ci-cleanup-guard.py --self-test)" || { echo "$$r"; exit 1; }
	python3 scripts/ci-cleanup-guard.py

# The number the next release gets, from the commits since the last one. It goes into VERSION.
next-version:
	@python3 scripts/release_version.py next

# Mistakes in the Go code: golangci-lint with .golangci.yml. The second run reads the files that only Windows compiles.
# At most 2 at once and a soft memory limit: the programs then need 1.2 GiB of the 2 GiB of the CI job.
LINT_GO = GOMEMLIMIT=1200MiB golangci-lint run -c .golangci.yml --concurrency 2
lint-go: lint-go-version
	$(LINT_GO)
	@p="$$($(WINDOWS_PACKAGES))"; test -n "$$p" || { echo "lint-go: no packages for Windows"; exit 1; }; \
	set -x; GOOS=windows CGO_ENABLED=0 $(LINT_GO) $$p

# The packages that have other files on Windows than on Linux (_windows.go, but also a build tag such as !unix).
GO_FILES = go list -f '{{with .GoFiles}}{{$$.Dir}} {{.}}{{end}}' ./...
WINDOWS_PACKAGES = { GOOS=linux $(GO_FILES) && GOOS=windows $(GO_FILES); } | sort | uniq -u | sed "s|^$$PWD/\([^ ]*\) .*|./\1|" | sort -u

# go vet for Windows on the packages that have files of their own there. It compiles what lint-go needs (the job warm-cache of CI).
vet-windows:
	@p="$$($(WINDOWS_PACKAGES))"; test -n "$$p" || { echo "vet-windows: no packages for Windows"; exit 1; }; \
	set -x; GOOS=windows CGO_ENABLED=0 go vet $$p

# Fails when golangci-lint is not the version of .github/actions/tool. Another one finds other things than CI.
lint-go-version:
	@want="$$(sed -n 's#.*/golangci-lint/releases/download/v\([0-9.]*\)/.*#\1#p' .github/actions/tool/action.yml)"; \
	have="$$(golangci-lint version --short 2>/dev/null || echo none)"; \
	test "$$want" = "$$have" || { echo "golangci-lint: $$have is installed, CI uses $$want (github.com/golangci/golangci-lint/releases)"; exit 1; }

# Mistakes in the code of the UI (ESLint with web/eslint.config.js) and its format (Prettier with web/.prettierrc.json).
lint-web:
	npm --prefix web run lint
	npm --prefix web run format:check

# All linters and the secret scan.
lint: lint-go lint-web lint-workflows secrets

# Secrets in the files of the current commit and in what is staged: gitleaks with .gitleaks.toml. Git hands it the files
# as one commit without a parent (an object nothing refers to), so neither node_modules nor a .env is read. Values are
# never printed.
#
# After an error of git, gitleaks says "0 commits scanned" and ends with 0: SCAN then fails. The rules skip some files by
# their name, so the ones of them that people write in are read as text without a name. Not go.sum: its checksums look
# like keys.
GITLEAKS_OPTIONS = --no-banner --redact --ignore-gitleaks-allow -v -c .gitleaks.toml
GITLEAKS = gitleaks git $(GITLEAKS_OPTIONS)
SCAN = scan() { out="$$($(GITLEAKS) "$$@" . 2>&1)"; rc=$$?; echo "$$out"; test $$rc = 0 || return $$rc; \
	if echo "$$out" | grep -q 'ERR' || ! echo "$$out" | grep -q '[1-9][0-9]* commits scanned'; then echo "gitleaks could not read the commits"; return 1; fi; }; scan
SKIPPED_BY_NAME = .gitleaks.toml go.mod web/package-lock.json
NOBODY = GIT_AUTHOR_NAME=x GIT_AUTHOR_EMAIL=x GIT_COMMITTER_NAME=x GIT_COMMITTER_EMAIL=x
secrets:
	@c="$$($(NOBODY) git commit-tree -m 'files to scan' 'HEAD^{tree}')" || exit 1; $(SCAN) --log-opts="$$c"
	@$(GITLEAKS) --pre-commit --staged .
	@for f in $(SKIPPED_BY_NAME); do t="$$(git show ":$$f")" && printf '%s\n' "$$t" | gitleaks stdin $(GITLEAKS_OPTIONS) -l warn || { echo "in $$f"; exit 1; }; done

# Secrets in every commit this clone has, also what only a merge commit brought in. Weekly in CI, there with the commits
# of all pull requests (.github/workflows/security.yml).
secrets-history:
	@test "$$(git rev-parse --is-shallow-repository)" = false || { echo "secrets-history: this is a shallow clone"; exit 1; }
	@$(SCAN) --log-opts="--all --diff-merges=first-parent"

# The container image and its deployment files: Dockerfile lint, the Kubernetes
# base and its overlays rendered and validated against the API schema (the CloudNativePG
# Cluster is a custom resource: skipped by name), the Compose and Portainer files, the
# example configuration file. Needs hadolint, kubectl and docker compose; the image itself is
# built by CI.
KUBERNETES_VERSION ?= 1.37.0
# a kubeconform on the PATH is used (CI installs the same version), else it is built
KUBECONFORM = $(shell command -v kubeconform || echo go run github.com/yannh/kubeconform/cmd/kubeconform@v0.8.0) -strict -summary -kubernetes-version $(KUBERNETES_VERSION)
deploy-check:
	hadolint Dockerfile
	@bad="$$(grep -rn 'pg_isready' deploy scripts/stacktest/k8s | grep -vE 'pg_isready,? -h,? 127\.0\.0\.1' || true)"; \
	if [ -n "$$bad" ]; then echo "pg_isready without -h also passes for the temporary server of the first start:"; echo "$$bad"; exit 1; fi
	kubectl kustomize deploy/kubernetes | $(KUBECONFORM) -
	@set -e; for o in postgres postgres-cnpg; do \
		echo "overlay $$o"; \
		kubectl kustomize deploy/kubernetes/overlays/$$o | $(KUBECONFORM) -skip Cluster -; \
	done
	$(KUBECONFORM) deploy/kubernetes/examples
	docker compose -f deploy/compose/compose.yaml config -q
	DOMAIN=rcon.example.org docker compose --project-directory deploy/compose -f deploy/compose/compose.server.yaml config -q
	DOMAIN=rcon.example.org PROXY_TRUSTED=172.18.0.5 docker compose --project-directory deploy/compose -f deploy/compose/compose.server.yaml -f deploy/compose/compose.external-proxy.yaml config -q
	DOMAIN=rcon.example.org POSTGRES_PASSWORD=x PANEL_SETUP_CODE=x docker compose -f deploy/portainer/compose.server.yaml config -q
	PANEL_SETUP_CODE=x docker compose -f deploy/portainer/compose.simple.yaml config -q
	go run ./scripts/stacktest/checkconfig deploy/config.example.yaml

# The server stack of deploy/compose, the Portainer stacks and the backup and restore of docs/server-setup.md,
# run for real: needs Docker. Builds the image from this checkout (or uses STACKTEST_IMAGE). Every check is a line
# in the log; see scripts/stacktest.
stack-test:
	go test -tags stacktest -count=1 -timeout 14m -v -run 'TestServerStack|TestPostgresMajor|TestPortainer' ./scripts/stacktest

# The UI operated in a browser against the real program; only the game server is simulated (scripts/browsertest/run.sh).
# Tests bin/rcon-commander, which it builds first, in the browser that Playwright installs (once:
# `cd scripts/browsertest && npm ci && npx playwright install --only-shell chromium`) or in BROWSERTEST_BROWSER (the path of a
# Chromium). With BROWSERTEST_IMAGE it tests that image, in a browser image (needs Docker).
browser-test: $(if $(BROWSERTEST_IMAGE),,build)
	npm --prefix scripts/browsertest ci --ignore-scripts --no-audit --no-fund
	scripts/browsertest/run.sh

# The postgres overlay on a kind cluster with Pod Security restricted: needs Docker, kind and kubectl.
k8s-test:
	go test -tags stacktest -count=1 -timeout 14m -v -run 'TestKubernetes' ./scripts/stacktest

# Before a push, one to two minutes: format, vet, linters, secrets, types, translations, the pipeline's own rules, and the tests the change
# can reach compared with BASE. The whole suite, the builds and everything with containers run in CI. A tool that is not
# installed (golangci-lint also: in another version) is named and left to CI.
BASE ?= origin/dev
check: fmt-check vet check-pins check-runners check-cleanup
	python3 scripts/ci_plan.py --self-test
	python3 scripts/release_version.py --self-test
	@if command -v actionlint > /dev/null; then $(MAKE) --no-print-directory lint-workflows; else echo "actionlint is not installed: CI checks the workflow files"; fi
	@if $(MAKE) --no-print-directory lint-go-version 2> /dev/null; then $(MAKE) --no-print-directory lint-go; else echo "golangci-lint did not run: CI does it"; fi
	@if command -v gitleaks > /dev/null; then $(MAKE) --no-print-directory secrets; else echo "gitleaks is not installed: CI looks for secrets"; fi
	$(MAKE) --no-print-directory lint-web
	@p="$$(python3 scripts/ci_plan.py packages --since $(BASE))" || exit 1; if [ -n "$$p" ]; then go test -p 2 $$p; fi
	npm --prefix web run typecheck
	npm --prefix web test -- --changed $(BASE) --passWithNoTests
	npm --prefix web run i18n:check

# The complete set that needs no containers, as CI runs it (golangci-lint, gitleaks and actionlint have to be installed).
ci: fmt-check vet lint-go secrets check-pins check-runners check-cleanup lint-workflows go-test web-check licenses-check build
	python3 scripts/ci_plan.py --self-test
	python3 scripts/release_version.py --self-test

# Removes what the targets above build, by name: a binary started from bin or dist keeps its data in a folder next to it
# (cmd/rcon-commander/easystart.go). Nothing runs in web/dist, so there everything goes that git ignores.
clean:
	rm -f bin/rcon-commander dist/rcon-commander_*.zip dist/rcon-commander_*.tar.gz dist/SHA256SUMS
	@$(CLEAN_DIST_BIN)
	@rmdir bin dist 2>/dev/null || true
	git clean -fdXq -- web/dist

# The binaries `make dist` packs, and their folders once they are empty.
CLEAN_DIST_BIN = rm -f dist/bin/*/rcon-commander dist/bin/*/rcon-commander.exe; rmdir dist/bin/* dist/bin 2>/dev/null || true
