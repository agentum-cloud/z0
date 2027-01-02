// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the page offers for a line of a rule is saved: each comparison of each name, each list of fields, and lines on which a person did one thing after another. It is
// asked of a real service, for every resource of an application, by a dry run of the save (TestWhatIsOfferedForALineIsSaved of contrib/ui, examples/orders and
// examples/erp start one, name it in Z0_E2E_URL and run this with vitest). Where Z0_E2E_TRIED names a resource, what "Is it so?" says of a condition is held against what the
// engine answers for a line of that condition alone.
import { describe, expect, it } from 'vitest'
import { type Json, generator } from '../src/__fixtures__/grammar'
import { type Catalogue, type Readable, catalogueOf, fieldsOf, manyOf, readablesOf } from '../src/logic/catalogue'
import { type Name, comparedIn, nameTurned, namesIn, namesRead, wayTurned, openedOf, waysOf } from '../src/logic/condition'
import { WHOLE, questionOf, soOf } from '../src/logic/is-it-so'
import { addCondition, copyCondition, copyLine, isUnsaid, literalAt, mayNest, partsOfLine, piecesIn, putAt, regroupAt, sameTable, takeAt, waitsIn, withActions, withEffect, withFields, withoutBlanks, wrapAt } from '../src/logic/rule-edit'
import { type Piece, leftOutBy, namedBy, piecesOf, withDoes, withHow, withMay, withSubject } from '../src/logic/cells'
import { spaced } from '../src/logic/fields'
import { type Asked, type Fresh, type Listed, type Offer, ONE_YES, SIGHT, type Yes, countOf, freshened, idsOf, offersOf, openLine, parted, sameFor, sightBeside, throughYes, waitingFor, withNone, withOffer } from '../src/logic/questions'
import { undoneIn } from '../src/logic/rule-also'
import { type Place, type Terms, placeIn, rowsIn } from '../src/logic/words'
import { type PermissionAnswer, parseJson } from '../src/sdk'
import { ID, made, withFormulas } from './offer'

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
      const terms: Terms = { one: spaced(resource), oneOf: spaced, fieldsOf: (name) => (name === resource ? fields : []), many: (name) => manyOf(all, name), listOf: (name) => all.resources.get(name)?.path, at: (path) => [...all.resources].find(([, one]) => one.path === path)?.[0], acts: (name) => all.resources.get(name)?.actor === true }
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
      return [...made(name, of), ...withFormulas(name, of)].map((node) => {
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
      table = withoutBlanks(copyLine(table, 0).table, 0)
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

// ---- A line that is made in its cells

const [BOB, CARA, DAVE] = [process.env['Z0_E2E_BOB'] ?? ID, '2a2b3c4d-0000-4000-8000-000000000000', '3a2b3c4d-0000-4000-8000-000000000000']
const askedOf = ({ names, actions, catalogue }: Ruled): Asked => ({ names, actions, steps: catalogue.ruled.steps.map(({ name }) => name).filter((name) => actions.includes(name)), operations: catalogue.operations, unknown: false })
/** The account of a flow: its run acts through whoever began it, who may have written the record. */
const FLOW = 'robot'
const empty = (rows: readonly unknown[] = []): unknown => parseJson(JSON.stringify({ hit: 'PRIORITY', outputs: [{ name: 'effect', values: ['deny', 'allow'] }], default: { effect: 'deny' }, rows }))

/** What a hand chooses for a new line, in words that know nothing of the table that comes of it: the judge is held against these. */
interface Chosen {
  readonly who: 'some' | 'flow' | 'all' | 'owners' | 'list'
  readonly people: readonly string[]
  readonly does: 'allow' | 'deny' | 'yes'
  /** Undefined for anything. */
  readonly actions: readonly string[] | undefined
  /** How they come, where somebody presses it. */
  readonly how?: 'alone' | 'also' | undefined
  /** Their own alone; or that it is not their own, which a step brings, is taken away. */
  readonly own?: 'own' | 'any' | undefined
  readonly state?: { readonly field: string; readonly values: readonly string[] } | undefined
  /** On one side of 7, and whether one that has none is turned over from what it is at first. */
  readonly number?: { readonly field: string; readonly turned: boolean } | undefined
  readonly yes?: Yes | undefined
  /** Whoever it is for is chosen last. */
  readonly last?: true
}
interface Line {
  readonly of: Ruled
  readonly is: Chosen
  /** The table with it, and the lines beside it. */
  readonly table: unknown
}
const bare = (field: string) => field.replace(/^\$(?:old|new)\./, '')
const offerIn = (of: Ruled, table: unknown, i: number, is: Chosen, which: (offer: Offer) => boolean): Offer | undefined => offersOf(table, i, askedOf(of), is.who === 'flow').find((one) => which(one) && one.refused.length === 0 && one.isGiven !== true)

/** Presses what is chosen, in the cells of a new line; undefined where the line does not offer some of it. */
function pressed(of: Ruled, is: Chosen, before: unknown, fields?: readonly string[]): unknown {
  const asked = askedOf(of)
  const i = rowsIn(before).length
  const list: Listed | undefined = of.list === undefined ? undefined : { resource: of.list.resource, edge: of.list.edge, empty: [] }
  let [table, fresh]: [unknown, Fresh] = [openLine(before, fields).table, {}]
  const press = (next: unknown, isHow = false) => { ({ table, fresh } = freshened(next, i, isHow ? { ...fresh, how: true } : fresh, asked, namedBy(piecesOf(next, i)).includes(FLOW))) }
  const subject = () => { press(withSubject(table, i, is.who === 'all' || is.who === 'owners' ? is.who : is.who === 'list' ? { count: countOf(list ?? { resource: '', edge: '', empty: [] }) } : { ids: is.people, isFlow: is.who === 'flow' })) }
  const steps = [subject, () => { press(withDoes(table, i, is.actions)) }, () => { press(is.does === 'yes' ? waitingFor(table, i, is.yes ?? ONE_YES, asked) : withMay(table, i, is.does, [])) }]
  for (const step of is.last === true ? steps.toReversed() : steps) step()
  if (is.how !== undefined) press(withHow(table, i, is.how === 'alone'), true)
  if (is.own !== undefined) for (const one of piecesOf(table, i).filter((piece) => piece.is === 'not-own')) table = takeAt(table, one.at)
  if (is.own === 'own') {
    const own = offerIn(of, table, i, is, (one) => one.is === 'own')
    if (own === undefined) return undefined
    table = withOffer(table, i, own.node).table
  }
  if (is.state !== undefined) {
    const { field, values } = is.state
    const state = offerIn(of, table, i, is, (one) => one.is === 'state' && bare(one.name.field) === field)
    if (state === undefined) return undefined
    table = withOffer(table, i, { ...(state.node as object), in: values }).table
  }
  if (is.number !== undefined) {
    const { field, turned } = is.number
    const number = offerIn(of, table, i, is, (one) => one.is === 'number' && bare(one.name.field) === field)
    if (number === undefined) return undefined
    const put = withOffer(table, i, parseJson(JSON.stringify(number.node).replace('{}', '7')))
    const card = piecesOf(put.table, i).find(({ at }) => at === put.at) as Piece
    table = turned ? withNone(put.table, i, card, 'field' in (card.node as object)) : put.table
    if (!mayNest(put.table, table, i)) return undefined
  }
  return table
}

const inTurn = async <T, R>(all: readonly T[], at: number, run: (one: T) => Promise<R>): Promise<readonly R[]> => {
  const out: R[] = []
  let next = 0
  await Promise.all(Array.from({ length: at }, async () => { for (let i = next++; i < all.length; i = next++) out.push(await run(all[i] as T)) }))
  return out
}
/** Every choice of a cell beside every choice of the others, as far as a line offers them together. `few`: of whom and of how they come only some. */
function everyLine(of: Ruled, few: boolean, before: (is: Chosen) => unknown = () => empty(), fields?: readonly string[]): readonly Line[] {
  const { steps, operations } = askedOf(of)
  const [step, other] = steps
  const numbers = of.names.filter(({ field, from, kind, cmps }) => from === 'record' && field !== 'version' && ['int', 'decimal'].includes(kind) && cmps.includes('lte'))
  const number = (few ? numbers.find((one) => one.empty) : undefined) ?? numbers[0]
  const gives = steps.find((name) => numbers.some(({ field }) => isTaken(of, name, field)))
  const states = [...new Set([...operations.values()].flatMap(({ sets }) => (sets === undefined ? [] : [sets])))].flatMap((field) => { const among = of.names.find((one) => one.field === field)?.among; return among === undefined ? [] : [{ field, values: among.slice(0, 1) }, { field, values: among.slice(0, 2) }] })
  const some = (...names: readonly (string | undefined)[]) => { const all = [...new Set(names)].filter((name) => name !== undefined && of.actions.includes(name)) as string[]; return all.length === 0 ? [] : [all] }
  const whats: readonly (readonly string[] | undefined)[] = [...some(step), ...(other === undefined ? [] : some(step, other)), ...(gives === undefined ? [] : [...some(gives), ...some(gives, 'get')]), ...some(step, 'patch'), ...some(step, 'get'), ...some('get', 'list'), ...some('create'), ...some('patch', 'delete'), undefined]
  const voters = of.list === undefined ? {} : { voters: idsOf({ resource: of.list.resource, edge: of.list.edge, empty: [] }) }
  const out: Line[] = []
  let turn = 0
  for (const does of ['allow', 'deny', 'yes'] as const) for (const actions of whats) for (const who of ['some', 'flow', 'all', 'owners', 'list'] as const) {
    // (the pages ask for a yes to a step and to a delete, and a flow asks for none)
    if ((who === 'list' && of.list === undefined) || (few && who === 'owners') || (does === 'yes' && (who === 'flow' || actions?.every((name) => steps.includes(name)) !== true))) continue
    const people = who === 'flow' ? [FLOW] : who === 'some' ? [BOB, ...(actions?.length === 2 ? [DAVE] : [])] : []
    for (const state of [undefined, ...states]) for (const own of [undefined, 'own', 'any'] as const) for (const limit of number === undefined ? [undefined] : [undefined, { field: number.field, turned: false }, ...(number.empty ? [{ field: number.field, turned: true }] : [])]) {
      for (const how of does === 'allow' && who !== 'flow' && !few ? ([undefined, 'alone', 'also'] as const) : [undefined]) for (const yes of does === 'yes' ? [ONE_YES, { n: 2, writer: true, ai: false }, { n: 1, writer: false, ai: true, ...voters }] : [undefined]) {
        // (by turns whom it is for is chosen first and last, and the rarer choices stand beside each other in some of the lines alone)
        turn++
        if (Number(state !== undefined) + Number(own !== undefined) + Number(how !== undefined) > 1 && turn % 5 !== 0) continue
        const is: Chosen = { who, people, does, actions, how, own, state, number: limit, yes, ...(turn % 2 === 0 ? { last: true } : {}) }
        const table = pressed(of, is, before(is), fields)
        if (table !== undefined) out.push({ of, is, table })
      }
    }
  }
  return out
}
const isTaken = (of: Ruled, action: string, field: string | undefined): boolean => field !== undefined && [...of.catalogue.operations.values()].some((one) => one.name === action && one.takes.includes(field))

/** Beside the one that is tried: one whose step is given a number, and one whose number may be empty. */
const TRIED_TOO: readonly string[] = ['deed', 'estate']

describe.skipIf(url === '')('a line that is made in its cells', async () => {
  const rules = url === '' ? [] : (await rulesOf()).filter(({ names }) => names.some(({ from }) => from === 'record'))
  it.each(rules.map((one) => [one.resource, one] as const))('is saved for %s whatever is chosen, and never as one that opens nothing', { timeout: 120_000 }, async (_, of) => {
    const all = everyLine(of, of.resource !== tried)
    expect(all.length).toBeGreaterThan(20)
    for (const { table, is } of all) expect(isUnsaid(literalAt(table, '/rows/0/when')), JSON.stringify(is)).toBe(false)
    // (beside a line that shows some of the fields alone, too: the new ones then list the same)
    const fields = of.catalogue.ruled.fields.slice(0, 2)
    const lists = { ...(empty([{ key: 'some', when: { field: '$request.action', in: of.actions.filter((name) => SIGHT.includes(name)) }, then: { effect: 'allow', fields } }]) as Json), outputs: [{ name: 'effect', values: ['deny', 'allow'] }, { name: 'fields', type: 'list' }] }
    const both = [...all, ...everyLine(of, of.resource !== tried, () => lists, fields).filter(({ is }) => is.does === 'allow')].map(({ table }) => table)
    // (and the line that one press makes beside one that waits, which lists the same fields and may take what has no number)
    both.push(...all.filter(({ is }) => is.does === 'yes').map(({ table, is }) => throughYes(table, 0, is.actions ?? [], askedOf(of), fields).table))
    const groups = Array.from({ length: Math.ceil(both.length / 25) }, (__, i) => both.slice(i * 25, i * 25 + 25))
    const faults = await inTurn(groups, 6, async (tables) => {
      const { status, body } = await call('POST', '/batch', { dry_run: true, operations: tables.map((table) => ({ resource: 'decision_versions', op: 'create', body: { decision_id: of.decision, table } })) })
      if (status !== 200) return [`${JSON.stringify(body)} ${JSON.stringify(tables[(body['errors'] as { index?: number }[] | undefined)?.[0]?.index ?? 0])}`]
      return (body['results'] as { record: { warnings?: { code: string }[] } }[]).flatMap(({ record }, i) => (record.warnings?.some(({ code }) => code === 'row_idle') === true ? [`it opens nothing: ${JSON.stringify(tables[i])}`] : []))
    })
    expect(faults.flat().slice(0, 3)).toEqual([])
  })

  // (the rules of the application, and those of z0 itself: each with its own way of asking for the yes of others)
  it('leaves every line of a rule that is in force as it is, and the rule with it is saved', { timeout: 120_000 }, async () => {
    for (const of of rules) {
      const { active_version_id: id } = await got(`/decisions/${of.decision}`)
      if (typeof id !== 'string') continue
      const before = parseJson(JSON.stringify((await got(`/decision_versions/${id}`))['table'])) as Json
      const some: Chosen = { who: 'some', people: [BOB], does: 'allow', actions: of.actions.slice(0, 1) }
      const table = pressed(of, { ...some, does: 'yes', yes: { ...ONE_YES, n: 2 } }, pressed(of, some, before)) as Json
      const first = (name: string) => (Array.isArray(before[name]) ? (table[name] as unknown[]).slice(0, (before[name] as unknown[]).length) : [])
      expect([first('rows'), first('inputs')]).toEqual([before['rows'], before['inputs'] ?? []])
      const { status, body } = await dryRun(of.decision, table)
      expect(status, `${of.resource}: ${JSON.stringify(body)}`).toBe(200)
    }
  })
})

/** A request on a record, as a person tells it. */
interface Asks {
  readonly who: { readonly id: string; readonly owner: boolean; readonly kind: 'person' | 'agent' | 'service'; readonly via: readonly string[] }
  readonly action: string
  /** The states by their fields, and the number that the line is of, which a record may not have; `brings`: what the step is given in its place. */
  readonly record: { readonly created_by: string; readonly states: Readonly<Record<string, string>>; readonly number: number | null }
  readonly brings: number | null | undefined
  readonly writers: readonly string[]
}
/** Whether the line that was chosen speaks of a request: what somebody expects who made these choices and never saw the table. */
function speaksOf(of: Ruled, is: Chosen, members: readonly string[], { who, action, record, brings, writers }: Asks): boolean {
  const { steps, operations } = askedOf(of)
  const isAllow = is.does === 'allow'
  const all = is.actions ?? of.actions
  const isOfSteps = is.actions?.every((name) => steps.includes(name)) === true
  const hasStep = all.some((name) => steps.includes(name))
  const isMaker = action === 'create' || record.created_by === who.id
  const wrote = writers.includes(who.id) || who.via.some((id) => writers.includes(id))
  const writersName = of.names.find(({ field }) => field === '$request.writers')
  const isThem = { flow: who.id === FLOW, some: is.people.includes(who.id), all: true, owners: who.owner, list: members.includes(who.id) }[is.who]
  // nobody opens a step to an AI who did not press for it, and everybody is people and an AI of theirs
  const comes = !isAllow || is.who === 'flow' || (is.how === 'alone' || (is.how === undefined && hasStep) ? who.kind === 'person' : is.how === 'also' || is.who === 'all' ? who.kind !== 'service' : true)
  // (who wrote it is known of a change alone; a refusal of a step is of all who wrote it, through an agent too)
  const isOwn = is.own !== 'own' || (isOfSteps && !isAllow && writersName !== undefined ? wrote : isMaker)
  const isApart = is.own !== undefined || !isAllow || is.who === 'flow' || !hasStep || (writersName !== undefined ? all.some((name) => ['get', 'list', 'create'].includes(name)) || !wrote : !isMaker)
  const op = [...operations.values()].find(({ name }) => name === action)
  const inState = (value: string | undefined) => is.state?.values.includes(value ?? '') === true
  const before = is.state === undefined || inState(record.states[is.state.field])
  const after = is.state === undefined || inState(op?.sets === is.state.field ? op.to : record.states[is.state.field])
  // a step is judged on the state before it; any other on both, where a line that allows has to fit both and one that refuses one of them
  const isState = isOfSteps ? before : isAllow ? before && after : before || after
  const number = isOfSteps && brings !== undefined ? brings : record.number
  const isNone = is.number?.turned === true ? isAllow : !isAllow
  const fits = is.number === undefined || (number === null ? isNone : isAllow ? number <= 7 : number > 7)
  return all.includes(action) && isThem && comes && isOwn && isApart && isState && fits
}

describe.skipIf(url === '')('the judge', async () => {
  const rules = url === '' ? [] : (await rulesOf()).filter(({ names }) => names.some(({ from }) => from === 'record'))
  const all = rules.filter(({ resource }) => tried !== undefined && (resource === tried || TRIED_TOO.includes(resource)))
  const PEOPLE = [BOB, CARA].flatMap((id): Asks['who'][] => [{ id, owner: false, kind: 'person', via: [] }, { id, owner: false, kind: 'agent', via: ['an-ai'] }])
  const whos: readonly Asks['who'][] = [...PEOPLE, { id: 'lan', owner: true, kind: 'person', via: [] }, { id: 'lan', owner: true, kind: 'agent', via: ['an-ai'] }, { id: FLOW, owner: false, kind: 'service', via: [] }, { id: FLOW, owner: false, kind: 'service', via: [BOB] }]
  const ALL = { key: 'all', then: { effect: 'allow' } }

  /** Asks the service what a table says of a request on a record that is made up, and says of who asks what it reads and nothing else. `yes`: a request is cited, and enough have said yes. */
  const ask = async (of: Ruled, table: unknown, { who, action, record, brings, writers }: Asks, number: string | undefined, yes = false): Promise<PermissionAnswer> => {
    const facts: Json = { '$actor.id': who.id, '$actor.owner': who.owner, '$actor.via': who.via, '$actor.present': true, '$request.kind': who.kind, '$request.approval_request': yes ? ID : null, '$request.writers': writers, '$request.token': 'session', '$request.scopes': [], '$request.amr': ['pwd'], '$request.auth_age': 60, '$request.anonymous': false, '$request.handler': '' }
    const counted = yes ? { ...(table as Json), inputs: ((table as Json)['inputs'] as Json[]).map((input) => (JSON.stringify(input).includes('"approval"') ? { name: input['name'], value: 9 } : input)) } : table
    const text = JSON.stringify(counted)
    const said = new Set(['$actor.id', ...Object.keys(facts).filter((name) => text.includes(`"${name}"`) && name !== '$actor.present')])
    const fields = fieldsOf(of.catalogue)
    const whole: Json = Object.fromEntries(fields.filter(({ writeOnly, type, required }) => writeOnly !== true && required === true && type !== 'file').map((field) => [field.name, Array.isArray(field.options) && field.type !== 'ref' ? (field.options as unknown[])[0] : ({ decimal: '7.00', int: 7, date: '2026-12-25', bool: true, ref: ID }[field.type] ?? 'x')]))
    const kept: Json = { ...whole, ...record.states, created_by: record.created_by, ...(number === undefined ? {} : { [number]: record.number === null ? null : String(record.number) }) }
    const isNew = action === 'create'
    const step = [...of.catalogue.operations.values()].find((one) => one.name === action)
    const first = fields.find(({ type, strict }) => type === 'string' && strict !== true)?.name ?? ''
    const sends = isNew ? { new: Object.fromEntries(Object.entries(kept).filter(([name, value]) => name !== 'created_by' && value !== null && fields.some((field) => field.name === name && field.strict !== true))) } : action === 'patch' ? { new: { [first]: 'other' } } : (step?.takes.length ?? 0) > 0 ? { new: number !== undefined && brings !== undefined && brings !== null ? { [number]: String(brings) } : {} } : {}
    const recordNow = { ...kept }
    for (let round = 0; round < 6; round++) {
      const { status, body } = await call('POST', `/decisions/${of.decision}/evaluate`, { table: counted, action, ...sends, ...(isNew ? {} : { record: recordNow }), facts: Object.fromEntries([...said].map((name) => [name, facts[name]])) })
      if (status === 200) return body as unknown as PermissionAnswer
      // (and what reads a list that the owner may not see whole is told to nobody)
      if (body['code'] === 'undetermined' || JSON.stringify(body).includes('"list_not_shown"')) return { effect: 'deny', row: 'undetermined' } as unknown as PermissionAnswer
      const errors = (body['errors'] as { code: string; field: string }[] | undefined) ?? expect.fail(JSON.stringify([body, counted, recordNow]))
      for (const { code, field } of errors) {
        const name = field.replace('/facts/', '')
        if (field.startsWith('/record/')) recordNow[field.replace('/record/', '')] = null
        else if (code === 'required') said.add(name)
        else said.delete(name)
      }
    }
    return expect.fail(`the service asks for what it was told: ${[...said].join(', ')} ${action} ${JSON.stringify(counted)}`)
  }
  const { pick } = generator(20261)
  /** A request that a line may speak of, or not: on either side of the number that was typed, on one that has none, by anybody, in any state. */
  const request = (of: Ruled, is: Chosen): Asks => {
    const { steps, operations } = askedOf(of)
    const mine = is.actions ?? steps
    const action = pick([...mine, ...mine, ...steps, 'get', 'patch', 'create'].filter((name) => name !== 'list' && of.actions.includes(name)))
    const created_by = pick([BOB, CARA])
    const field = is.number?.field
    const isNone = of.names.find((one) => one.field === field)?.empty === true
    const some = () => pick([7, 7.01, 1, ...(isNone ? [null, null] : [])])
    // (a new record begins in the first state, and has no number that a step alone gives)
    const strict = field !== undefined && fieldsOf(of.catalogue).find(({ name }) => name === field)?.strict === true
    const number = action === 'create' && strict ? null : some()
    const brings = steps.includes(action) && isTaken(of, action, field) ? some() : undefined
    const fields = [...new Set([...operations.values()].flatMap(({ sets }) => (sets === undefined ? [] : [sets])))]
    return { who: pick([...whos, ...whos.slice(0, 3), ...whos.slice(0, 1)]), action, record: { created_by, number, states: Object.fromEntries(fields.flatMap((name) => { const among = of.names.find((one) => one.field === name)?.among; return among === undefined ? [] : [[name, action === 'create' ? (among[0] ?? '') : pick([...among.slice(0, 2), ...(is.state?.values ?? []), among[0] ?? ''])]] })) }, brings: brings === null ? number : brings, writers: pick([[created_by], [created_by, 'an-ai'], [CARA, created_by], [BOB, CARA]]) }
  }

  it.each(all.map((of) => [of.resource, of] as const))('lets in exactly whom the choices about %s name, holds back exactly whom they name, and says that a yes would help', { timeout: 120_000 }, async (_, of) => {
    const seen = { spoken: 0, not: 0 }
    const isFew = of.resource !== tried
    const cases = everyLine(of, isFew, ({ does }) => empty(does === 'allow' ? [] : [ALL])).flatMap((line) => Array.from({ length: line.is.does === 'allow' && !isFew ? 4 : 2 }, () => ({ ...line, asks: request(of, line.is) })))
    await inTurn(cases, 8, async ({ is, table, asks }) => {
      const answer = await ask(of, table, asks, is.number?.field)
      const isSpokenOf = speaksOf(of, is, [BOB], asks)
      const why = `${JSON.stringify(is)}\n${JSON.stringify(asks)}\n${JSON.stringify(table)}`
      expect(answer.effect, why).toBe((is.does === 'allow') === isSpokenOf ? 'allow' : 'deny')
      // (a list of whose yes counts is told to nobody, so neither is that a yes would do)
      if (is.does === 'yes' && isSpokenOf && !isFew) expect(answer.approvable === true, why).toBe(is.yes?.voters === undefined)
      seen[isSpokenOf ? 'spoken' : 'not']++
    })
    expect(Math.min(seen.spoken, seen.not), JSON.stringify(seen)).toBeGreaterThan(150)
  })

  it.each(all.map((of) => [of.resource, of] as const))('lets the same people about %s do it with a yes and not without, by the line that one press makes', { timeout: 120_000 }, async (_, of) => {
    const seen = { passes: 0, held: 0 }
    const cases = everyLine(of, of.resource !== tried).filter(({ is }) => is.does === 'yes').flatMap((line) => {
      const undone = undoneIn(line.table, 0)
      const through = throughYes(line.table, 0, undone?.names ?? line.is.actions ?? [], askedOf(of), undefined).table
      expect(undoneIn(through, 0), 'it is not said to be missing any more').toBeUndefined()
      return Array.from({ length: 4 }, () => ({ ...line, table: through, asks: request(of, line.is) }))
    })
    await inTurn(cases, 8, async ({ is, table, asks }) => {
      const why = `${JSON.stringify(is)}\n${JSON.stringify(asks)}\n${JSON.stringify(table)}`
      const [step = ''] = is.actions ?? []
      const now = { ...asks, action: step, brings: isTaken(of, step, is.number?.field) ? (asks.brings ?? asks.record.number) : undefined }
      const wrote = now.writers.includes(now.who.id) || now.who.via.some((id) => now.writers.includes(id))
      const hasWriters = of.names.some(({ field }) => field === '$request.writers')
      const may = speaksOf(of, is, [BOB], now) && now.who.kind === 'person' && (is.own === 'own' || !(hasWriters ? wrote : now.record.created_by === now.who.id))
      expect((await ask(of, table, now, is.number?.field)).effect, `${why} with no yes`).toBe('deny')
      expect((await ask(of, table, now, is.number?.field, true)).effect, `${why} with a yes`).toBe(may ? 'allow' : 'deny')
      seen[may ? 'passes' : 'held']++
    })
    expect(Math.min(seen.passes, seen.held), JSON.stringify(seen)).toBeGreaterThan(10)
  })

  it.each(all.map((of) => [of.resource, of] as const))('opens no line about %s to an AI by a change of whom it is for, or of whether they may, that nobody pressed for', { timeout: 120_000 }, async (_, of) => {
    const seen = { allowed: 0, same: 0, not: 0 }
    const isPerson = ({ who }: Asks) => who.kind === 'person'
    const cases = everyLine(of, of.resource !== tried).filter(({ is }) => is.who !== 'flow' && is.does !== 'yes').flatMap(({ is, table }) => {
      // (none of them is new by now: nothing is brought to a saved line but by the change itself)
      const there = withSubject(table, 0, { ids: [FLOW], isFlow: true })
      const changes: readonly (readonly [string, unknown, (was: boolean, asks: Asks) => boolean])[] = is.does === 'deny'
        // who was refused is allowed: a person alone, and where the refusal spoke of them
        ? [['allowed', withMay(table, 0, 'allow', [table]), (__, asks) => isPerson(asks) && speaksOf(of, is, [BOB], asks)]]
        : [
            ...(is.who === 'some' ? [['a flow and back', withSubject(there, 0, { ids: is.people }, false, (id) => id === FLOW), (was: boolean, asks: Asks) => was && isPerson(asks)] as const] : []),
            ['refused and back', withMay(withMay(table, 0, 'deny', [table]), 0, 'allow', [withMay(table, 0, 'deny', [table]), table]), (was) => was],
          ]
      return changes.flatMap(([how, after, may]) => Array.from({ length: 3 }, () => ({ is, table, how, after, may, asks: request(of, is) })))
    })
    await inTurn(cases, 8, async ({ is, table, how, after, may, asks }) => {
      const [was, will] = [await ask(of, table, asks, is.number?.field), await ask(of, after, asks, is.number?.field)]
      const why = `${how}\n${JSON.stringify(is)}\n${JSON.stringify(asks)}\n${JSON.stringify(after)}`
      const isMore = will.effect === 'allow'
      if (isMore) expect(may(was.effect === 'allow', asks), why).toBe(true)
      // (and whoever was let in, in person, is so still)
      else if (is.does === 'allow') expect(may(was.effect === 'allow', asks), why).toBe(false)
      seen[isMore ? (was.effect === 'allow' ? 'same' : 'allowed') : 'not']++
    })
    expect(Math.min(seen.allowed, seen.same, seen.not), JSON.stringify(seen)).toBeGreaterThan(10)
  })

  it.each(all.map((of) => [of.resource, of] as const))('parts a step about %s from what opens a record, so that nobody does more, and not what they wrote', { timeout: 120_000 }, async (_, of) => {
    const seen = { kept: 0, closed: 0 }
    const cases = everyLine(of, of.resource !== tried).flatMap(({ is, table }) => {
      const offer = offersOf(table, 0, askedOf(of), is.who === 'flow').find((one) => one.is === 'not-own' && one.refused.length > 0)
      const isBoth = offer !== undefined && is.does === 'allow' && is.who !== 'flow' && is.actions?.some((name) => !offer.refused.includes(name)) === true && is.actions.some((name) => offer.refused.includes(name))
      return !isBoth ? [] : Array.from({ length: 6 }, () => ({ is, table, after: parted(table, 0, offer).table, asks: request(of, is) }))
    })
    await inTurn(cases, 8, async ({ is, table, after, asks }) => {
      const [was, will] = [await ask(of, table, asks, is.number?.field), await ask(of, after, asks, is.number?.field)]
      const wrote = asks.writers.includes(asks.who.id) || asks.who.via.some((id) => asks.writers.includes(id))
      const isOpening = ['get', 'list', 'create'].includes(asks.action)
      expect(will.effect, `${JSON.stringify(is)}\n${JSON.stringify(asks)}\n${JSON.stringify(after)}`).toBe(was.effect === 'allow' && (isOpening || !wrote) ? 'allow' : 'deny')
      if (was.effect === 'allow') seen[will.effect === 'allow' ? 'kept' : 'closed']++
    })
    if (of.names.some(({ field }) => field === '$request.writers') && cases.length > 0) expect(Math.min(seen.kept, seen.closed), JSON.stringify(seen)).toBeGreaterThan(3)
  })

  /** A line that waits in a group of its own, as somebody may write it: of what is above 500 alone. */
  const GROUPED = (names: readonly string[], ...more: readonly unknown[]) => ({ hit: 'PRIORITY', inputs: [{ name: 'votes', value: { count: { resource: 'approval', where: { all: [{ field: 'approval_request_id', eq: { ref: '$request.approval_request' } }, { field: 'verdict', eq: 'approve' }, { field: 'by_author', eq: false }] } } } }], outputs: [{ name: 'effect', values: ['deny', 'allow'] }], default: { effect: 'deny' }, rows: [{ key: 'grouped', when: { all: [{ field: '$request.action', in: names }, { field: '$actor.id', eq: BOB }, ...more, { all: [{ field: 'amount', gt: 500 }, { any: [{ field: '$request.approval_request', eq: null }, { field: '$input.votes', lt: 1 }] }] }] }, then: { effect: 'deny' } }] })
  /** The rules in force, and what somebody may have written. */
  const tablesOf = async (of: Ruled): Promise<readonly unknown[]> => {
    const { active_version_id: id } = await got(`/decisions/${of.decision}`)
    return [...(typeof id === 'string' ? [(await got(`/decision_versions/${id}`))['table']] : []), ...(of.resource === tried ? [GROUPED(['approve']), GROUPED(['approve'], { field: '$request.kind', eq: 'person' })] : [])].map((table) => parseJson(JSON.stringify(table)))
  }
  /** The table with a number in the place of all that it counts. */
  const counted = (table: unknown, n: number): unknown => ({ ...(table as Json), inputs: (((table as Json)['inputs'] as Json[] | undefined) ?? []).map((one) => (/^\{"(?:count|sum)"/.test(JSON.stringify(one['value'])) ? { ...one, value: n } : one)) })
  /** A line that one press makes beside another, and what is pressed in it then: nobody may more by it than it says of whom and of which records. */
  interface Beside { readonly key: string; readonly names: readonly string[]; readonly isOpen: boolean; readonly after: unknown; readonly may: (asks: Asks) => boolean; readonly field?: string | undefined }
  function besideEach(of: Ruled, table: unknown): readonly Beside[] {
    const asked = askedOf(of)
    return rowsIn(table).flatMap((row, i): readonly Beside[] => {
      const key = String(row['key'])
      const at = rowsIn(table).length
      const sees = ({ action }: Asks) => SIGHT.includes(action)
      const sights = [undefined, CARA].flatMap((whom): readonly Beside[] => {
        const begun = sightBeside(table, i, of.actions, undefined, whom).table
        const isOpen = piecesOf(begun, at).some(({ cell, is }) => cell === 'who' && is === 'open')
        const next = isOpen ? withSubject(begun, at, { ids: [BOB] }) : begun
        const ids = namedBy(piecesOf(next, at))
        const isThem = ({ who }: Asks) => (ids.length > 0 ? ids.includes(who.id) : !piecesOf(next, at).some(({ is }) => is === 'subject') || who.owner) && !leftOutBy(piecesOf(next, at)).includes(who.id) && (whom === undefined || who.kind === 'person')
        const blank = piecesOf(next, at).find(({ is }) => is === 'open')?.at ?? ''
        const offer = (is: Offer['is']) => offersOf(next, at, asked, false).find((one) => one.is === is && one.refused.length === 0)
        const [own, state, number] = [offer('own'), offer('state'), offer('number')]
        const value = state?.name.among?.[0] ?? ''
        const same = sameFor(table, i, of.names, whom !== undefined)
        return [
          { key, names: ['get'], isOpen: true, after: next, may: () => false },
          { key, names: ['get'], isOpen: false, after: takeAt(next, blank), may: (asks) => sees(asks) && isThem(asks) },
          ...(own === undefined ? [] : [{ key, names: ['get'], isOpen: false, after: withOffer(next, at, own.node).table, may: (asks: Asks) => sees(asks) && isThem(asks) && asks.record.created_by === asks.who.id }]),
          ...(state === undefined ? [] : [{ key, names: ['get'], isOpen: false, after: withOffer(next, at, { field: state.name.field, in: [value] }).table, may: (asks: Asks) => sees(asks) && isThem(asks) && asks.record.states[state.name.field] === value }]),
          ...(number === undefined ? [] : [{ key, names: ['get'], isOpen: false, field: number.name.field, after: withOffer(next, at, { field: number.name.field, lte: 7 }).table, may: (asks: Asks) => sees(asks) && isThem(asks) && asks.record.number !== null && asks.record.number <= 7 }]),
          ...(same === undefined || isOpen ? [] : [undefined, of.catalogue.ruled.fields.slice(0, 2)].map((fields) => ({ key: `${key} same`, names: ['get'], isOpen: false, after: sightBeside(table, i, of.actions, fields, whom, same).table, may: (asks: Asks) => sees(asks) && isThem(asks) }))),
        ]
      })
      // what a line holds back is let through once others have said yes, and not before
      const undone = undoneIn(table, i)
      return [...sights, ...(undone === undefined ? [] : [{ key: `${key} through`, names: undone.names, isOpen: false, after: throughYes(table, i, undone.names, asked, undefined).table, may: () => false }])]
    })
  }
  it('asks of every line which records, and nobody may more by the line that is made beside it than it says', { timeout: 300_000 }, async () => {
    const seen = { lines: 0, more: 0, same: 0, through: 0 }
    const tried_ = new Set<string>()
    for (const of of rules) for (const before of await tablesOf(of)) {
      const number = of.names.find(({ field, from, kind }) => from === 'record' && kind === 'decimal' && field !== 'version')?.field
      const beside = besideEach(of, before)
      const open = beside.find(({ isOpen }) => isOpen)
      if (open !== undefined) expect((await dryRun(of.decision, open.after)).status, `${of.resource}: which records is not said`).toBe(422)
      for (const { after } of beside) expect(rowsIn(after).slice(0, rowsIn(before).length).every((row, i) => sameTable(row, rowsIn(before)[i]))).toBe(true)
      const cases = beside.filter(({ isOpen }) => !isOpen).flatMap((one) => Array.from({ length: waitsIn(before, rowsIn(before).findIndex(({ key }) => one.key.startsWith(String(key)))) ? 12 : 1 }, () => ({ ...one, asks: request(of, { who: 'some', people: [], does: 'allow', actions: undefined, ...(one.field === undefined && number === undefined ? {} : { number: { field: one.field ?? number ?? '', turned: false } }) }) })))
      await inTurn(cases, 8, async ({ key, names, after, may, field, asks }) => {
        seen.lines++
        tried_.add(`${of.resource} ${key}`)
        const isThrough = key.endsWith(' through')
        // (above what waits)
        const now = { ...asks, action: pick(names), ...(isThrough && pick([true, false]) ? { record: { ...asks.record, number: 900 } } : {}) }
        const why = `${of.resource} ${key}\n${JSON.stringify(now)}\n${JSON.stringify(after)}`
        const n = pick([0, 1])
        const about = field ?? number
        const [was, will] = [await ask(of, counted(before, n), now, about), await ask(of, counted(after, n), now, about)]
        if (was.effect !== 'allow' && will.effect === 'allow') {
          expect(may(now), why).toBe(true)
          seen.more++
        } else seen.same++
        if (isThrough) seen.through++
      })
    }
    expect(Math.min(seen.more, seen.same), JSON.stringify(seen)).toBeGreaterThan(10)
    if (tried !== undefined) expect(seen.through, JSON.stringify(seen)).toBeGreaterThan(0)
    // (the lines of which a button once read more than they say)
    for (const key of [...(tried === undefined ? [] : [`${tried} grouped`, `${tried} grouped through`]), ...(rules.some(({ resource }) => resource === 'sales_order_line') ? ['sales_order_line shopper-writes'] : [])]) expect([...tried_]).toContain(key)
  })
})
