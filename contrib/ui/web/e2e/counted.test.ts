// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the box of a count offers is saved, and counts the records that its sentence names: asked of a real service, for every list of an application beside every resource with a rule
// (TestWhatIsCountedIsWhatItsSentenceSays of contrib/ui, and the tests of examples/orders and examples/erp beside offered.test.ts). Of the service the save and the trial are asked,
// and the sentence is read here as a person reads it: whose they are, by the words alone.
import { describe, expect, it } from 'vitest'
import type { Json } from '../src/__fixtures__/grammar'
import { type Catalogue, type Readable, catalogueOf, fieldsOf, manyOf, readablesOf } from '../src/logic/catalogue'
import { ANYBODY, type Countable, type Counting, NO_COUNT, countableOf, isOfEach, openedCount, questionOfNumber, readOf, valueOfCounting, withCounting, wordsOfCounting } from '../src/logic/count'
import { comparedIn } from '../src/logic/condition'
import { fieldLabel, spaced } from '../src/logic/fields'
import { addCondition } from '../src/logic/rule-edit'
import { type Place, type Terms, inputsIn, placeIn, plain } from '../src/logic/words'
import { type FieldDoc, parseJson } from '../src/sdk'
import { made } from './offer'

const url = process.env['Z0_E2E_URL'] ?? ''
const TOKEN = process.env['Z0_E2E_TOKEN'] ?? ''
async function call(method: string, path: string, body?: unknown, by = TOKEN): Promise<{ readonly status: number; readonly body: Json }> {
  const answer = await fetch(url + path, { method, headers: { Accept: 'application/json', 'Content-Type': method === 'PATCH' ? 'application/merge-patch+json' : 'application/json', Authorization: `Bearer ${by}`, ...(method === 'PATCH' ? { 'If-Match': '"1"' } : {}) }, ...(body === undefined ? {} : { body: JSON.stringify(body) }) })
  return { status: answer.status, body: (await answer.json()) as Json }
}
const got = async (path: string): Promise<Json> => {
  const { status, body } = await call('GET', path)
  expect(status, `${path} ${JSON.stringify(body)}`).toBe(200)
  return body
}

interface Service {
  readonly all: Catalogue
  readonly fields: ReadonlyMap<string, readonly FieldDoc[]>
  readonly readables: ReadonlyMap<string, readonly Readable[]>
  readonly decisions: ReadonlyMap<string, Json>
}
/** All that the page reads of the service, of every resource whose rows read a record and that has a list. */
async function serviceOf(): Promise<Service> {
  const all = catalogueOf(await got('/catalogue.json?view=compact'))
  const names = [...all.resources.keys()]
  const readables = new Map(await Promise.all(names.map(async (name) => [name, readablesOf(await got(`/catalogue.json?view=rule&resource=${name}`))] as const)))
  return {
    all,
    fields: new Map(await Promise.all(names.map(async (name) => [name, fieldsOf(catalogueOf(await got(`/catalogue.json?resource=${name}`)))] as const))),
    readables: new Map([...readables].filter(([name, some]) => name !== 'outbox_message' && some.some((one) => !one.name.startsWith('$')))),
    decisions: new Map(((await got('/decisions?limit=200'))['items'] as Json[]).map((one) => [String(one['resource']), one])),
  }
}
const termsOf = ({ all, fields }: Service, ruled: string): Terms => ({ one: spaced(ruled), oneOf: spaced, fieldsOf: (name) => fields.get(name) ?? [], many: (name) => manyOf(all, name), listOf: (name) => all.resources.get(name)?.path, at: (path) => [...all.resources].find(([, one]) => one.path === path)?.[0], acts: (name) => all.resources.get(name)?.actor === true })
const listOf = (service: Service, ruled: string, counted: string, place: Place): Countable => countableOf(place, counted, service.readables.get(counted) ?? [], service.readables.get(ruled) ?? [], service.all.resources)
const placeOf = (service: Service, ruled: string, table: unknown = {}): Place => placeIn(table, ruled, termsOf(service, ruled))

/** The rule of a resource, which is made where there is none. */
async function decisionOf(resource: string): Promise<string> {
  const [there] = (await got(`/decisions?resource=${resource}`))['items'] as Json[]
  return String(there?.['id'] ?? (await call('POST', '/decisions', { name: `rule-of-${resource}`, resource })).body['id'])
}

/** What the save says of these inputs, each read by a line: the faults by the number of the input. */
async function faultsOf(decision: string, values: readonly unknown[]): Promise<ReadonlyMap<number, { readonly code: string; readonly detail: string }>> {
  const inputs = values.map((value, i) => ({ name: `n_${String(i)}`, value }))
  const table = { ...questionOfNumber({}, 0, [1n], 0), inputs, rows: inputs.map(({ name }) => ({ key: name, when: { all: [{ field: '$request.action', eq: 'get' }, { field: `$input.${name}`, gte: 1 }] }, then: { effect: 'allow' } })) }
  const { status, body } = await call('POST', '/batch', { dry_run: true, operations: [{ resource: 'decision_versions', op: 'create', body: { decision_id: decision, table } }] })
  if (status === 200) return new Map()
  return new Map(((body['errors'] as { field: string; code: string; detail: string }[] | undefined) ?? expect.fail(JSON.stringify(body))).map(({ field, code, detail }) => [Number(/\/inputs\/(\d+)/.exec(field)?.[1] ?? expect.fail(`${field}: ${detail}`)), { code, detail }]))
}

describe.skipIf(url === '')('each choice of whose', async () => {
  const service = url === '' ? undefined : await serviceOf()
  const ruled = [...(service?.readables.keys() ?? [])]
  it.each(ruled.map((name) => [name] as const))('is saved for the rule of %s with every list, or is one that the app has no index for, which the box does not offer', { timeout: 120_000 }, async (name) => {
    if (service === undefined) return
    const decision = await decisionOf(name)
    const all = [...service.readables.keys()].flatMap((counted) => {
      const list = listOf(service, name, counted, placeOf(service, name))
      const [number] = list.numbers
      const hole = list.numbers.find(({ empty }) => empty)
      const value = (of: Partial<Counting>) => valueOfCounting({ ...NO_COUNT, resource: counted, ...of }, list, {})
      // (what is not of the record of the rule is the same for every rule: it is asked of the list's own)
      return [...list.whoses, undefined].filter((whose) => counted === name || (whose !== undefined && isOfEach(whose))).flatMap((whose, i) => [
        { counted, whose, value: value({ whose: whose?.key ?? ANYBODY }) },
        ...(number === undefined || (counted !== name && i > 0) ? [] : [{ counted, whose, value: value({ whose: whose?.key ?? ANYBODY, field: number.field }) }]),
        ...(hole === undefined || (counted !== name && i > 0) ? [] : [{ counted, whose, value: value({ whose: whose?.key ?? ANYBODY, field: hole.field, only: addCondition(NO_COUNT.only, 0, { field: hole.field, ne: null }) }) }]),
      ])
    })
    const groups = Array.from({ length: Math.ceil(all.length / 8) }, (_, i) => all.slice(i * 8, i * 8 + 8))
    const refused: string[] = []
    let offered = 0
    for (let at = 0; at < groups.length; at += 6) {
      await Promise.all(groups.slice(at, at + 6).map(async (group) => {
        const faults = await faultsOf(decision, group.map(({ value }) => value))
        for (const [i, { counted, whose, value }] of group.entries()) {
          const fault = faults.get(i)
          if (fault === undefined) offered++
          // (what is read once for each record needs an index: the box asks the service and leaves it out)
          else if (fault.code !== 'unindexed_read' || whose === undefined || !isOfEach(whose) || !['created_by', 'updated_by'].includes(whose.field)) refused.push(`${counted} ${JSON.stringify(value)}: ${fault.detail}`)
        }
      }))
    }
    expect(refused).toEqual([])
    expect(offered).toBeGreaterThan(5)
  })

  it('and each condition of “Only those” is saved with every list', { timeout: 120_000 }, async () => {
    if (service === undefined) return
    const refused: string[] = []
    let many = 0
    for (const name of ruled) {
      const list = listOf(service, name, name, placeOf(service, name))
      // (beside an edge that both have, for what is compared with the record of the rule is counted for each of them)
      const edge = list.whoses.find((one) => isOfEach(one) && !['created_by', 'updated_by'].includes(one.field))
      const nodes = comparedIn(list.names, list.place).flatMap((one) => made(one, list)).filter((node) => edge !== undefined || !JSON.stringify(node).includes('"$record.'))
      const decision = await decisionOf(name)
      const values = nodes.map((node) => valueOfCounting({ ...NO_COUNT, resource: name, whose: edge?.key ?? ANYBODY, only: addCondition(NO_COUNT.only, 0, node) }, list, {}))
      many += values.length
      for (let at = 0; at < values.length; at += 14) for (const [i, { detail }] of await faultsOf(decision, values.slice(at, at + 14))) refused.push(`${JSON.stringify(values[at + i])}: ${detail}`)
    }
    expect(refused).toEqual([])
    expect(many).toBeGreaterThan(30)
  })

  it('puts back every input of the rules that are in force as it was, or leaves it', { timeout: 120_000 }, async () => {
    if (service === undefined) return
    for (const [name, { active_version_id: id }] of service.decisions) {
      if (typeof id !== 'string' || !service.readables.has(name)) continue
      const table = parseJson(JSON.stringify((await got(`/decision_versions/${id}`))['table']))
      for (const [input, value] of inputsIn(table)) {
        const counted = readOf(value)?.resource ?? ''
        if (!service.readables.has(counted)) continue
        const list = listOf(service, name, counted, placeOf(service, name, table))
        const opened = openedCount(input, value, list)
        if (opened !== undefined) expect(JSON.stringify(withCounting(table, opened, list).table), `${name} ${input}`).toBe(JSON.stringify(table))
      }
    }
  })
})

/** The records that a sentence names, read as a person reads it: of `all`, those of whom it says, for somebody who asks and a record. */
function namedBy(sentence: string, all: readonly Json[], asker: string, record: Json, ruled: string, { fields, all: catalogue }: Service, counted: string): readonly Json[] {
  const docs = (resource: string) => fields.get(resource) ?? []
  const called = (resource: string, label: string) => docs(resource).find((field) => fieldLabel(field).toLocaleLowerCase() === label)?.name ?? expect.fail(`no field of ${resource} is called ${label}`)
  const edgesTo = (resource: string) => docs(counted).filter(({ options }) => typeof options === 'object' && 'href' in options && options.href.endsWith(catalogue.resources.get(resource)?.path ?? '?')).map(({ name }) => name)
  const [people] = [...catalogue.resources].find(([, { actor }]) => actor) ?? ['']
  const one = spaced(ruled)
  const whoOf = (text: string): unknown => (text === 'the one who asks' ? asker : text === `the one who made this ${one}` ? record['created_by'] : text === `this ${one}` ? record['id'] : record[called(ruled, /^the (.+) of this /.exec(text)?.[1] ?? '')])
  const is = (field: string, id: unknown) => all.filter((each) => typeof each[field] === 'string' && typeof id === 'string' && each[field].toLowerCase() === id.toLowerCase())
  const only = (names: readonly string[]): string => { expect(names, sentence).toHaveLength(1); return names[0] ?? '' }
  const many = `how many ${manyOf(catalogue, counted)}`
  expect(sentence.startsWith(many), sentence).toBe(true)
  const tail = sentence.slice(many.length)
  if (/^, whoever (they are about|wrote them)$/.test(tail)) return all
  const person = /^ (the one who asks|the one who made this .+?) (has|wrote|changed last)$/.exec(tail)
  if (person !== null) return is(person[2] === 'has' ? only(edgesTo(people)) : person[2] === 'wrote' ? 'created_by' : 'updated_by', whoOf(person[1] ?? ''))
  if (tail === ` of this ${one}`) return is(only(edgesTo(ruled)), record['id'])
  const same = /^ for the same (.+) as this /.exec(tail)?.[1]
  if (same !== undefined) return is(called(counted, same), record[called(ruled, same)])
  const [, field = '', whom = ''] = /^ whose (.+?) is (the one who .+|this .+|the .+ of this .+)$/.exec(tail) ?? expect.fail(`nobody can read “${sentence}”`)
  return is(called(counted, field), whoOf(whom))
}

const isShop = process.env['Z0_E2E_COUNTED'] !== undefined
describe.skipIf(!isShop)('the number of a count', () => {
  it('is that of the records which its sentence names, and a sum is theirs', { timeout: 180_000 }, async () => {
    const people = Object.fromEntries(((await got('/accounts'))['items'] as { id: string; name: string }[]).map(({ id, name }) => [name, id])) as Record<'Bob' | 'Cara' | 'Dave', string>
    const make = async (path: string, body: Json, by = TOKEN): Promise<string> => { const answer = await call('POST', path, body, by); expect(answer.status, `${path} ${JSON.stringify(answer.body)}`).toBe(201); return String(answer.body['id']) }
    const bill = (customer: string, by: string) => make('/invoices', { customer, amount: '10.00', issued: '2026-12-01' }, by)
    const first = await bill('Florist', 'bob')
    for (const [customer, by] of [['Baker', 'bob'], ['Florist', 'cara'], ['Baker', TOKEN]] as const) await bill(customer, by)
    expect((await call('PATCH', `/invoices/${first}`, { customer: 'Painter' }, 'cara')).status).toBe(200)
    for (const [who, points, by] of [[people.Bob, 2, TOKEN], [people.Bob, 3, 'cara'], [people.Cara, 5, 'bob'], [people.Dave, undefined, 'bob']] as const) await make('/warnings', { reason: 'Late', account_id: who, ...(points === undefined ? {} : { points }) }, by)
    for (const [who, by] of [[people.Bob, 'cara'], [people.Bob, 'bob'], [undefined, 'bob'], [people.Cara, TOKEN]] as const) await make('/shifts', { day: '2026-12-01', ...(who === undefined ? {} : { account_id: who }) }, by)
    for (const [who, by] of [[people.Bob, TOKEN], [people.Dave, 'bob']] as const) await make('/members', { account_id: who, position: 'helper' }, by)
    const [deed, other] = [await make('/deeds', { name: 'Lease' }, 'bob'), await make('/deeds', { name: 'Sale' }, 'cara')]
    for (const [of, by] of [[deed, 'bob'], [deed, 'cara'], [other, 'bob']] as const) await make('/deed_lines', { deed_id: of, amount: '7.50' }, by)
    await make('/deed_marks', { word: 'x', deed_id: deed }, 'cara')
    await make('/deed_marks', { word: 'y' }, 'cara')

    const service = await serviceOf()
    const records = new Map(await Promise.all(['invoice', 'warning', 'shift', 'member', 'deed', 'deed_line', 'deed_mark', 'account'].map(async (name) => [name, (await got(`${service.all.resources.get(name)?.path ?? ''}?limit=200`))['items'] as Json[]] as const)))
    const seen = { some: 0, none: 0, sums: 0, untold: 0 }
    for (const [name, mine] of records) {
      const rule = String(service.decisions.get(name)?.['id'])
      for (const [counted, all] of records) {
        const list = listOf(service, name, counted, placeOf(service, name))
        const offered = [...list.whoses.filter((one) => !(isOfEach(one) && ['created_by', 'updated_by'].includes(one.field))).map(({ key }) => key), ANYBODY]
        const cases = offered.flatMap((whose) => ['', ...list.numbers.map(({ field }) => field)].flatMap((field) => mine.slice(0, 3).flatMap((record) => [people.Bob, people.Cara, 'lan'].map((asker) => ({ whose, field, record, asker })))))
        for (let at = 0; at < cases.length; at += 12) await Promise.all(cases.slice(at, at + 12).map(async ({ whose, field, record, asker }) => {
          const isHole = list.numbers.some((one) => one.field === field && one.empty)
          const of: Counting = { ...NO_COUNT, resource: counted, whose, field, ...(isHole ? { only: addCondition(NO_COUNT.only, 0, { field, ne: null }) } : {}) }
          const sentence = plain(wordsOfCounting({ ...of, field: '', only: NO_COUNT.only }, list))
          const named = namedBy(sentence, all, asker, record, name, service, counted)
          const number = field === '' ? BigInt(named.length * 100) : named.reduce((sum, one) => sum + BigInt(Math.round(Number(one[field] ?? 0) * 100)), 0n)
          // (beside a record that has nothing there nobody can tell, where there is one to compare it with, and the box says so)
          const by = list.whoses.find(({ key }) => key === whose)
          const isUntold = by !== undefined && isOfEach(by) && (record[by.ref.replace('$record.', '')] ?? null) === null && all.some((one) => (one[by.field] ?? null) !== null && (!isHole || (one[field] ?? null) !== null))
          const { status, body } = await call('POST', `/decisions/${rule}/evaluate`, { table: questionOfNumber({}, valueOfCounting(of, list, {}), [number, number + 1n], 2), action: 'get', record_id: record['id'], facts: { '$actor.id': asker } })
          expect([status, body['row']], `${sentence} ${field} of ${name} ${JSON.stringify(record)} for ${asker}: ${String(number)} ${JSON.stringify(body)}`).toEqual(isUntold ? [422, 'from-1'] : [200, 'from-0'])
          seen[isUntold ? 'untold' : field !== '' ? 'sums' : named.length > 0 ? 'some' : 'none']++
        }))
      }
    }
    expect(Math.min(seen.some, seen.none, seen.sums), JSON.stringify(seen)).toBeGreaterThan(50)
    expect(seen.untold, JSON.stringify(seen)).toBeGreaterThan(5)
  })
})
