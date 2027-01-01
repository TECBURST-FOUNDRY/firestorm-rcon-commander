// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Where a menu, a popover or a tooltip goes: beside its anchor, always inside the window, in both writing directions.
export interface Box {
  left: number
  top: number
  right: number
  bottom: number
}
export interface Size {
  width: number
  height: number
}
export type Side = 'below' | 'above' | 'end'

const GAP = 6
const EDGE = 8
const clamp = (v: number, size: number, max: number) => Math.max(EDGE, Math.min(v, max - size - EDGE))

/** `side` is a wish: without room it goes to the other side. 'end' is the right side, in a right-to-left page the left one. */
export function place(anchor: Box, box: Size, win: Size, side: Side, rtl = false): { left: number; top: number } {
  if (side === 'end') {
    const right = anchor.right + GAP
    const left = anchor.left - GAP - box.width
    const fitsRight = right + box.width + EDGE <= win.width
    const fitsLeft = left >= EDGE
    return {
      left: clamp((rtl ? fitsLeft || !fitsRight : !fitsRight && fitsLeft) ? left : right, box.width, win.width),
      top: clamp(anchor.top, box.height, win.height),
    }
  }
  const below = anchor.bottom + GAP
  const above = anchor.top - GAP - box.height
  const fitsBelow = below + box.height + EDGE <= win.height
  const top =
    side === 'below' ? (fitsBelow || above < EDGE ? below : above) : above >= EDGE || !fitsBelow ? above : below
  return {
    left: clamp(rtl ? anchor.right - box.width : anchor.left, box.width, win.width),
    top: clamp(top, box.height, win.height),
  }
}

/** Put a shown element of the top layer beside its anchor. */
export function placeAt(el: HTMLElement, anchor: Box, side: Side) {
  el.style.left = '0'
  el.style.top = '0' // measure it unsqueezed
  const p = place(
    anchor,
    { width: el.offsetWidth, height: el.offsetHeight },
    { width: innerWidth, height: innerHeight },
    side,
    getComputedStyle(el).direction === 'rtl',
  )
  el.style.left = `${p.left}px`
  el.style.top = `${p.top}px`
}
