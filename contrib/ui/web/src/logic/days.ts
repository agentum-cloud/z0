// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// A day as a filter says it. A Date field is a day already (`2026-12-01`). A Time field is an instant, and the day a person means is the one of
// their own clock: from its first instant to the first instant of the day after.

/** A day of the calendar, `2026-12-01`: what a date input holds. */
export type Day = string

const pad = (n: number, width = 2): string => String(n).padStart(width, '0')

export function dayOf(date: Date): Day {
  return `${pad(date.getFullYear(), 4)}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}`
}

/** The first instant of a day on the clock of this browser; undefined for a text that is no day (`2026-02-31`). */
export function startOf(day: Day): Date | undefined {
  const m = /^(\d{4})-(\d\d)-(\d\d)$/.exec(day)
  if (m === null) return undefined
  const date = new Date(0)
  date.setHours(0, 0, 0, 0)
  date.setFullYear(Number(m[1]), Number(m[2]) - 1, Number(m[3]))
  return dayOf(date) === day ? date : undefined
}

/** The day `n` days after `date` (before it, when negative), by the calendar: a day of 23 hours counts as one. */
export function addDays(date: Date, n: number): Date {
  return new Date(date.getFullYear(), date.getMonth(), date.getDate() + n)
}

/** An instant as the API writes one, with no fraction when there is none. */
export function instant(date: Date): string {
  return date.toISOString().replace('.000Z', 'Z')
}

/** Whether an instant is the first of a day on the clock of this browser. */
export function isMidnight(date: Date): boolean {
  return addDays(date, 0).getTime() === date.getTime()
}

/** The first day of the week where this browser is, 0 for Sunday; Monday (ISO 8601) in a browser that does not say. */
export function firstWeekday(): 0 | 1 | 2 | 3 | 4 | 5 | 6 {
  const locale = new Intl.Locale(navigator.language) as Intl.Locale & { getWeekInfo?: () => { firstDay: number }; weekInfo?: { firstDay: number } }
  const first = (locale.getWeekInfo?.() ?? locale.weekInfo)?.firstDay ?? 1
  return (first % 7) as 0 | 1 | 2 | 3 | 4 | 5 | 6
}
