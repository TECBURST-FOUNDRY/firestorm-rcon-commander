// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

/**
 * A dialog closes on a tap on its backdrop, but not when a gesture only ends there: selecting text in a field and
 * letting go outside also makes a `click` on the dialog itself. Only a press that began on the backdrop, ended on it
 * and clicked it counts.
 */
export function backdropGesture() {
  let pressed = false
  let released = false
  return {
    /** pointerdown; `onBackdrop`: the event's target is the dialog itself */
    down(onBackdrop: boolean) {
      pressed = onBackdrop
      released = false
    },
    /** pointerup */
    up(onBackdrop: boolean) {
      released = onBackdrop
    },
    /** click: true when the dialog closes */
    click(onBackdrop: boolean): boolean {
      const close = onBackdrop && pressed && released
      pressed = released = false
      return close
    },
  }
}
