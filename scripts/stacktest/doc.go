// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Package stacktest runs the deployment files for real: the server stack of deploy/compose, the Portainer stacks,
// the backup and restore commands of docs/server-setup.md, and the postgres overlay of deploy/kubernetes on a kind
// cluster. The tests need Docker and carry the build tag stacktest, so `go test ./...` skips them; run them with
// `make stack-test` and `make k8s-test` (CI does, jobs stack-test and k8s-test).
//
// They are tests, not a program, because the mock game server of internal/rcon/rcontest takes a *testing.T.
package stacktest
