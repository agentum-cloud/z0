// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What a person sees of a text. Two texts may differ in characters that nobody sees: a mark of no width, one that turns the direction, a space that is not the
// one of the keyboard or stands twice, an accent that is a character of its own. What is compared for a person is compared as it looks, and a value in quotation
// marks shows what would not be seen.
import { t } from '../i18n'

/** A text as it looks: without what draws nothing, its spaces as one, its accents composed. */
export const look = (text: string): string => text.replace(/\p{Default_Ignorable_Code_Point}|\p{Cf}|(?!\s)\p{Cc}/gu, '').normalize('NFC').replace(/\p{White_Space}+/gu, ' ').trim()

/** A character by its number: "⟨U+200B⟩". */
const shown = (char: string): string => t('value.unseen', { code: (char.codePointAt(0) ?? 0).toString(16).toUpperCase().padStart(4, '0') })

/** A text with every character that nobody sees, or takes for another, written out by its number: "a⟨U+200B⟩b", or as `written` does. One that hides nothing is as it is. */
export function reveal(text: string, written = shown): string {
  const composed = text === text.normalize('NFC')
  return text
    .replace(/\p{Default_Ignorable_Code_Point}|\p{Cf}|\p{Cc}|(?! )\p{White_Space}|^ | $|(?<= ) /gu, written)
    .replace(/\p{Mn}/gu, (mark) => (composed ? mark : written(mark)))
}

/** A text that somebody else wrote, between quotation marks that nothing in it can close: the marks in it are written out by their number. */
export const quote = (text: string): string => `“${reveal(text).replace(/[“”]/g, shown)}”`
