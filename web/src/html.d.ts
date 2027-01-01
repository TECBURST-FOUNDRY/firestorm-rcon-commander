// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Attributes every element may have and the types of Vue do not know yet.
export {}
declare module '@vue/runtime-dom' {
  interface HTMLAttributes {
    popover?: '' | 'auto' | 'manual' | 'hint'
    autofocus?: boolean | ''
  }
}
