// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Every comparison that the box of a condition can make of the names it offers, each with a value as its box gives it: what offered.test.ts and counted.test.ts ask a service about.
import { expect } from 'vitest'
import { canCalculate, type Name, type Other, type Way, atomWith, beginWith, nameTurned, openedOf, othersOf, valueOf, waysOf } from '../src/logic/condition'
import { operatorsFor, parseFormula } from '../src/logic/expression'
import { isUnsaid, taken } from '../src/logic/rule-edit'
import type { Place } from '../src/logic/words'

interface Offered {
  readonly names: readonly Name[]
  readonly place: Place
}

const TYPED: Readonly<Record<string, string>> = { number: '7', date: '2026-12-25', time: '2026-12-25T07:00', seconds: '300000', span: '172800000', text: 'x' }
const FORMS: Readonly<Record<string, string>> = { email: 'a@example.com', phone: '+1 415 555 2671', url: 'https://example.com', domain: 'example.com', ip: '192.0.2.1', cidr: '192.0.2.0/24' }
/** An id that is nobody's. */
export const ID = '1a2b3c4d-0000-4000-8000-000000000000'
/** A value as the box of its kind gives it. */
export function given(name: Name, place: Place): unknown {
  const spot = valueOf(name, place) ?? expect.fail(`${name.field} has no value`)
  if (spot.is === 'choice') return spot.among?.at(-1)
  if (spot.is === 'who' || spot.is === 'record') return ID
  const one = taken({ at: '', ...spot }, FORMS[spot.type ?? ''] ?? TYPED[spot.is] ?? '', undefined)
  return 'fault' in one ? expect.fail(`${name.field}: ${one.fault}`) : one.value
}
function sideOf(name: Name, way: Way, other: Other, { names, place }: Offered): unknown {
  if (other === 'value') return given(name, place)
  if (other === 'values') return [given(name, place)]
  return other === 'name' ? undefined : beginWith(name, way.op, other, names, place)
}
/** Every comparison of a name that the box can make. */
export function made(name: Name, of: Offered): readonly unknown[] {
  const { names, place } = of
  return [
    nameTurned({}, name, names, place),
    ...waysOf(name, names, place).flatMap((way): unknown[] => {
      if ('whole' in way) return [atomWith(name.field, way.op, way.whole)]
      const others = othersOf(name, way.op, names, place)
      expect(others, `${name.field} ${way.op} has another side`).not.toEqual([])
      return others.flatMap((other) => (other === 'name' ? namedSides(name, way, of) : [atomWith(name.field, way.op, sideOf(name, way, other, of))]))
    }),
  ].filter((node) => !isUnsaid(node))
}
/** All the names that may stand on the other side: each press of the choice of them. */
function namedSides(name: Name, way: Way, { names, place }: Offered): readonly unknown[] {
  return names.map((one) => atomWith(name.field, way.op, { ref: one.field })).filter((node) => openedOf(node, names, place)?.other === 'name')
}

// Each button has one example. A new button needs an example of its own.
export function formulas(place: Place) {
  const samples: Record<string, readonly [string, string]> = {
    '+': ['decimal', '1 + 2'], '-': ['decimal', '3 − 2'], '*': ['decimal', '2 × 3'], '/': ['decimal', '4 ÷ 2'],
    min: ['decimal', 'min(2,3)'], max: ['decimal', 'max(2,3)'], round: ['decimal', 'round(1.5,0)'], abs: ['decimal', 'abs(-1)'],
    length: ['decimal', 'length("a")'], trim: ['string', 'trim(" ab ")'], fold: ['string', 'fold("ABC")'],
    split_part: ['string', 'split_part("a/b","/",2)'], concat: ['string', 'concat("a"," b")'],
    now: ['time', 'now("0s")'], date: ['date', 'date(now("0s"),"UTC")'],
  }
  const operators = operatorsFor(place)
  return operators.map(op => {
    const [kind, text] = samples[op] ?? expect.fail(op)
    const parsed = parseFormula(text, undefined, undefined, operators)
    return { op, kind, value: parsed.ok ? parsed.value : expect.fail(text) }
  })
}

export function withFormulas(name: Name, { place }: Offered) {
  if (!canCalculate(name.kind) || name.from !== 'record' || !name.cmps.includes('eq') || valueOf(name, place)?.is === 'choice' || valueOf(name, place)?.is === 'who') return []
  return formulas(place).filter(one => one.kind === name.kind || (one.kind === 'decimal' && name.kind === 'int')).map(one => atomWith(name.field, 'eq', one.value))
}
