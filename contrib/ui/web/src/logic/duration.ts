// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// A length of time in milliseconds, as a person says and types it: "14 days", and never 1209600000.
import { t } from '../i18n'
import { seconds } from './words'

const SECOND_MS = 1000
export function durationText(ms: number): string {
  const rest = ms % SECOND_MS
  const whole = ms - rest === 0 ? '' : seconds(String((ms - rest) / SECOND_MS))
  const part = rest === 0 ? '' : t('words.milliseconds', { count: rest })
  return [whole, part].filter((one) => one !== '').join(' ') || t('words.seconds', { count: 0 })
}

const UNITS = [
  ['days', 86_400_000],
  ['hours', 3_600_000],
  ['minutes', 60_000],
  ['seconds', SECOND_MS],
  ['milliseconds', 1],
] as const
export type Unit = (typeof UNITS)[number][0]

/** The units that a duration is typed in: from the largest that fits under its highest value to the smallest that its lowest value or the one it has needs. */
export function unitsOf(values: { readonly minimum?: number | undefined; readonly maximum?: number | undefined; readonly now: number }): readonly Unit[] {
  const { minimum = 0, maximum = Number.POSITIVE_INFINITY, now } = values
  const needs = [minimum, now].filter((ms) => ms > 0)
  const smallest = UNITS.findIndex(([, ms]) => needs.every((one) => one % ms === 0))
  const largest = UNITS.findIndex(([, ms]) => ms <= maximum)
  // (never less than to the minute: nobody knows beforehand that only whole days are wanted)
  return UNITS.slice(Math.max(0, largest), Math.max(smallest, Math.min(largest + 1, 3), 2) + 1).map(([unit]) => unit)
}

/** What each input holds of a duration. */
export function partsOf(ms: number, units: readonly Unit[]): Readonly<Partial<Record<Unit, string>>> {
  let rest = ms
  return Object.fromEntries(UNITS.filter(([unit]) => units.includes(unit)).map(([unit, size]) => {
    const n = Math.floor(rest / size)
    rest -= n * size
    return [unit, n === 0 ? '' : String(n)]
  }))
}

/** The duration that was typed, as the text the form holds: empty when nothing was, and as it was typed when that is no number. */
export function typedOf(parts: Readonly<Partial<Record<Unit, string>>>): string {
  const typed = UNITS.map(([unit, size]) => ({ text: (parts[unit] ?? '').trim(), size })).filter(({ text }) => text !== '')
  const wrong = typed.find(({ text }) => !/^\d{1,12}$/.test(text))
  return typed.length === 0 ? '' : (wrong?.text ?? String(typed.reduce((sum, { text, size }) => sum + Number(text) * size, 0)))
}
