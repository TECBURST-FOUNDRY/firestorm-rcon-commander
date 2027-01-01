// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// A first start in a terminal window opens the browser on /setup#code=...: the code stays in the part of the address
// after the #, which no server sees. It is taken out of the address bar at once and held in memory only (never in
// storage), and the setup page shows it filled in.

let held = ''

/** The code in a fragment like `#code=ABCDE-FGHJK`, "" when there is none or it does not look like one. */
export function codeFromHash(hash: string): string {
  const v = new URLSearchParams(hash.replace(/^#/, '')).get('code') ?? ''
  return /^[A-Za-z0-9 -]{1,64}$/.test(v) ? v : ''
}

/** Reads the code of the current address on /setup and removes the fragment from the address bar. Call it before the router starts. */
export function takeSetupCode(
  loc: Pick<Location, 'pathname' | 'search' | 'hash'> = location,
  hist: Pick<History, 'state' | 'replaceState'> = history,
): void {
  if (loc.pathname !== '/setup' || !loc.hash) return
  const code = codeFromHash(loc.hash)
  if (code) held = code
  hist.replaceState(hist.state, '', loc.pathname + loc.search)
}

/** The code that came with the address, once; "" when none came. */
export function heldSetupCode(): string {
  const c = held
  held = ''
  return c
}
