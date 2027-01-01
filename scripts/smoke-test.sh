#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-only
# Copyright (C) 2026 TECBURST and contributors
#
# Runs the container image the way deploy/ does and checks a first start: scripts/smoke-test.sh IMAGE
set -euo pipefail
docker run -d --name rc --read-only --cap-drop=ALL --security-opt no-new-privileges \
  -p 127.0.0.1:18780:8780 -v rc-data:/data "$1"
trap 'docker logs rc || true; docker rm -f rc >/dev/null; docker volume rm rc-data >/dev/null' EXIT
fail() { echo "::error::$1"; exit 1; }
wait_health() {
  for _ in $(seq 1 30); do
    if curl -sf http://127.0.0.1:18780/api/health | grep -q '"ok":true'; then return 0; fi
    sleep 1
  done
  fail "/api/health did not answer"
}
code() { docker cp rc:/data/setup-code - | tar -xO; }

# the image's own health check (HEALTHCHECK, the binary asks /api/health); the first probe runs after 10 s
wait_healthy() {
  for _ in $(seq 1 60); do
    if [[ $(docker inspect -f '{{.State.Health.Status}}' rc) == healthy ]]; then return 0; fi
    sleep 1
  done
  docker inspect -f '{{json .State.Health}}' rc
  fail "the health check of the image did not turn healthy"
}

wait_health
wait_healthy
[[ $(docker inspect -f '{{.Config.User}}' rc) == 65532:65532 ]] || fail "image does not run as 65532"
# the program warns when other accounts can look into its data folder; a new volume takes the mode from the image
if docker logs rc 2>&1 | grep -F 'is open to other accounts'; then fail "the data folder of the image is open to others"; fi
# a fresh install writes a one-time setup code; the data volume keeps it across a restart
first=$(code)
[[ ${#first} -ge 20 ]] || fail "no setup code written"
docker restart rc >/dev/null
wait_health
[[ $(code) == "$first" ]] || fail "data did not survive the restart"
[[ $(curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:18780/api/setup) == 200 ]] || fail "setup is not offered on a fresh install"
