// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { ref, watch } from 'vue'

/** Who chat and private messages come from: the admin (AMsg/PAMsg) or the host (HostSay). */
export type SayAs = 'admin' | 'host'
const KEY = 'panel.sayAs'

function load(): SayAs {
  try {
    return localStorage.getItem(KEY) === 'host' ? 'host' : 'admin'
  } catch {
    return 'admin'
  }
}

export const sayAs = ref<SayAs>(load())
watch(sayAs, (v) => {
  try {
    localStorage.setItem(KEY, v)
  } catch {
    /* private mode */
  }
})

export const broadcastAction = (as: SayAs): 'announce' | 'say' => (as === 'admin' ? 'announce' : 'say')
export const privateAction = (as: SayAs): 'adminmessage' | 'message' => (as === 'admin' ? 'adminmessage' : 'message')
