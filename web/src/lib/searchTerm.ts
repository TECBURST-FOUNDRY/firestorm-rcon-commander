// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// A text that the server searches for. It leaves out what nobody sees, in the text and in the names (textsafe.Needle).
import { seenText } from '../i18n/bidi'
import { containsSensitive } from './masker'

/** Privacy mode does not send a text that holds an address or an identifier. The server puts together what an unseen
 * character splits ("1.2.\u200b3.4"), so the text counts with and without them. */
export const searchesSensitive = (typed: string) => containsSensitive(typed) || containsSensitive(seenText(typed))

/** What of a typed text is searched for; one of nothing but unseen characters stays as it is, as on the server. */
export const searchTerm = (typed: string) => seenText(typed).trim() || typed.trim()
