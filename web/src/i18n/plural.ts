// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// vue-i18n plural rules. Messages are "one | few | many" for ru and pl, "singular | plural"
// for two-form languages, "zero | one | two | few | many | other" for ar and a single message for ja, ko and zh-CN. The number of forms per
// language is in languages.json; i18n:check enforces it.
const ru = new Intl.PluralRules('ru')
const pl = new Intl.PluralRules('pl')

function slavic(rules: Intl.PluralRules) {
  return (choice: number, choicesLength: number): number => {
    // two forms = "special case | general case" (reach.allHint): the special case is exactly one
    if (choicesLength === 2) return choice === 1 ? 0 : 1
    const c = rules.select(Math.abs(choice))
    return c === 'one' ? 0 : c === 'few' ? 1 : 2
  }
}

/** Hindi: 0 and 1 are "one" (CLDR); two-form special cases still key on exactly 1. */
function hindi(choice: number, choicesLength: number): number {
  if (choicesLength !== 2) return 0
  return choice === 1 || choice === 0 ? 0 : 1
}

const ar = new Intl.PluralRules('ar')
const SIX = ['zero', 'one', 'two', 'few', 'many', 'other']
/** Arabic has all six forms of CLDR; two-form special cases key on exactly 1. */
function arabic(choice: number, choicesLength: number): number {
  if (choicesLength === 2) return choice === 1 ? 0 : 1
  return SIX.indexOf(ar.select(Math.abs(choice)))
}

export const pluralRules = {
  ar: arabic,
  ru: slavic(ru),
  pl: slavic(pl),
  hi: hindi,
  ja: () => 0,
  ko: () => 0,
  'zh-CN': () => 0,
}
