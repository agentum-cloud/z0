// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Whether a change hides another. Two versions of a line may differ in several places, and a person who sees one of them takes it for all. So each place is
// asked by itself: the line is read with that one place of the other version in it, and has to read otherwise than it did.
import { canonicalJson } from '../sdk'

type Json = Readonly<Record<string, unknown>>
const isObject = (value: unknown): value is Json => typeof value === 'object' && value !== null && !Array.isArray(value)
const same = (a: unknown, b: unknown): boolean => (a === undefined || b === undefined ? a === b : canonicalJson(a) === canonicalJson(b))

/** The lists of a rule whose order says nothing: the parts of a group, the members of a set, the fields a line gives. In any other, a place is what it is. */
const NO_ORDER: ReadonlySet<string> = new Set(['all', 'any', 'set', 'in', 'not_in', 'fields'])
/** The objects that say several things beside each other, any of which may be missing: a line, what it gives, a read. */
const isOpen = (value: Json): boolean => ['when', 'then', 'effect', 'resource'].some((name) => name in value)

/** What is in the first list and not in the second, each as often as that is so. */
function only(from: readonly unknown[], but: readonly unknown[]): readonly unknown[] {
  const left = but.map((one) => canonicalJson(one))
  return from.filter((one) => {
    const at = left.indexOf(canonicalJson(one))
    if (at >= 0) left.splice(at, 1)
    return at < 0
  })
}
const besides = (all: readonly unknown[], one: unknown): readonly unknown[] => all.toSpliced(all.indexOf(one), 1)

/**
 * Whether some place in which `b` is not what `a` is reads as if it were. `read` is how the whole reads with a value in the place of `a`; `key` is the member that
 * holds it. It looks for what `a` has: ask it of `b` and `a` too.
 */
export function hides(a: unknown, b: unknown, read: (value: unknown) => string, key = ''): boolean {
  if (same(a, b)) return false
  const now = read(a)
  if (now === read(b)) return true
  if (Array.isArray(a) && Array.isArray(b)) {
    const [was, will] = [a as readonly unknown[], b as readonly unknown[]]
    const at = (i: number) => (value: unknown) => read(was.with(i, value))
    if (!NO_ORDER.has(key)) return was.slice(0, will.length).some((one, i) => hides(one, will[i], at(i)))
    const [gone, come] = [only(was, will), only(will, was)]
    const alone = (one: unknown) => read([one])
    const texts = new Set(gone.map(alone))
    if (come.some((one) => texts.has(alone(one)))) return true
    if (was.length > 1 && gone.some((one) => read(besides(was, one)) === now)) return true
    return gone.some((one) => isObject(one) && come.some((other) => isObject(other) && hides(one, other, alone)))
  }
  if (!isObject(a) || !isObject(b)) return false
  if ('field' in a && 'field' in b && !('resource' in a)) return hidesInAtom(a, b, read)
  const names = [...new Set([...Object.keys(a), ...Object.keys(b)])]
  if (!names.every((name) => name in a && name in b) && !(isOpen(a) && isOpen(b))) return false
  return names.some((name) => {
    const [mine, theirs] = [a[name], b[name]]
    if (mine !== undefined && theirs !== undefined) return hides(mine, theirs, (value) => read({ ...a, [name]: value }), name)
    if (mine === theirs) return false
    return read(theirs === undefined ? Object.fromEntries(Object.entries(a).filter(([one]) => one !== name)) : { ...a, [name]: theirs }) === now
  })
}

/** The same of two comparisons: the field, the comparison and what is compared with are three things, though an object holds them by other names. */
function hidesInAtom(a: Json, b: Json, read: (value: unknown) => string): boolean {
  const [now, opOf] = [read(a), (atom: Json) => Object.keys(atom).find((name) => name !== 'field') ?? '']
  const [field, op, other] = [a['field'], opOf(a), opOf(b)]
  if (b['field'] !== field && read({ ...a, field: b['field'] }) === now) return true
  if (op === other) return hides(a[op], b[op], (value) => read({ field, [op]: value }), op)
  if (read({ field, [other]: a[op] }) === now) return true
  const alike = typeof a[op] === typeof b[other] && Array.isArray(a[op]) === Array.isArray(b[other])
  return alike && !same(a[op], b[other]) && hides(a[op], b[other], (value) => read({ field, [op]: value }), op)
}
