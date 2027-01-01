#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-only
# Copyright (C) 2026 TECBURST and contributors
#
# The browser test (panel.spec.js): starts the simulated game server, the commander with an empty data folder and, for an
# image, the browser, and waits until they answer. `make browser-test` calls it.
#   BROWSERTEST_IMAGE    the commander from this image, and the browser from the image in ./Dockerfile (Docker or podman)
#   BROWSERTEST_BIN      else this program, a full path (default: bin/rcon-commander), with the browser that Playwright installs
#   BROWSERTEST_BROWSER  else this Chromium
set -euo pipefail
cd "$(dirname "$0")"
bin=${BROWSERTEST_BIN:-$PWD/../../bin/rcon-commander} image=${BROWSERTEST_IMAGE:-}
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

if [[ -n $image ]]; then
  browser=$(sed -n 's/^FROM //p' Dockerfile)
  (for i in 1 2 3; do docker pull -q "$browser" && exit 0; sleep $((i * 15)); done; exit 1) > out/pull.log 2>&1 & pull=$!
fi

# free ports of this computer, and credentials that live as long as this run
read -r RCON_PORT panel_port cdp_port < <(node -e '
  const s = [1, 2, 3].map(() => require("net").createServer().listen(0, "127.0.0.1"))
  Promise.all(s.map((x) => new Promise((r) => x.on("listening", r)))).then(() => { console.log(s.map((x) => x.address().port).join(" ")); s.forEach((x) => x.close()) })')
RCON_PASSWORD=$(openssl rand -hex 16) ADMIN_PASSWORD=$(openssl rand -hex 16)
PANEL_ADDRESS=http://127.0.0.1:$panel_port GAME_COMMANDS=$tmp/commands.log
export RCON_PORT RCON_PASSWORD ADMIN_PASSWORD PANEL_ADDRESS GAME_COMMANDS
mask() { if [[ -n ${GITHUB_ACTIONS:-} ]]; then echo "::add-mask::$1"; fi; }
mask "$RCON_PASSWORD"; mask "$ADMIN_PASSWORD"

go build -o "$tmp/gameserver" ./gameserver
"$tmp/gameserver" -rcon "127.0.0.1:$RCON_PORT" -record "$GAME_COMMANDS" & pids+=($!)

# no look at the internet for the newest version of the game: nothing answers at this address
manifest=http://127.0.0.1:1/
if [[ -n $image ]]; then
  # as deploy/ runs it, but in the network of this computer: the simulated game server is on its loopback address
  names=(rcbt-panel rcbt-browser)
  docker run -d --name rcbt-panel --network host --read-only --cap-drop=ALL --security-opt no-new-privileges \
    -e "PANEL_LISTEN=127.0.0.1:$panel_port" -e "PANEL_MANIFEST_URL=$manifest" "$image" > /dev/null
  wait "$pull" || { cat out/pull.log; fail "the browser image cannot be pulled"; }
  docker run -d --name rcbt-browser --network host --entrypoint /headless-shell/headless-shell "$browser" \
    --no-sandbox --disable-gpu --disable-dev-shm-usage --remote-debugging-address=127.0.0.1 "--remote-debugging-port=$cdp_port" about:blank > /dev/null
  export BROWSER_CDP=http://127.0.0.1:$cdp_port
  setup_code() { docker cp rcbt-panel:/data/setup-code - | tar -xO; }
else
  [[ -x $bin ]] || fail "$bin is missing: make build"
  "$bin" -no-browser -listen "127.0.0.1:$panel_port" -data "$tmp/data" -manifest-url "$manifest" > out/panel.log 2>&1 & pids+=($!)
  setup_code() { cat "$tmp/data/setup-code"; }
fi
wait_for "the simulated game server" test -e "$GAME_COMMANDS"
wait_for "the commander" curl -sf "$PANEL_ADDRESS/api/health"
if [[ -n $image ]]; then wait_for "the browser" curl -sf "$BROWSER_CDP/json/version"; fi
SETUP_CODE=$(setup_code); mask "$SETUP_CODE"; export SETUP_CODE

./node_modules/.bin/playwright test
