#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-only
# Copyright (C) 2026 TECBURST and contributors
#
# The browser test (panel.spec.js): starts the simulated game server, the commander with an empty data folder and, for an
# image, the browser, and waits until they answer. `make browser-test` calls it.
#   BROWSERTEST_IMAGE    the commander from this image, and the browser from the image in ./Dockerfile (Docker or podman)
#   BROWSERTEST_BIN      else this program (default: bin/rcon-commander), with the browser that Playwright installs
#   BROWSERTEST_BROWSER  else this Chromium
set -euo pipefail
cd "$(dirname "$0")"
bin=$(realpath "${BROWSERTEST_BIN:-../../bin/rcon-commander}") image=${BROWSERTEST_IMAGE:-}
tmp=$(mktemp -d) pids=() names=()
rm -rf out; mkdir out

finish() {
  local status=$?
  trap - EXIT
  if [[ -n $image ]]; then
    docker logs rcbt-panel > out/panel.log 2>&1 || true
    if ((status)); then docker logs --tail 20 rcbt-browser > out/browser.log 2>&1 || true; fi
    docker rm -f -v "${names[@]}" > /dev/null 2>&1 || true
  fi
  if ((${#pids[@]})); then kill "${pids[@]}" 2> /dev/null || true; wait "${pids[@]}" 2> /dev/null || true; fi
  rm -rf "$tmp"
  if ((status)); then echo "---- the last log lines of the commander"; tail -n 60 out/panel.log || true; fi
  exit "$status"
}
trap finish EXIT
fail() { echo "::error::$1"; exit 1; }
# wait_for NAME COMMAND...: until the command succeeds, at most a minute
wait_for() {
  local name=$1 end=$((SECONDS + 60)); shift
  until "$@" > /dev/null 2>&1; do
    ((SECONDS < end)) || fail "$name did not answer within a minute"
    sleep 0.2
  done
}

# free ports of this computer, and credentials that live as long as this run
read -r RCON_PORT game_port panel_port cdp_port < <(node -e '
  const s = [1, 2, 3, 4].map(() => require("net").createServer().listen(0, "127.0.0.1"))
  Promise.all(s.map((x) => new Promise((r) => x.on("listening", r)))).then(() => { console.log(s.map((x) => x.address().port).join(" ")); s.forEach((x) => x.close()) })')
RCON_PASSWORD=$(openssl rand -hex 16) ADMIN_PASSWORD=$(openssl rand -hex 16)
PANEL_ADDRESS=http://127.0.0.1:$panel_port GAME_ADDRESS=http://127.0.0.1:$game_port
export RCON_PORT RCON_PASSWORD ADMIN_PASSWORD PANEL_ADDRESS GAME_ADDRESS
mask() { if [[ -n ${GITHUB_ACTIONS:-} ]]; then echo "::add-mask::$1"; fi; }
mask "$RCON_PASSWORD"; mask "$ADMIN_PASSWORD"

go build -o "$tmp/gameserver" ./gameserver
"$tmp/gameserver" -rcon "127.0.0.1:$RCON_PORT" -http "127.0.0.1:$game_port" & pids+=($!)

if [[ -n $image ]]; then
  # as deploy/ runs it, but in the network of this computer: the simulated game server is on its loopback address
  names=(rcbt-panel rcbt-browser)
  docker run -d --name rcbt-panel --network host --read-only --cap-drop=ALL --security-opt no-new-privileges \
    -e "PANEL_LISTEN=127.0.0.1:$panel_port" -e "PANEL_MANIFEST_URL=$GAME_ADDRESS/manifest.json" "$image" > /dev/null
  browser=$(sed -n 's/^FROM //p' Dockerfile)
  time docker pull -q "$browser"
  docker run -d --name rcbt-browser --network host --shm-size 256m --entrypoint /headless-shell/headless-shell "$browser" \
    --no-sandbox --disable-gpu --remote-debugging-address=127.0.0.1 "--remote-debugging-port=$cdp_port" about:blank > /dev/null
  export BROWSER_CDP=http://127.0.0.1:$cdp_port
  setup_code() { docker cp rcbt-panel:/data/setup-code - | tar -xO; }
else
  [[ -x $bin ]] || fail "$bin is missing: make build"
  "$bin" -no-browser -listen "127.0.0.1:$panel_port" -data "$tmp/data" -manifest-url "$GAME_ADDRESS/manifest.json" > out/panel.log 2>&1 & pids+=($!)
  setup_code() { cat "$tmp/data/setup-code"; }
fi
wait_for "the simulated game server" curl -sf "$GAME_ADDRESS/commands"
wait_for "the commander" curl -sf "$PANEL_ADDRESS/api/health"
if [[ -n $image ]]; then wait_for "the browser" curl -sf "$BROWSER_CDP/json/version"; fi
SETUP_CODE=$(setup_code); mask "$SETUP_CODE"; export SETUP_CODE

# measuring, goes again
t0=$(date +%s)
( while sleep 1; do echo "M $(($(date +%s)-t0)) $(docker stats --no-stream --format '{{.Name}} {{.MemUsage}} {{.CPUPerc}};' | tr '\n' ' ')"; done ) & pids+=($!)
./node_modules/.bin/playwright test
docker exec rcbt-browser sh -c 'cat /sys/fs/cgroup/memory.peak; cat /sys/fs/cgroup/memory.max; free -m' || true
docker images --format '{{.Repository}} {{.Size}}'; cat /sys/fs/cgroup/memory.peak; nproc
