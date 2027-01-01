// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// The line players read when somebody is banned, kicked or muted, as the dialogs show it before it is sent. The server
// writes the real one (internal/announce); both are tested against internal/announce/testdata/lines.json.
import en from '../locales/en.json'

export type AnnounceKind = 'ban' | 'kick' | 'mute'

const MAX_NAME = 40
const MAX_REASON = 100

const plain = (s: string, max: number) =>
  [
    ...s
      .replace(/\p{Default_Ignorable_Code_Point}/gu, ' ')
      .replace(/[^\p{L}\p{M}\p{Nd}_\-.,:!?()[\]'+*=~#@/]/gu, ' ')
      .replace(/ +/g, ' ')
      .trim(),
  ]
    .slice(0, max)
    .join('')
    .trim()

/** "" when there is no name to show. `minutes` counts for a ban only; 0 is permanent. */
export function announceLine(kind: AnnounceKind, name: string, reason: string, minutes = 0): string {
  const who = plain(name, MAX_NAME)
  const what = plain(reason, MAX_REASON)
  if (!who) return ''
  const why = what ? ` for ${what}` : ' by an admin'
  if (kind === 'ban') return `${who} received a${length(minutes)} ban${why}`
  return `${who} was ${kind === 'kick' ? 'kicked' : 'muted'}${why}`
}

function length(minutes: number): string {
  if (minutes <= 0) return ' permanent'
  const [n, unit] =
    minutes % 1440 === 0 ? [minutes / 1440, 'day'] : minutes % 60 === 0 ? [minutes / 60, 'hour'] : [minutes, 'minute']
  return `${String(n).startsWith('8') || n === 11 || n === 18 ? 'n' : ''} ${n} ${unit}`
}

/** The game is English: a suggested reason goes there in English, whatever language the panel has. A typed one stays. */
export function gameReason(reason: string, t: (key: string) => string): string {
  const key = Object.keys(en.players).find((k) => k.startsWith('reason_') && t(`players.${k}`) === reason.trim())
  return key ? en.players[key as keyof typeof en.players] : reason.trim()
}
