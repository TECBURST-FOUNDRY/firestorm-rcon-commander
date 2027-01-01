// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { ref } from 'vue'
import type { FirstFactor } from '../api'

type Step = NonNullable<FirstFactor['notDone']>[number]

/**
 * What a page does after a factor was added. The recovery codes come first and wait for nothing: the server shows them
 * once, and a request that fails must not cost them.
 */
export function useFirstFactor(page: {
  /** the session may only enrol (as far as the page knows) */
  enrolOnly: () => boolean
  /** ask again who is signed in, and how */
  refresh: () => Promise<unknown>
  /** read what the page shows */
  reload: () => Promise<unknown>
  /** go on to the app */
  leave: () => Promise<unknown>
}) {
  const codes = ref<string[]>([])
  const codesOpen = ref(false)
  /** what should have followed the first factor and failed: a notice that stays, the codes dialog would cover a toast */
  const notDone = ref<Step[]>([])
  let wasEnrol = false

  function show(list: string[]) {
    codes.value = list
    codesOpen.value = true
  }
  async function added({ recoveryCodes, notDone: left }: FirstFactor) {
    wasEnrol = page.enrolOnly()
    if (left?.length) notDone.value = left // a second one later leaves an open notice alone
    if (recoveryCodes?.length) show(recoveryCodes)
    await page.refresh()
    await page.reload()
    if (!codesOpen.value) await go()
  }
  async function go() {
    if (wasEnrol && !page.enrolOnly() && !notDone.value.length) await page.leave()
  }
  /** The codes were saved. A refresh that failed before is made up for. */
  async function closed() {
    if (wasEnrol && page.enrolOnly() && !notDone.value.includes('full_session')) {
      try {
        await page.refresh()
        await page.reload()
      } catch {
        // no answer again: signing in anew always helps, and the notice says so
        notDone.value = [...notDone.value, 'full_session']
      }
    }
    await go()
  }
  /** New codes, made on request: the person stays on the page. */
  function renewed(list: string[]) {
    done('recovery_codes')
    wasEnrol = false
    show(list)
  }
  function done(step: Step) {
    notDone.value = notDone.value.filter((x) => x !== step)
  }
  /** The texts (twofactor.*) of the notices. Without the full session the buttons for the rest do not work yet. */
  function notices(): string[] {
    const first = notDone.value.includes('full_session')
    return [...notDone.value]
      .sort((a, b) => Number(b === 'full_session') - Number(a === 'full_session'))
      .map((s) => `${first && s !== 'full_session' ? 'later' : 'notDone'}_${s}`)
  }
  return { codes, codesOpen, notDone, added, closed, renewed, done, notices }
}
