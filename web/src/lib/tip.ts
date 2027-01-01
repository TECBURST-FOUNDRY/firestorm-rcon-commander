// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// v-tip="text": the name of an icon button on hover (after a moment) and on keyboard focus (at once); Escape hides it. It
// repeats what the button says to a screen reader (aria-label), so it is hidden from one. One bubble serves the page.
import type { Directive } from 'vue'
import { placeAt } from './place'

const DELAY = 500
let bubble: HTMLElement | undefined
let owner: HTMLElement | undefined
let timer: ReturnType<typeof setTimeout> | undefined
const texts = new WeakMap<HTMLElement, string>()

function hide() {
  clearTimeout(timer)
  owner = undefined
  if (bubble?.matches(':popover-open')) bubble.hidePopover()
}
/** The bubble may be reached with the pointer (WCAG 1.4.13), so it stays for a moment. */
const leave = () => {
  clearTimeout(timer)
  timer = setTimeout(hide, 120)
}

function show(el: HTMLElement) {
  const text = texts.get(el)
  if (!text || !el.isConnected) return
  if (!bubble) {
    bubble = Object.assign(document.createElement('div'), { className: 'pop tip', popover: 'manual' })
    bubble.setAttribute('aria-hidden', 'true')
    bubble.addEventListener('pointerenter', () => clearTimeout(timer))
    bubble.addEventListener('pointerleave', leave)
    document.body.append(bubble)
    window.addEventListener(
      'keydown',
      (e) => {
        if (e.key === 'Escape') hide()
      },
      true,
    )
    window.addEventListener('scroll', hide, true)
  }
  owner = el
  bubble.textContent = text
  if (bubble.matches(':popover-open')) bubble.hidePopover() // shown anew it lies above a dialog that opened meanwhile
  bubble.showPopover()
  placeAt(bubble, el.getBoundingClientRect(), el.dataset.tip === 'end' ? 'end' : 'below')
}

export const vTip: Directive<HTMLElement, string | undefined, 'end'> = {
  mounted(el, { value, modifiers }) {
    texts.set(el, value ?? '')
    el.dataset.tip = modifiers.end ? 'end' : 'below'
    el.addEventListener('pointerenter', (e) => {
      if (e.pointerType !== 'mouse') return
      clearTimeout(timer)
      timer = setTimeout(() => show(el), DELAY)
    })
    el.addEventListener('pointerleave', leave)
    el.addEventListener('focus', () => {
      if (el.matches(':focus-visible')) {
        clearTimeout(timer)
        show(el)
      }
    })
    el.addEventListener('blur', hide)
    el.addEventListener('click', hide)
  },
  updated(el, { value }) {
    texts.set(el, value ?? '')
    if (owner === el && bubble) bubble.textContent = value ?? ''
  },
  unmounted(el) {
    if (owner === el) hide()
  },
}
