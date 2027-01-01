// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What a rule counts, in the box of it: whose is offered from what the service says and never chosen, what it writes, what of a rule that is there it opens and puts back as it was,
// and what may be taken away. That the service saves it and counts the records that the sentence names is e2e/counted.test.ts.
import { readFileSync, readdirSync } from 'node:fs'
import { join } from 'node:path'
import { describe, expect, it } from 'vitest'
import { type Json, isObject } from '../__fixtures__/grammar'
import { documents } from '../__fixtures__/shipped'
import { canonicalJson, parseJson } from '../sdk'
import type { Catalogue, Readable } from './catalogue'
import { ANYBODY, type Between, type Countable, type Counting, NO_COUNT, betweenAfter, countableOf, countingIn, foundIn, holesIn, inDigits, inNames, isOfEach, isTaken, listedIn, neutralName, openInCount, openedCount, questionOfNumber, readBy, readOf, readersOf, stepsOf, takeInput, titleOfWhose, textOfCounting, valueOfCounting, withCounting, wordsOfCounting, wordsOfInput } from './count'
import { spaced } from './fields'
import { addCondition, literalAt, settled } from './rule-edit'
import { type Terms, inputsIn, placeIn, plain, sentence, tableWords } from './words'

const ref = (name: string, href: string, label?: string) => ({ name, type: 'ref', ...(label === undefined ? {} : { label }), options: { href, value: 'id' } })
const FIELDS: Readonly<Record<string, readonly { name: string; type: string }[]>> = {
  invoice: [ref('customer_id', '/app/api/customers'), { name: 'amount', type: 'decimal' }, ref('seller_id', '/accounts'), { name: 'status', type: 'string' }],
  warning: [ref('account_id', '/accounts'), { name: 'points', type: 'int' }, { name: 'reason', type: 'string' }],
  deal: [ref('agent_id', '/accounts'), ref('buyer_id', '/accounts'), ref('invoice_id', '/invoices'), ref('first_invoice_id', '/invoices'), { name: 'fee', type: 'decimal' }],
  line: [ref('invoice_id', '/invoices'), { name: 'amount', type: 'decimal' }, { name: 'sent', type: 'bool' }],
}
const LISTS: Catalogue['resources'] = new Map([['invoice', { path: '/invoices', actor: false }], ['warning', { path: '/warnings', actor: false }], ['deal', { path: '/deals', actor: false }], ['line', { path: '/lines', actor: false }], ['customer', { path: '/customers', actor: false }], ['account', { path: '/accounts', actor: true }]])
const terms: Terms = { one: 'invoice', oneOf: spaced, fieldsOf: (name) => FIELDS[name] ?? [], many: (name) => `${spaced(name)}s`, listOf: (name) => LISTS.get(name)?.path, at: (path) => [...LISTS].find(([, one]) => one.path === path)?.[0], acts: (name) => name === 'account' }
const CMPS = ['eq', 'ne', 'in', 'not_in']
const ORDERED = ['eq', 'ne', 'gt', 'gte', 'lt', 'lte']
const readable = (name: string, kind: string, more: Partial<Readable> = {}): Readable => ({ name, kind, places: name.startsWith('$') ? [] : ['bare', 'old', 'new'], empty: false, cmps: kind === 'int' || kind === 'decimal' || kind === 'time' ? ORDERED : CMPS, also: {}, refused: {}, ...more })
const stamps = [readable('id', 'ref'), readable('version', 'int'), readable('created_at', 'time'), readable('created_by', 'string', { empty: true }), readable('updated_by', 'string', { empty: true })]
const OF: Readonly<Record<string, readonly Readable[]>> = {
  invoice: [...stamps, readable('customer_id', 'ref'), readable('amount', 'decimal'), readable('seller_id', 'ref', { empty: true }), readable('status', 'string', { among: ['new', 'sent'] }), readable('$actor.id', 'string', { empty: true }), readable('$request.action', 'string')],
  warning: [...stamps, readable('account_id', 'ref'), readable('points', 'int', { empty: true }), readable('reason', 'string')],
  deal: [...stamps, readable('agent_id', 'ref'), readable('buyer_id', 'ref', { empty: true }), readable('invoice_id', 'ref'), readable('first_invoice_id', 'ref', { empty: true }), readable('fee', 'decimal')],
  line: [...stamps, readable('invoice_id', 'ref'), readable('amount', 'decimal'), readable('sent', 'bool')],
}
const tableOf = (inputs: readonly unknown[] = [], rows: readonly unknown[] = []): unknown => parseJson(JSON.stringify({ hit: 'PRIORITY', ...(inputs.length === 0 ? {} : { inputs }), rows }))
const listOf = (resource: string, table = tableOf()): Countable => countableOf(placeIn(table, 'invoice', terms), resource, OF[resource] ?? [], OF['invoice'] ?? [], LISTS)
const said = (of: Partial<Counting>, list: Countable): string => plain(wordsOfCounting({ ...NO_COUNT, resource: list.resource, ...of }, list))
const only = (...all: readonly unknown[]): unknown => all.reduce((table, node) => addCondition(table, 0, node), NO_COUNT.only)

describe('whose records are counted', () => {
  it('is what the list has: who wrote it, its edges to people, those that the record has too, and the one that points at it', () => {
    const all = (resource: string) => Object.fromEntries(listOf(resource).whoses.map((one) => [one.key, titleOfWhose(listOf(resource), one)]))
    expect(all('warning')).toEqual({
      'account_id $actor.id': 'Warnings of the one who asks',
      'account_id $record.created_by': 'Warnings of the one who made this invoice',
      'created_by $actor.id': 'Warnings that the one who asks wrote',
      'created_by $record.created_by': 'Warnings that the one who made this invoice wrote',
      'updated_by $actor.id': 'Warnings that the one who asks changed last',
      'updated_by $record.created_by': 'Warnings that the one who made this invoice changed last',
      'account_id $record.seller_id': 'Warnings whose account is the seller of this invoice',
    })
    // (of two edges to people, or to the record, each says which it is)
    const deal = all('deal')
    expect([deal['agent_id $actor.id'], deal['buyer_id $record.created_by'], deal['invoice_id $record.id'], deal['first_invoice_id $record.id']]).toEqual(['Deals whose agent is the one who asks', 'Deals whose buyer is the one who made this invoice', 'Deals whose invoice is this invoice', 'Deals whose first invoice is this invoice'])
    expect([all('line')['invoice_id $record.id'], all('invoice')['customer_id $record.customer_id'], all('invoice')['seller_id $record.seller_id']]).toEqual(['Lines of this invoice', 'Invoices for the same customer as this invoice', 'Invoices for the same seller as this invoice'])
    expect([titleOfWhose(listOf('warning'), ANYBODY), titleOfWhose(listOf('line'), ANYBODY)]).toEqual(['All warnings, whoever they are about', 'All lines, whoever wrote them'])
    expect(listOf('warning').whoses.filter(isOfEach).map(({ ref: of }) => of).toSorted()).toEqual(['$record.created_by', '$record.created_by', '$record.created_by', '$record.seller_id'])
  })

  it('reads of the record only what the lines that read it can', () => {
    const ruled = (OF['invoice'] ?? []).map((one) => (one.name === 'seller_id' ? { ...one, refused: { bare: ['create'], new: ['create'] } } : one))
    const keys = (...actions: readonly string[]) => countableOf(placeIn(tableOf(), 'invoice', terms), 'warning', OF['warning'] ?? [], readBy(ruled, actions), LISTS).whoses.map(({ key }) => key)
    expect([keys('approve').includes('account_id $record.seller_id'), keys('approve', 'create').includes('account_id $record.seller_id'), keys('create').length]).toEqual([true, false, 6])
  })

  it('has to be said, and “anybody’s” is an answer as any other', () => {
    expect([openInCount(NO_COUNT), openInCount({ ...NO_COUNT, resource: 'warning' }), openInCount({ ...NO_COUNT, resource: 'warning', whose: ANYBODY }), openInCount({ ...NO_COUNT, resource: 'warning', whose: ANYBODY, only: only({}) })]).toEqual(['list', 'whose', undefined, 'only'])
    const warnings = listOf('warning')
    expect([said({ whose: 'account_id $record.created_by' }, warnings), said({ whose: ANYBODY }, warnings), said({ whose: 'account_id $actor.id', field: 'points', only: only({ field: 'points', ne: null }, { field: 'reason', eq: 'Late' }) }, warnings), said({ whose: ANYBODY, only: only({ field: 'points', gt: 2 }) }, warnings)]).toEqual([
      'how many warnings the one who made this invoice has',
      'how many warnings, whoever they are about',
      'the points of all warnings of the one who asks, whose reason is “Late”, added up, of those that have one',
      'how many warnings whose points is above 2, whoever they are about',
    ])
  })

  it('is written with the record that names nobody left out, and what reads an empty field is told', () => {
    const [deals, warnings] = [listOf('deal'), listOf('warning')]
    const value = (of: Partial<Counting>, list: Countable) => JSON.parse(JSON.stringify(valueOfCounting({ ...NO_COUNT, resource: list.resource, ...of }, list, tableOf()))) as unknown
    expect(value({ whose: 'agent_id $actor.id' }, deals)).toEqual({ count: { resource: 'deal', where: { field: 'agent_id', eq: { ref: '$actor.id' } } } })
    expect(value({ whose: 'buyer_id $record.created_by', field: 'fee' }, deals)).toEqual({ sum: { resource: 'deal', field: 'fee', where: { all: [{ field: 'buyer_id', ne: null }, { field: 'buyer_id', eq: { ref: '$record.created_by' } }] } } })
    expect(value({ whose: ANYBODY }, deals)).toEqual({ count: { resource: 'deal' } })
    expect(value({ whose: 'created_by $actor.id', only: only({ any: [{ field: 'fee', gt: 1 }, { field: 'fee', eq: { ref: '$record.amount' } }] }) }, deals)).toEqual({ count: { resource: 'deal', where: { all: [{ field: 'created_by', ne: null }, { field: 'created_by', eq: { ref: '$actor.id' } }, { any: [{ field: 'fee', gt: 1 }, { field: 'fee', eq: { ref: '$record.amount' } }] }] } } })
    const holes = (of: Partial<Counting>, list: Countable) => holesIn({ ...NO_COUNT, resource: list.resource, ...of }, list).map(({ field }) => field)
    expect(holes({ whose: 'account_id $actor.id', field: 'points' }, warnings)).toEqual(['points'])
    expect(holes({ whose: 'account_id $actor.id', field: 'points', only: only({ field: 'points', ne: null }) }, warnings)).toEqual([])
    expect(holes({ whose: 'account_id $record.seller_id', only: only({ field: 'points', gt: 1 }) }, warnings)).toEqual(['points', '$record.seller_id'])
    expect(holes({ whose: 'buyer_id $actor.id', loose: true }, deals)).toEqual(['buyer_id'])
    expect(holes({ whose: ANYBODY, only: only({ field: 'points', eq: null }) }, warnings)).toEqual([])
  })
})

describe('an input of a rule', () => {
  const mine = { name: 'mine', value: { count: { resource: 'warning', where: { field: 'account_id', eq: { ref: '$actor.id' } } } } }
  const gates = { name: 'gates', value: { '-': [1000, { ref: '$input.mine' }] } }
  const votes = { name: 'votes', value: { count: { resource: 'approval', where: { all: [{ field: 'approval_request_id', eq: { ref: '$request.approval_request' } }, { field: 'verdict', eq: 'approve' }, { field: 'by_author', eq: false }, { field: 'created_by', in: { ref: '$input.voters' } }] } } } }
  const voters = { name: 'voters', value: { values: { resource: 'warning', field: 'account_id' } } }
  const over = (key: string, name: string) => ({ key, when: { field: `$input.${name}`, gt: 3 }, then: { effect: 'deny' } })

  it('is opened where all of it can be said, and read where it cannot', () => {
    const open = (value: unknown, resource = 'warning') => openedCount('n', parseJson(JSON.stringify(value)), listOf(resource))
    expect(open(mine.value)).toMatchObject({ whose: 'account_id $actor.id', loose: false, field: '' })
    expect(open({ sum: { resource: 'deal', field: 'fee', where: { all: [{ field: 'buyer_id', eq: { ref: '$actor.id' } }] } } }, 'deal')).toMatchObject({ whose: 'buyer_id $actor.id', loose: true, field: 'fee' })
    expect(open({ count: { resource: 'warning', where: { field: 'points', gt: 1 } } })?.whose).toBe(ANYBODY)
    for (const value of [{ mean: { resource: 'warning', field: 'points' } }, { count: { resource: 'warning', where: { field: 'account_id', in: { ref: '$input.voters' } } } }, { count: { resource: 'warning', where: { field: 'points', gt: { '+': [1, 2] } } } }, { count: { resource: 'warning', where: { field: 'points', gt: { ref: '$input.mine' } } } }, { count: { resource: 'warning', where: { not: { all: [{ field: 'points', gt: 1 }] } } } }, { sum: { resource: 'warning', field: 'nothing' } }, { '-': [1, 2] }, 100]) expect(open(value), JSON.stringify(value)).toBeUndefined()
  })

  it('goes back as it was where nothing of it was changed, and equal ones are one', () => {
    const list = listOf('warning')
    const loose = tableOf([{ name: 'n', value: { count: { where: { all: [{ field: 'account_id', eq: { ref: '$actor.id' } }] }, resource: 'warning' } } }], [over('a', 'n')])
    const opened = openedCount('n', inputsIn(loose).get('n'), list) ?? expect.fail('not opened')
    expect(JSON.stringify(withCounting(loose, opened, list).table)).toBe(JSON.stringify(loose))
    // (there and back again)
    const other = { ...opened, whose: 'account_id $record.created_by' }
    expect(JSON.stringify(withCounting(loose, { ...other, whose: opened.whose }, list).table)).toBe(JSON.stringify(loose))
    const changed = withCounting(loose, other, list)
    expect([changed.name, JSON.stringify(literalAt(changed.table, '/inputs/0/value/count/where'))]).toEqual(['n', '{"field":"account_id","eq":{"ref":"$record.created_by"}}'])
    const both = tableOf([mine, { name: 'n', value: { count: { resource: 'warning', where: { field: 'account_id', eq: { ref: '$record.created_by' } } } } }, { name: 'twice', value: { '*': [{ ref: '$input.n' }, 2] } }], [over('a', 'n'), over('b', 'mine'), over('c', 'twice')])
    const same = withCounting(both, { ...NO_COUNT, input: 'n', name: 'n', resource: 'warning', whose: 'account_id $actor.id' }, list)
    expect([same.name, [...inputsIn(same.table).keys()], literalAt(same.table, '/rows/0/when/field'), literalAt(same.table, '/inputs/1/value/*/0/ref')]).toEqual(['mine', ['mine', 'twice'], '$input.mine', '$input.mine'])
    expect(withCounting(both, { ...NO_COUNT, resource: 'warning', whose: 'account_id $actor.id' }, list)).toEqual({ table: both, name: 'mine' })
  })

  it('has a name that says what is counted and nothing of whose, or one that somebody typed, and its lines go with it', () => {
    const list = listOf('warning')
    const of: Counting = { ...NO_COUNT, resource: 'warning', whose: 'account_id $actor.id' }
    expect([neutralName(of, terms), neutralName({ ...of, field: 'points' }, terms), inNames('Cảnh cáo của Đạt!'), inNames('12'), inNames('警告')]).toEqual(['warnings', 'points_of_warnings', 'canh_cao_cua_dat', undefined, undefined])
    const table = tableOf([{ ...mine, name: 'warnings' }, { name: 'warnings_2', value: 1 }], [over('a', 'warnings')])
    expect(withCounting(table, { ...of, whose: 'account_id $record.created_by' }, list).name).toBe('warnings_3')
    const renamed = withCounting(table, { ...of, input: 'warnings', name: 'Their slips' }, list)
    expect([renamed.name, literalAt(renamed.table, '/rows/0/when/field'), literalAt(renamed.table, '/inputs/0/name')]).toEqual(['their_slips', '$input.their_slips', 'their_slips'])
    expect([isTaken(table, { ...of, name: 'Warnings 2' }), isTaken(table, { ...of, input: 'warnings', name: 'warnings' }), isTaken(table, { ...of, name: 'x' })]).toEqual([true, false, false])
  })

  it('is taken away when nothing reads it, and the votes that a line waits for are not listed', () => {
    const table = tableOf([mine, gates, voters, votes, { name: 'spare', value: 5 }], [over('a', 'gates'), { key: 'w', when: { any: [{ field: '$request.approval_request', eq: null }, { field: '$input.votes', lt: 1 }] }, then: { effect: 'deny' } }])
    expect(listedIn(table)).toEqual(['mine', 'gates', 'spare'])
    expect([readersOf(table, 'mine'), readersOf(table, 'gates'), readersOf(table, 'spare')]).toEqual([{ lines: ['a'], inputs: ['gates'] }, { lines: ['a'], inputs: [] }, { lines: [], inputs: [] }])
    expect([takeInput(table, 'mine'), takeInput(table, 'gates')]).toEqual([table, table])
    expect([...inputsIn(takeInput(table, 'spare')).keys()]).toEqual(['mine', 'gates', 'voters', 'votes'])
    expect(literalAt(takeInput(tableOf([mine]), 'mine'), '/inputs')).toBeUndefined()
    // (and one that was counted in the box, and whose condition was taken away again, is not left behind)
    const row = { key: 'a', when: { field: 'amount', gt: 1 }, then: { effect: 'deny' } }
    expect(settled(tableOf([mine], [row]), tableOf([], [row]), 0)).toEqual(tableOf([], [row]))
    expect(settled(tableOf([mine, voters], [row]), tableOf([voters], [row]), 0)).toEqual(tableOf([voters], [row]))
  })

  it('is said as its box says it, or in the words of a rule with its numbers to press', () => {
    const table = tableOf([mine, gates, { name: 'mean', value: { mean: { resource: 'warning', field: 'points', where: { field: 'points', gt: 7 } } } }])
    const place = { ...placeIn(table, 'invoice', terms), places: { of: new Map<unknown, string>(), inputs: new Map([['gates', '/inputs/1/value']]) } }
    const lists = new Map([['warning', listOf('warning', table)]])
    const words = (name: string) => wordsOfInput(place, name, lists)
    expect([plain(words('mine').words), plain(words('gates').words), plain(words('mean').words)]).toEqual(['how many warnings the one who asks has', '(1000 − mine)', 'the average points of the warnings whose points is above 7'])
    expect([words('mine').opened?.whose, words('gates').opened, words('mean').opened]).toEqual(['account_id $actor.id', undefined, undefined])
    expect(words('gates').words.flatMap((part) => (typeof part === 'string' || part.kind === 'input' ? [] : [part.spot?.at]))).toEqual(['/inputs/1/value/-/0'])
  })

  it('is kept as a text and read again', () => {
    const of: Counting = { input: 'n', name: 'n', resource: 'warning', field: 'points', whose: 'account_id $actor.id', loose: true, only: only({ field: 'points', gt: 1 }, {}), at: '/rows/0/when/all/1' }
    expect(countingIn(textOfCounting(of))).toEqual(of)
    expect([countingIn(undefined), countingIn('[]'), countingIn('{"name":"x"}'), countingIn(textOfCounting(NO_COUNT))]).toEqual([undefined, undefined, undefined, NO_COUNT])
  })
})

it('a sum is said in the sentence of its line, and a number of it is changed there', () => {
  const sum = { name: 'points', value: { sum: { resource: 'warning', field: 'points', where: { field: 'account_id', eq: { ref: '$actor.id' } } } } }
  const of = (op: string) => plain(tableWords(tableOf([sum], [{ key: 'a', when: { all: [{ field: '$request.action', eq: 'get' }, { field: '$input.points', [op]: 3 }] }, then: { effect: 'deny' } }]), 'invoice', terms).rows[0]?.words ?? [])
  expect(['gt', 'gte', 'lt', 'lte', 'eq', 'ne'].map((op) => of(op).replace('somebody asks to open an invoice, and the warnings of the one who asks ', ''))).toEqual(['add up to more than 3 in points', 'add up to at least 3 in points', 'add up to less than 3 in points', 'add up to at most 3 in points', 'add up to exactly 3 in points', 'do not add up to 3 in points'])
})

it('a count has one sentence wherever it is said: the line, its condition and the box say whose it is in the same words', () => {
  const list = (resource: string) => listOf(resource)
  const lineOf = (resource: string, whose: string, than: object, field = '') => {
    const { table, name } = withCounting(tableOf(), { ...NO_COUNT, resource, whose, field }, list(resource))
    const [row] = tableWords({ ...(table as Json), rows: [{ key: 'a', when: { all: [{ field: '$request.action', eq: 'approve' }, { field: `$input.${name}`, ...than }] }, then: { effect: 'deny' } }] }, 'invoice', terms).rows
    const alone = plain(sentence(placeIn(table, 'invoice', terms), { field: `$input.${name}`, ...than }))
    return [plain(row?.words ?? []).replace('somebody asks to approve an invoice', '…').replace(' asks to approve an invoice', ' …'), alone]
  }
  expect(lineOf('warning', 'account_id $record.created_by', { gt: 3 })).toEqual(['… whose maker has more than 3 warnings', 'its maker has more than 3 warnings'])
  expect(lineOf('warning', 'account_id $record.created_by', { lt: 1 })).toEqual(['… whose maker has no warning', 'its maker has no warning'])
  expect(lineOf('warning', 'created_by $record.created_by', { gte: 1 })).toEqual(['… whose maker wrote at least one warning', 'its maker wrote at least one warning'])
  expect(lineOf('warning', 'updated_by $record.created_by', { lte: 2 })).toEqual(['… whose maker was the last to change at most 2 warnings', 'its maker was the last to change at most 2 warnings'])
  expect(lineOf('warning', 'account_id $actor.id', { gt: 3 })).toEqual(['somebody who has more than 3 warnings …', 'the one who asks has more than 3 warnings'])
  expect(lineOf('invoice', 'customer_id $record.customer_id', { gt: 3 })).toEqual(['…, while the same customer has more than 3 invoices', 'the same customer has more than 3 invoices'])
  expect(lineOf('deal', 'buyer_id $record.created_by', { gt: 3 })).toEqual(['…, while there are more than 3 deals whose buyer is the one who made this invoice', 'there are more than 3 deals whose buyer is the one who made this invoice'])
  expect(lineOf('line', 'invoice_id $record.id', { gt: 3 })).toEqual(['…, with more than 3 lines of its own', 'it has more than 3 lines of its own'])
  expect(lineOf('warning', 'account_id $record.created_by', { gt: 3 }, 'points')[0]).toBe('…, and the warnings of the one who made this invoice add up to more than 3 in points')
  // (two lines that count for two people, or two lists, never read the same)
  const all = ['warning', 'deal', 'line', 'invoice'].flatMap((resource) => [...list(resource).whoses.map(({ key }) => key), ANYBODY].flatMap((whose) => [{ gt: 3 }, { lt: 1 }].map((than) => lineOf(resource, whose, than)[0])))
  expect(new Set(all).size).toBe(all.length)
})

describe('the number that comes out', () => {
  /** What the service would answer of a number, by the lines of the table that it is asked. */
  const answerOf = (table: Json, units: bigint, scale: number): string => {
    for (const row of table['rows'] as { key: string; when: Json }[]) {
      const [op, than] = Object.entries((row.when['all'] as Json[])[1] ?? {}).find(([name]) => name !== 'field') ?? []
      const digits = (text: string) => { const [whole = '', part = ''] = text.replace('-', '').split('.'); return BigInt(whole + part.padEnd(scale, '0')) * (text.startsWith('-') ? -1n : 1n) }
      const limit = digits(JSON.stringify(than))
      if (op === 'gte' ? units >= limit : units < limit) return row.key
    }
    return 'default'
  }
  it('confirms one exact sum in its own scale and for the same action', () => {
    const table = questionOfNumber({}, { sum: { resource: 'deal', field: 'fee' } }, -1234567890123456789n, 2, 'create')
    expect(canonicalJson(table['rows'])).toContain('{"eq":-12345678901234567.89,"field":"$input.number"}')
    expect(literalAt(table, '/rows/0/when/all/0')).toEqual({ field: '$request.action', eq: 'create' })
  })
  it.each([[0, false], [0, true], [2, true]] as const)('is found between ever closer numbers, with %i digits behind the point', (scale, isSum) => {
    const value = { count: { resource: 'warning', where: { all: [{ field: 'a', eq: 1 }, { field: 'b', eq: { ref: '$record.id' } }] } } }
    const numbers = [0n, 1n, 2n, 3n, 4n, 7n, 9n, 11n, 12n, 99n, 100n, 437n, 999n, 1000n, 1001n, 123_456n, 98_765_432_101n, ...(isSum ? [-1n, -2n, -100n, -101n, -12_345n] : [])]
    for (const number of numbers) {
      let between: Between = isSum ? {} : { low: 0n }
      let rounds = 0
      while (foundIn(between) === undefined) {
        const steps = stepsOf(between, 10n ** BigInt(scale), value)
        expect(steps.toSorted((a, b) => (a < b ? -1 : 1)), 'from the smallest').toEqual(steps)
        between = betweenAfter(answerOf(questionOfNumber({}, value, steps, scale), number, scale), steps, between) ?? expect.fail('untold')
        expect(++rounds, `${String(number)} ${JSON.stringify(steps.map(String))}`).toBeLessThan(16)
      }
      expect(foundIn(between)).toBe(number)
    }
    expect(betweenAfter('default', [1n], {})).toBeUndefined()
    expect([inDigits(-5n, 2), inDigits(1234n, 2), inDigits(0n, 2), inDigits(70n, 0)]).toEqual(['-0.05', '12.34', '0.00', '70'])
  })
})

/** Every table of a rule that the documents and the examples show, or ship. */
function tablesIn(value: unknown): Json[] {
  if (Array.isArray(value)) return value.flatMap(tablesIn)
  return !isObject(value) ? [] : Array.isArray(value['inputs']) && value['inputs'].every((one) => isObject(one) && 'name' in one && 'value' in one) ? [value] : Object.values(value).flatMap(tablesIn)
}
const DOCS = new URL('../../../../../docs/', import.meta.url).pathname
function blocksOf(file: string): unknown[] {
  return [...readFileSync(join(DOCS, file), 'utf8').matchAll(/^```json\n([\s\S]*?)^```/gm)].flatMap(([, text = '']) => {
    try {
      const value: unknown = parseJson(text)
      return [Array.isArray(value) ? { inputs: value } : value] // (a list of inputs alone)
    } catch {
      return [] // (a page may show a part of one)
    }
  })
}

it('every input that the documents and the examples have is opened and put back as it was, or left as it is', () => {
  const tables = [...documents.flatMap(({ value }) => tablesIn(value)), ...readdirSync(DOCS).filter((file) => file.endsWith('.md')).flatMap((file) => blocksOf(file).flatMap(tablesIn))]
  /** A list whose fields are those that the table names, of the kind that their names and their values have. */
  const readablesOf = (table: Json, resource: string): readonly Readable[] => {
    const names = new Set([...JSON.stringify(table).matchAll(/"(?:field|ref)":"(?:\$record\.)?(\w+)"/g)].flatMap(([, name]) => (name === undefined ? [] : [name])))
    return [...(OF['invoice'] ?? []).filter(({ name }) => name.startsWith('$')), ...stamps, ...[...names].filter((name) => !stamps.some((one) => one.name === name)).map((name) => readable(name, /_id$|^(user|person|department)$/.test(name) ? 'ref' : /^(amount|total|quantity|points|price|discount_pct|qty)$/.test(name) ? 'decimal' : 'string', { empty: resource.length % 2 === 0 }))]
  }
  const seen = { opened: 0, left: 0 }
  for (const shown of tables) {
    const table = parseJson(JSON.stringify(shown))
    for (const [name, value] of inputsIn(table)) {
      const read = readOf(value)
      const list = read === undefined ? undefined : countableOf(placeIn(table, 'invoice', { ...terms, fieldsOf: (of) => readablesOf(shown, of).filter(({ kind }) => kind === 'ref').map((one) => ref(one.name, one.name === 'user_id' ? '/accounts' : `/${one.name}`)) }), read.resource, readablesOf(shown, read.resource), readablesOf(shown, 'invoice'), LISTS)
      const opened = list === undefined ? undefined : openedCount(name, value, list)
      if (opened === undefined || list === undefined) { seen.left++; continue }
      expect(JSON.stringify(withCounting(table, opened, list).table), name).toBe(JSON.stringify(table))
      // what the box writes of it says the same, whatever the order
      const again = openedCount(name, valueOfCounting({ ...opened, input: '' }, list, tableOf()), list)
      expect(canonicalJson({ ...again, loose: false, at: '' }), name).toBe(canonicalJson({ ...opened, loose: false, at: '' }))
      seen.opened++
    }
  }
  expect(Math.min(seen.opened, seen.left), JSON.stringify(seen)).toBeGreaterThan(10)
})
