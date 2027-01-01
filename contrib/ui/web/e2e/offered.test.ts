// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the page offers for a line of a rule is saved: each comparison of each name, each list of fields, and lines on which a person did one thing after another. It is
// asked of a real service, for every resource of an application, by a dry run of the save (TestWhatIsOfferedForALineIsSaved of contrib/ui, examples/orders and
// examples/erp start one, name it in Z0_E2E_URL and run this with vitest). Where Z0_E2E_TRIED names a resource, what "Is it so?" says of a condition is held against what the
// engine answers for a line of that condition alone.
import { describe, expect, it } from 'vitest'
import { type Json, generator } from '../src/__fixtures__/grammar'
import { type Catalogue, type Readable, catalogueOf, fieldsOf, manyOf, readablesOf } from '../src/logic/catalogue'
import { type Name, type Other, type Way, atomWith, beginWith, comparedIn, nameTurned, namesIn, namesRead, othersOf, valueOf, wayTurned, openedOf, waysOf } from '../src/logic/condition'
import { WHOLE, questionOf, soOf } from '../src/logic/is-it-so'
import { addCondition, copyCondition, copyLine, isUnsaid, literalAt, mayNest, partsOfLine, piecesIn, putAt, regroupAt, takeAt, taken, withActions, withEffect, withFields, withoutBlanks, wrapAt } from '../src/logic/rule-edit'
import { spaced } from '../src/logic/fields'
import { type Answers, type Asked, BEGIN, type Does, type Offer, type Who, byState, linesOf, offerOf } from '../src/logic/questions'
import { type Place, type Terms, placeIn } from '../src/logic/words'
import { type PermissionAnswer, parseJson } from '../src/sdk'

const url = process.env['Z0_E2E_URL'] ?? ''
const headers: Record<string, string> = { Accept: 'application/json', 'Content-Type': 'application/json', Authorization: `Bearer ${process.env['Z0_E2E_TOKEN'] ?? ''}` }
async function call(method: string, path: string, body?: unknown): Promise<{ readonly status: number; readonly body: Json }> {
  const answer = await fetch(url + path, { method, headers, ...(body === undefined ? {} : { body: JSON.stringify(body) }) })
  return { status: answer.status, body: (await answer.json()) as Json }
}
const got = async (path: string): Promise<Json> => {
  const { status, body } = await call('GET', path)
  expect(status, `${path} ${JSON.stringify(body)}`).toBe(200)
  return body
}

/** All that the page knows of the rule of a resource. */
interface Ruled {
  readonly resource: string
  readonly decision: string
  readonly catalogue: Catalogue
  readonly names: readonly Name[]
  readonly actions: readonly string[]
  readonly place: Place
  /** The first list that may stand for people. */
  readonly list: { readonly resource: string; readonly edge: string } | undefined
}
/** A text field of each resource, whose values are no ids. */
const TEXTS = new Map<string, string>()
const listOf = (name: string, resource: string, field: string | undefined) => (field === undefined ? [] : [{ name, value: { values: { resource, field } } }])
const INPUTS = (resource: string) => [{ name: 'n', value: { count: { resource, where: { field: 'id', eq: { ref: '$record.id' } } } } }, ...listOf('makers', resource, 'created_by'), ...listOf('ids', resource, 'id'), ...listOf('texts', resource, TEXTS.get(resource)), { name: 'limit', value: 100 }]
// (no rule counts the messages of the outbox)
const tableOf = (resource: string, rows: readonly unknown[], isPrivate = resource === 'outbox_message'): unknown => parseJson(JSON.stringify({ hit: 'PRIORITY', inputs: isPrivate ? [] : INPUTS(resource), outputs: [{ name: 'effect', values: ['deny', 'allow'] }], default: { effect: 'deny' }, rows }))
/** Whether the rows of a resource read no record at all: then nothing of one is listed. */
const readsNone = (readables: readonly Readable[]): boolean => readables.every(({ name }) => name.startsWith('$'))

async function rulesOf(): Promise<readonly Ruled[]> {
  const compact = await got('/catalogue.json?view=compact')
  const all = catalogueOf(compact)
  const decisions = new Map(((await got('/decisions?limit=200'))['items'] as Json[]).map((one) => [one['resource'], String(one['id'])]))
  const named = (compact['resources'] as { name: string; rule?: string }[]).filter(({ rule }) => rule !== undefined).map(({ name }) => name)
  return Promise.all(
    named.map(async (resource): Promise<Ruled> => {
      const catalogue = catalogueOf(await got(`/catalogue.json?resource=${resource}`))
      const fields = fieldsOf(catalogue)
      const terms: Terms = { one: spaced(resource), oneOf: spaced, fieldsOf: (name) => (name === resource ? fields : []), many: (name) => manyOf(all, name), listOf: (name) => all.resources.get(name)?.path, acts: (name) => all.resources.get(name)?.actor === true }
      const readables: readonly Readable[] = readablesOf(await got(`/catalogue.json?view=rule&resource=${resource}`))
      const text = fields.find(({ type, options, writeOnly }) => type === 'string' && options === undefined && writeOnly !== true)
      if (text !== undefined) TEXTS.set(resource, text.name)
      const table = tableOf(resource, [], readsNone(readables) || resource === 'outbox_message')
      const decision = decisions.get(resource) ?? String((await call('POST', '/decisions', { name: `rule-of-${resource}`, resource })).body['id'])
      const lists = ((await got(`/catalogue.json?resource=${resource}&view=templates`))['people'] as { lists: { resource: string; edge: string }[] } | undefined)?.lists ?? []
      // (the members are a list with somebody in it, where there are any: choice_test.go)
      const list = lists.find((one) => one.resource === 'member') ?? lists[0]
      return { resource, decision, catalogue, list, names: namesIn(readables, table, terms), actions: readables.find(({ name }) => name === '$request.action')?.among ?? [], place: placeIn(table, resource, terms) }
    }),
  )
}

const TYPED: Readonly<Record<string, string>> = { number: '7', date: '2026-12-25', time: '2026-12-25T07:00', seconds: '300000', span: '172800000', text: 'x' }
const FORMS: Readonly<Record<string, string>> = { email: 'a@example.com', phone: '+1 415 555 2671', url: 'https://example.com', domain: 'example.com', ip: '192.0.2.1', cidr: '192.0.2.0/24' }
const ID = '1a2b3c4d-0000-4000-8000-000000000000'
/** A value as the box of its kind gives it. */
function given(name: Name, place: Place): unknown {
  const spot = valueOf(name, place) ?? expect.fail(`${name.field} has no value`)
  if (spot.is === 'choice') return spot.among?.at(-1)
  if (spot.is === 'who' || spot.is === 'record') return ID
  const one = taken({ at: '', ...spot }, FORMS[spot.type ?? ''] ?? TYPED[spot.is] ?? '', undefined)
  return 'fault' in one ? expect.fail(`${name.field}: ${one.fault}`) : one.value
}
function sideOf(name: Name, way: Way, other: Other, { names, place }: Ruled): unknown {
  if (other === 'value') return given(name, place)
  if (other === 'values') return [given(name, place)]
  return other === 'name' ? undefined : beginWith(name, way.op, other, names)
}
/** Every comparison of a name that the box can make. */
function made(name: Name, of: Ruled): readonly unknown[] {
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
function namedSides(name: Name, way: Way, { names, place }: Ruled): readonly unknown[] {
  return names.map((one) => atomWith(name.field, way.op, { ref: one.field })).filter((node) => openedOf(node, names, place)?.other === 'name')
}

interface Refusal { readonly status: number; readonly body: Json }
/** What the save says of each table. (A batch stops at its first fault, so each is a batch of its own.) */
const dryRun = async (decision: string, table: unknown): Promise<Refusal> => call('POST', '/batch', { dry_run: true, operations: [{ resource: 'decision_versions', op: 'create', body: { decision_id: decision, table } }] })
const othersFor = ({ actions }: Ruled) => [{ key: 'refuses', when: { field: '$request.action', eq: actions[0] }, then: { effect: 'deny' } }, { key: 'allows', when: { field: '$actor.owner', eq: true }, then: { effect: 'allow' } }]

describe.skipIf(url === '')('for every resource of the application', async () => {
  const rules = url === '' ? [] : await rulesOf()
  it.each(rules.map((one) => [one.resource, one] as const))('each comparison that is offered of %s is saved, and what a line cannot read is refused', { timeout: 120_000 }, async (_, of) => {
    const { names, actions, decision, resource } = of
    const isPrivate = !names.some(({ from }) => from === 'record') || resource === 'outbox_message'
    const rows: { readonly name: Name; readonly when: unknown }[] = comparedIn(names, of.place).flatMap((name) => {
      return made(name, of).map((node) => {
        // (a line of an action that can read both sides)
        const action = actions.find((one) => !namesRead(node, names).some(({ refused }) => refused.includes(one))) ?? expect.fail(`${JSON.stringify(node)} is offered and no line reads it`)
        return { name, when: { all: [{ field: '$request.action', eq: action }, node] } }
      })
    })
    expect(rows.length).toBeGreaterThan(10)
    const faults: string[] = []
    for (let from = 0; from < rows.length; from += 20) {
      const some = rows.slice(from, from + 20)
      const table = tableOf(resource, [...some.map(({ when }, i) => ({ key: `row-${String(i)}`, when, then: { effect: 'allow' } })), ...othersFor(of)], isPrivate)
      const { status, body } = await dryRun(decision, table)
      if (status !== 200) faults.push(...((body['errors'] as { field: string; detail: string }[] | undefined) ?? [{ field: '', detail: JSON.stringify(body) }]).map(({ field, detail }) => `${JSON.stringify(literalAt({ table }, field))} ${field}: ${detail}`))
    }
    expect(faults).toEqual([])
    for (const name of comparedIn(names, of.place).filter(({ refused }) => refused.length > 0).slice(0, 3)) {
      const when = { all: [{ field: '$request.action', eq: name.refused[0] }, nameTurned({}, name, names, of.place)] }
      const { status } = await dryRun(decision, tableOf(resource, [{ key: 'one', when: isUnsaid(when) ? putAt(when, '/all/1', made(name, of)[0]) : when, then: { effect: 'allow' } }]))
      expect(status, `${name.field} for ${String(name.refused[0])}`).toBe(422)
    }
  })

  it.each(rules.filter(({ names }) => names.some(({ from }) => from === 'record')).map((one) => [one.resource, one] as const))('whatever is done to a line of %s one after the other is saved, with every list of fields', { timeout: 120_000 }, async (_, of) => {
    const { names, actions, decision, resource, catalogue: { ruled: { fields } }, place } = of
    const readable = comparedIn(names, place).filter(({ refused }) => refused.length === 0)
    const every = withFields(tableOf(resource, [{ key: 'one', then: { effect: 'allow' } }, ...othersFor(of)]), 0, fields.slice(0, 64))
    const first = await dryRun(decision, every)
    expect(first.status, JSON.stringify(first.body)).toBe(200)
    for (let seed = 1; seed <= 6; seed++) {
      const { next, pick } = generator(seed * 7)
      const atoms = readable.flatMap((name) => made(name, of)).filter((node) => namesRead(node, names).every(({ refused }) => refused.length === 0))
      const atom = () => pick(atoms)
      let table = tableOf(resource, [{ key: 'one', when: { all: [{ field: '$request.action', eq: 'get' }, atom()] }, then: { effect: 'allow' } }, ...othersFor(of)])
      const done: string[] = []
      for (let step = 0; step < 14; step++) {
        const { conditions, acts } = partsOfLine(table, 0)
        const pieces = conditions.flatMap((at) => piecesIn(literalAt(table, at), at))
        const at = pieces[next(Math.max(1, pieces.length))]?.at
        const steps: readonly (readonly [string, () => unknown])[] = [
          ['add', () => addCondition(table, 0, atom())],
          ['group', () => addCondition(table, 0, { any: [atom()] })],
          ...(at === undefined ? [] : ([
            ['take', () => takeAt(table, at)],
            ['copy', () => copyCondition(table, 0, at)],
            ['wrap', () => putAt(wrapAt(table, at), `${at}/any/1`, atom())],
            ['regroup', () => regroupAt(table, at, pick(['all', 'any', 'none']))],
            ['way', () => { const one = openedOf(literalAt(table, at), names, place); const turned = one === undefined ? {} : wayTurned(one, pick(waysOf(one.name, names, place)), names, place); return isUnsaid(turned) ? table : putAt(table, at, turned) }],
          ] as const)),
          ['actions', () => withActions(table, 0, pick([undefined, [pick(actions)], actions.slice(0, 2), ...(acts === undefined ? [] : [[...new Set([...acts.names, pick(actions)])]])]))],
          ['effect', () => withEffect(table, 0, pick(['allow', 'deny']))],
          ['fields', () => (literalAt(table, '/rows/0/then/effect') === 'allow' ? withFields(table, 0, pick([undefined, fields.slice(0, 1), fields.slice(0, 3)])) : table)],
        ]
        const [word, change] = pick(steps)
        const changed = change()
        if (!mayNest(table, changed, 0)) continue
        table = changed
        done.push(word)
      }
      table = withoutBlanks(copyLine(table, 0, 'One (copy)').table, 0)
      const { status, body } = await dryRun(decision, table)
      expect(status, `${done.join(', ')}: ${JSON.stringify(table)} ${JSON.stringify(body)}`).toBe(200)
    }
  })
})

const tried = process.env['Z0_E2E_TRIED']
describe.skipIf(url === '' || tried === undefined)('what “Is it so?” says', () => {
  it('is what the engine answers for a line of each condition alone', { timeout: 180_000 }, async () => {
    const of = (await rulesOf()).find(({ resource }) => resource === tried) ?? expect.fail('no such resource')
    const { names, resource, decision, catalogue } = of
    const fields = fieldsOf(catalogue)
    const record = (empty: boolean): Json => ({ id: ID, version: 1, created_at: '2026-12-01T00:00:00Z', updated_at: '2026-12-02T00:00:00Z', created_by: empty ? null : ID, updated_by: ID, created_kind: 'person', created_via: null, ...Object.fromEntries(fields.map((field) => [field.name, empty && field.required !== true && field.default === undefined ? null : Array.isArray(field.options) ? (field.options as unknown[])[0] : ({ decimal: '7.00', date: '2026-12-25', int: 7, time: '2026-12-25T07:00:00Z', bool: true }[field.type] ?? 'x')])) })
    const facts: Json = { '$actor.id': ID, '$actor.owner': false, '$actor.via': [], '$request.kind': 'person', '$request.token': 'session', '$request.scopes': [], '$request.amr': ['pwd'], '$request.auth_age': 60, '$request.anonymous': false, '$request.handler': '', '$request.approval_request': null, '$request.writers': [ID] }
    /** What a patch writes, and what the step makes of the record: each value is another before than after. */
    const sends: Readonly<Record<string, Json>> = { patch: { new: { amount: '600.00', customer: 'other' } } }
    const EDGES = [{ field: 'status', eq: 'new' }, { field: 'status', eq: 'approved' }, { field: 'status', ne: 'new' }, { field: 'status', in: ['approved', 'cancelled'] }, { field: 'amount', gt: 500 }, { field: 'amount', lte: 100 }, { field: 'customer', eq: 'x' }, { field: 'customer', eq: 'other' }]
    /** Asks a table, and says of who asks and of the record what it reads and nothing else. */
    const ask = async (table: unknown, action: string, empty: boolean): Promise<PermissionAnswer | undefined> => {
      const [said, kept] = [new Set(['$actor.id']), new Set<string>()]
      for (let round = 0; round < 4; round++) {
        const { status, body } = await call('POST', `/decisions/${decision}/evaluate`, { table, action, ...sends[action], record: Object.fromEntries([...kept].map((name) => [name, record(empty)[name] ?? null])), facts: Object.fromEntries([...said].map((name) => [name, facts[name]])) })
        if (status === 200) return body as unknown as PermissionAnswer
        if (body['code'] === 'undetermined') return undefined
        const missing = ((body['errors'] as { code: string; field: string }[] | undefined) ?? expect.fail(JSON.stringify(body))).filter(({ code }) => code === 'required').map(({ field }) => field)
        expect(missing, JSON.stringify(body)).not.toEqual([])
        for (const field of missing) (field.startsWith('/facts/') ? said : kept).add(field.replace(/^\/(facts|record)\//, ''))
      }
      return expect.fail('the service asks for what it was told')
    }
    /** A condition held against one of the two records of a change alone: each bare name says which. */
    const on = (node: unknown, slot: string): unknown => (Array.isArray(node) ? node.map((one) => on(one, slot)) : typeof node !== 'object' || node === null ? node : Object.fromEntries(Object.entries(node).map(([name, value]) => [name, name === 'field' && !String(value).startsWith('$') ? slot + String(value) : ['all', 'any', 'not'].includes(name) ? on(value, slot) : value])))
    type Is = 'yes' | 'no' | 'unknown'
    /** What the engine makes of a condition: a line of it alone that allows does so where it is so, and one that refuses does so too where it cannot be told. */
    const truth = async (nodes: readonly unknown[], action: string, empty: boolean): Promise<Is> => {
      const allows = await ask(tableOf(resource, [{ key: 'one', when: { all: [{ field: '$request.action', eq: action }, ...nodes] }, then: { effect: 'allow' } }]), action, empty)
      if (allows?.effect === 'allow') return 'yes'
      if (nodes.length > 1) return (await Promise.all(nodes.map((node) => truth([node], action, empty)))).includes('no') ? 'no' : 'unknown' // (one that refuses may not nest so deep)
      const refuses = await ask(tableOf(resource, [{ key: 'one', when: nodes[0], then: { effect: 'deny' } }, { key: 'all', then: { effect: 'allow' } }]), action, empty)
      return refuses?.effect === 'allow' ? 'no' : 'unknown'
    }
    const atoms = comparedIn(names, of.place).filter(({ refused }) => refused.length === 0).flatMap((name) => made(name, of))
    const seen = { yes: 0, no: 0, before: 0, after: 0, unknown: 0, hidden: 0 }
    for (let seed = 1; seed <= 60; seed++) {
      const { next, pick } = generator(seed * 7919)
      const one = (): unknown => pick([() => pick(atoms), () => pick(EDGES)])()
      const some = () => Array.from({ length: 1 + next(2) }, one)
      // (the shape is by the number of the round: the generator takes turns between even and odd, and would leave some out)
      const shapes = [() => ({ any: some() }), one, () => ({ any: [{ all: [one(), one()] }, one()] }), () => ({ not: { any: [one(), one()] } }), () => ({ any: [{ not: { any: [one(), one()] } }] })]
      const when = { all: [{ field: '$request.action', in: ['get', 'approve', 'patch'] }, ...(seed % 2 === 0 ? [one()] : []), shapes[seed % shapes.length]?.()] }
      const table = tableOf(resource, [{ key: 'one', when, then: { effect: 'allow' } }])
      const [action, empty] = [pick(['get', 'approve', 'patch', 'approve', 'patch']), next(2) === 0]
      const question = questionOf(table, 0, action, new Set()) ?? expect.fail('nothing to ask')
      const { before, after } = question.tables
      const so = soOf(question, { before: await ask(before, action, empty), ...(after === undefined ? {} : { after: await ask(after, action, empty) }) })
      for (const at of [WHOLE, '/rows/0/when/all/1', '/rows/0/when/all/2', '/rows/0/when/all/2/any/0']) {
        const nodes = at === WHOLE ? when.all.slice(1) : [literalAt(table, at)]
        if (nodes.includes(undefined)) continue
        const was = await truth(action === 'get' ? nodes : nodes.map((node) => on(node, '$old.')), action, empty)
        const will = action === 'get' ? was : await truth(nodes.map((node) => on(node, '$new.')), action, empty)
        const is = was === will ? was : was === 'yes' && will === 'no' ? 'before' : was === 'no' && will === 'yes' ? 'after' : 'unknown'
        expect(so.get(at), `${action} ${JSON.stringify(nodes)} on ${empty ? 'an empty' : 'a full'} record`).toBe(is)
        seen[is]++
      }
    }
    expect(Math.min(seen.yes, seen.no, seen.before, seen.after, seen.unknown), JSON.stringify(seen)).toBeGreaterThan(5)
  })
})

// ---- A line that is made from questions

const [BOB, CARA, DAVE] = [process.env['Z0_E2E_BOB'] ?? ID, '2a2b3c4d-0000-4000-8000-000000000000', '3a2b3c4d-0000-4000-8000-000000000000']
const askedOf = ({ resource, names, actions, catalogue, list }: Ruled): Asked => ({ resource, names, actions, steps: catalogue.ruled.steps.map(({ name }) => name).filter((name) => actions.includes(name)), operations: catalogue.operations, unknown: false, lists: list !== undefined })
const empty = (rows: readonly unknown[] = []): unknown => parseJson(JSON.stringify({ hit: 'PRIORITY', outputs: [{ name: 'effect', values: ['deny', 'allow'] }], default: { effect: 'deny' }, rows }))

/** Every answer of the five questions beside every other, as far as they are offered together. `few`: of whom and of how they come only some. */
function everyAnswer(of: Ruled, few: boolean): readonly Answers[] {
  const asked = askedOf(of)
  const [step, other] = asked.steps
  const some = (...names: readonly (string | undefined)[]) => { const all = names.filter((name) => name !== undefined && of.actions.includes(name)) as string[]; return all.length === 0 ? [] : [{ actions: all }] }
  const does: readonly Partial<Answers>[] = [...some(step), ...some(step).map((one) => ({ ...one, out: ['get', 'list'] })), ...(other === undefined ? [] : some(step, other)), ...some(step, 'patch'), ...some('get', 'list'), ...some('create'), ...some('patch', 'delete'), { anything: true }]
  const list = of.list === undefined ? undefined : { resource: of.list.resource, edge: of.list.edge, empty: [] }
  const out: Answers[] = []
  for (const effect of ['allow', 'deny', 'yes'] as const satisfies readonly Does[]) for (const what of does) for (const who of ['some', 'all', 'maker', 'owners', 'list'] as const satisfies readonly Who[]) {
    const first: Answers = { ...BEGIN, does: effect, who, people: who === 'some' ? [BOB, ...(what.actions?.length === 2 ? [DAVE] : [])] : [], list, ...what }
    const offer = offerOf(first, asked)
    if (!offer.whos.includes(who) || offer.chosen?.length === 0 || (few && who === 'owners')) continue
    for (const which of ['all', ...(offer.own ? ['own'] : []), ...offer.states.flatMap(({ field, values }) => [[field, values.slice(0, 1)], [field, values]] as const).map(([field, values]) => [byState(field), values] as const)]) for (const alone of offer.kinds && !few ? [true, false] : [undefined]) {
      const [by, states] = typeof which === 'string' ? [which, []] : which
      const next: Answers = { ...first, which: by, states, ...(alone === undefined ? {} : { alone }) }
      for (const own of offerOf(next, asked).notOwn ? [false, true] : [false]) for (const most of offer.number === undefined || offer.number.refused.some((name) => offer.chosen?.includes(name) !== false) ? [''] : ['', '7']) {
        for (const yes of effect === 'yes' ? [{}, { votes: '2', writer: true }, { ai: true, ...(list === undefined ? {} : { ofList: true, voters: list }) }] : [{}]) out.push({ ...next, own, most, ...yes })
      }
    }
  }
  return out
}
const inTurn = async <T, R>(all: readonly T[], at: number, run: (one: T) => Promise<R>): Promise<readonly R[]> => {
  const out: R[] = []
  let next = 0
  await Promise.all(Array.from({ length: at }, async () => { for (let i = next++; i < all.length; i = next++) out.push(await run(all[i] as T)) }))
  return out
}

describe.skipIf(url === '')('a line that is made from the answers of five questions', async () => {
  const rules = url === '' ? [] : (await rulesOf()).filter(({ names }) => names.some(({ from }) => from === 'record'))
  it.each(rules.map((one) => [one.resource, one] as const))('is saved for %s whatever is answered, and never as one that opens nothing', { timeout: 120_000 }, async (_, of) => {
    const all = everyAnswer(of, of.resource !== tried)
    expect(all.length).toBeGreaterThan(20)
    const groups = Array.from({ length: Math.ceil(all.length / 25) }, (__, i) => all.slice(i * 25, i * 25 + 25))
    const faults = await inTurn(groups, 6, async (some) => {
      const tables = some.map((answers) => linesOf(answers, askedOf(of), empty(), 2).table)
      const { status, body } = await call('POST', '/batch', { dry_run: true, operations: tables.map((table) => ({ resource: 'decision_versions', op: 'create', body: { decision_id: of.decision, table } })) })
      if (status !== 200) return [JSON.stringify(body)]
      return (body['results'] as { record: { warnings?: { code: string }[] } }[]).flatMap(({ record }, i) => (record.warnings?.some(({ code }) => code === 'row_idle') === true ? [`${JSON.stringify(some[i])} opens nothing: ${JSON.stringify(tables[i])}`] : []))
    })
    expect(faults.flat().slice(0, 3)).toEqual([])
  })

  // (the rules of the application, and those of z0 itself: each with its own way of asking for the yes of others)
  it('leaves every line of a rule that is in force as it is, and the rule with it is saved', { timeout: 120_000 }, async () => {
    for (const of of rules) {
      const { active_version_id: id } = await got(`/decisions/${of.decision}`)
      if (typeof id !== 'string') continue
      const before = parseJson(JSON.stringify((await got(`/decision_versions/${id}`))['table'])) as Json
      const { table } = linesOf({ ...BEGIN, who: 'some', people: [BOB], actions: of.actions.slice(0, 1), votes: '2', does: 'yes' }, askedOf(of), linesOf({ ...BEGIN, who: 'some', people: [BOB], actions: of.actions.slice(0, 1) }, askedOf(of), before).table) as { table: Json }
      const first = (name: string) => (Array.isArray(before[name]) ? (table[name] as unknown[]).slice(0, (before[name] as unknown[]).length) : [])
      expect([first('rows'), first('inputs')]).toEqual([before['rows'], before['inputs'] ?? []])
      if (isUnsaid((table['rows'] as Json[]).at(-1)?.['when'])) continue // (nothing of it waits for a yes)
      const { status, body } = await dryRun(of.decision, table)
      expect(status, `${of.resource}: ${JSON.stringify(body)}`).toBe(200)
    }
  })
})

/** What a person who reads the answers expects of a request: whether the line that they make speaks of it. */
interface Asks {
  readonly who: { readonly id: string; readonly owner: boolean; readonly kind: 'person' | 'agent' | 'service'; readonly via: readonly string[] }
  readonly action: string
  readonly record: { readonly created_by: string; readonly status: string; readonly amount: number }
  readonly writers: readonly string[]
}
function speaksOf(answers: Answers, offer: Offer, steps: readonly string[], members: readonly string[], { who, action, record, writers }: Asks): boolean {
  const isAllow = answers.does === 'allow'
  const isMaker = action === 'create' || record.created_by === who.id
  const wrote = writers.includes(who.id) || who.via.some((id) => writers.includes(id))
  const isStep = steps.includes(action)
  const mine = isStep && !isAllow ? wrote : isMaker
  const isThem = { some: answers.people.includes(who.id), all: true, maker: mine, owners: who.owner, list: members.includes(who.id) }[answers.who ?? 'all']
  const comes = !isAllow || (offer.alone ? who.kind === 'person' : answers.who === 'some' || answers.who === 'owners' || who.kind !== 'service')
  const isOne = answers.which === 'own' ? mine : !answers.which.startsWith('state:') || answers.states.includes(action === 'create' ? 'new' : record.status)
  const isApart = !isAllow || !isStep || answers.who === 'maker' || answers.which === 'own' || answers.own || !wrote
  const fits = answers.most === '' || (isAllow ? record.amount <= Number(answers.most) : record.amount > Number(answers.most))
  return isThem && comes && (offer.chosen === undefined || offer.chosen.includes(action)) && isOne && isApart && fits
}

describe.skipIf(url === '' || tried === undefined)('the judge', () => {
  it('lets in exactly whom the answers name, holds back exactly whom they name, and says that a yes would help', { timeout: 120_000 }, async () => {
    const of = (await rulesOf()).find(({ resource }) => resource === tried) ?? expect.fail('no such resource')
    const asked = askedOf(of)
    const PEOPLE = [BOB, CARA].flatMap((id): Asks['who'][] => [{ id, owner: false, kind: 'person', via: [] }, { id, owner: false, kind: 'agent', via: ['an-ai'] }])
    const whos: readonly Asks['who'][] = [...PEOPLE, { id: 'lan', owner: true, kind: 'person', via: [] }, { id: 'lan', owner: true, kind: 'agent', via: ['an-ai'] }, { id: 'robot', owner: false, kind: 'service', via: [] }]
    const seen = { spoken: 0, not: 0 }
    const ask = async (table: unknown, { who, action, record, writers }: Asks): Promise<PermissionAnswer> => {
      const facts: Json = { '$actor.id': who.id, '$actor.owner': who.owner, '$actor.via': who.via, '$actor.present': true, '$request.kind': who.kind, '$request.approval_request': null, '$request.writers': writers }
      const text = JSON.stringify(table)
      const said = new Set(['$actor.id', ...Object.keys(facts).filter((name) => text.includes(`"${name}"`) && name !== '$actor.present')])
      const isNew = action === 'create'
      const sends = isNew ? { new: { customer: 'x', amount: String(record.amount), issued: '2026-12-01' } } : action === 'patch' ? { new: { customer: 'other' } } : {}
      const kept: Json = { ...record, amount: String(record.amount), customer: 'x', issued: '2026-12-01' }
      for (let round = 0; round < 4; round++) {
        const { status, body } = await call('POST', `/decisions/${of.decision}/evaluate`, { table, action, ...sends, ...(isNew ? {} : { record: kept }), facts: Object.fromEntries([...said].map((name) => [name, facts[name]])) })
        if (status === 200) return body as unknown as PermissionAnswer
        const errors = (body['errors'] as { code: string; field: string }[] | undefined) ?? expect.fail(JSON.stringify([body, table]))
        for (const { code, field } of errors) {
          const name = field.replace('/facts/', '')
          if (code === 'required') said.add(name)
          else said.delete(name)
        }
      }
      return expect.fail(`the service asks for what it was told: ${[...said].join(', ')} ${action} ${JSON.stringify(table)}`)
    }
    const all = { key: 'all', then: { effect: 'allow' } }
    const { next, pick } = generator(20261)
    const cases = everyAnswer(of, false).flatMap((answers) => {
      const isAllow = answers.does === 'allow'
      const { table } = linesOf(answers, asked, empty(isAllow ? [] : [all]), 2)
      const offer = offerOf(answers, asked)
      return Array.from({ length: isAllow ? 5 : 3 }, () => {
        const action = pick([...(offer.chosen ?? []), ...(offer.chosen ?? []), ...asked.steps, 'get', 'patch', 'create'].filter((name) => name !== 'list'))
        const created_by = pick([BOB, CARA])
        const is: Asks = { who: pick([...whos, ...whos.slice(0, 3), ...whos.slice(0, 1)]), action, record: { created_by, status: pick(['new', 'approved']), amount: pick([7, 7.01, 1]) }, writers: pick([[created_by], [created_by, 'an-ai'], [CARA], [BOB, CARA]]) }
        return { answers, offer, table, is }
      })
    })
    expect(next(2)).toBeLessThan(2)
    await inTurn(cases, 8, async ({ answers, offer, table, is }) => {
      const answer = await ask(table, is)
      const isSpokenOf = speaksOf(answers, offer, asked.steps, [BOB], is)
      const why = `${JSON.stringify(answers)}\n${JSON.stringify(is)}\n${JSON.stringify(table)}`
      expect(answer.effect, why).toBe((answers.does === 'allow') === isSpokenOf ? 'allow' : 'deny')
      // (a list of whose yes counts is told to nobody, so neither is that a yes would do)
      if (answers.does === 'yes' && isSpokenOf) expect(answer.approvable === true, why).toBe(!answers.ofList)
      seen[isSpokenOf ? 'spoken' : 'not']++
    })
    expect(Math.min(seen.spoken, seen.not), JSON.stringify(seen)).toBeGreaterThan(300)
  })
})
