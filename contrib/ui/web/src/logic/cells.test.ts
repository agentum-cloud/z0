// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The four cells of a line: every condition of every permission that the repository ships is in one of them, once, or under "Advanced" with all of it; and what is chosen in
// one cell leaves every other member of the table as it was. (e2e/offered.test.ts has the service judge the lines that the cells make.)
import { describe, expect, it } from 'vitest'
import { INPUTS, type Json, generator, isObject } from '../__fixtures__/grammar'
import { documents } from '../__fixtures__/shipped'
import { canonicalJson, parseJson } from '../sdk'
import type { Operation } from './catalogue'
import { ALSO_AI, type Cell, IN_PERSON, MADE, NOT_MADE, NOT_WROTE, type Piece, type Subject, type Tag, WROTE, cellsOf, choicesIn, comesIn, leftOutBy, namedBy, piecesOf, saidOf, spelled, withDoes, withHow, withLeftOut, withMay, withSubject } from './cells'
import type { Name } from './condition'
import { spaced } from './fields'
import { type Asked, type Fresh, ONE_YES, freshened, idsOf, isOfFlow, offersOf, openLine, parted, sameFor, sightBeside, throughYes, votersIn, waitingFor, withNone, withOffer, yesIn } from './questions'
import { BLANK, UNSAID, addCondition, copyLine, groupIn, isTooDeep, isUnsaid, literalAt, partsOfLine, putAt, rowAt, sameTable, takeAt, unfinishedIn, waitsIn } from './rule-edit'
import { withoutLines } from './rule-also'
import { type Terms, placeIn, plain, rowsIn, treeOf, wordsIn } from './words'

const [BOB, KIM, FLOW] = ['1a2b3c4d-0000-4000-8000-000000000000', '2a2b3c4d-0000-4000-8000-000000000000', '3a2b3c4d-0000-4000-8000-000000000000']
const FIELDS = [{ name: 'status', type: 'string', options: ['new', 'approved'] }, { name: 'amount', type: 'decimal' }, { name: 'credit', type: 'decimal' }, { name: 'paid', type: 'bool' }, { name: 'note', type: 'string' }]
const terms: Terms = { one: 'invoice', oneOf: spaced, fieldsOf: (name) => (name === 'invoice' ? FIELDS : name === 'member' ? [{ name: 'account_id', type: 'ref', label: 'Account', options: { href: '/accounts', value: 'id' } }, { name: 'position', type: 'string', options: ['manager'] }] : []), many: (name) => `${spaced(name)}s`, listOf: (name) => `/${name}s`, at: (path) => path.slice(1, -1), acts: (name) => name === 'account' }
const asks = (...names: string[]) => ({ field: '$request.action', in: names })
const is = (...ids: string[]) => ({ field: '$actor.id', ...(ids.length === 1 ? { eq: ids[0] } : { in: ids }) })
const table = (rows: readonly object[], inputs: readonly object[] = []): unknown => parseJson(JSON.stringify({ hit: 'PRIORITY', inputs, outputs: [{ name: 'effect', values: ['deny', 'allow'] }], default: { effect: 'deny' }, rows }))
const line = (effect: string, all: readonly unknown[], more: object = {}) => ({ key: 'one', ...(all.length === 0 ? {} : { when: { all } }), then: { effect }, ...more })
const OTHER = { key: 'other', when: { field: '$actor.owner', eq: true }, then: { effect: 'allow' } }
const NAMES = () => ({ state: 'known' as const, text: 'Bob', start: 'Bob' })

/** Every permission that the repository ships, wherever it stands in a document. */
const permissions = (value: unknown): Json[] => (Array.isArray(value) ? value.flatMap(permissions) : !isObject(value) ? [] : Array.isArray(value['rows']) && JSON.stringify(value['rows']).includes('"effect"') ? [value] : Object.values(value).flatMap(permissions))
const shipped = documents.flatMap(({ file, value }) => permissions(value).map((one) => [file, one] as const))
const text = (tags: readonly Tag[]): readonly string[] => tags.map((tag) => plain(wordsIn(spelled(tag))))
const said = (of: unknown, i = 0) => { const cells = cellsOf(of, i, placeIn(of, 'invoice', terms)); return Object.fromEntries((['who', 'may', 'does', 'when'] as const).map((cell) => [cell, text(cells[cell])])) }
const when = (...all: readonly unknown[]) => said(table([line('allow', all)], [PEOPLE, VOTES]))

const PEOPLE = { name: 'people', value: { count: { resource: 'member', where: { all: [{ field: 'account_id', eq: { ref: '$actor.id' } }, { field: 'position', eq: 'manager' }] } } } }
const VOTES = { name: 'votes', value: { count: { resource: 'approval', where: { all: [{ field: 'approval_request_id', eq: { ref: '$request.approval_request' } }, { field: 'verdict', eq: 'approve' }, { field: 'by_author', eq: false }] } } } }
const WAITS = { any: [{ field: '$request.approval_request', eq: null }, { field: '$input.votes', lt: 1 }] }

/** The conditions of a line by their places, as the grammar has them and no helper of the cells: an "all" is all of its members. */
const leaves = (node: unknown, at: string): readonly string[] => (isObject(node) && Object.keys(node).length === 1 && Array.isArray(node['all']) && node['all'].length > 0 ? node['all'].flatMap((one: unknown, k) => leaves(one, `${at}/all/${String(k)}`)) : [at])

describe('the cells of every line that the repository ships', () => {
  it('have each condition once, by its place, and no card where the grammar has a group of another shape', () => {
    let [lines, plainOnes] = [0, 0]
    for (const [file, of] of shipped) for (const [i, row] of rowsIn(of).entries()) {
      const pieces = piecesOf(of, i)
      const at = `${rowAt(i)}/when`
      expect(pieces.map((one) => one.at), `${file} ${String(row['key'])}`).toEqual(row['when'] === undefined ? [] : leaves(row['when'], at))
      for (const { node, is: sort } of pieces) if (sort !== 'advanced' && sort !== 'yes') expect(groupIn(node)?.how === undefined || groupIn(node)?.how === 'any', JSON.stringify(node)).toBe(true)
      const cells = cellsOf(of, i, placeIn(of, 'order', terms))
      const tags = Object.values(cells).flat()
      // what is drawn is of these places, each once; and what has no card says all of itself
      const drawn = tags.map(({ key }) => key)
      expect(new Set(drawn).size).toBe(drawn.length)
      for (const { at: place, is: sort, node } of pieces) {
        if (sort === 'acts') continue
        const mine = tags.filter(({ key }) => key === place)
        expect(mine, `${file} ${String(row['key'])} ${JSON.stringify(node)}`).toHaveLength(1)
        if (sort === 'advanced') expect(mine[0]?.full).toEqual(treeOf(placeIn(of, 'order', terms), node))
      }
      const { acts } = partsOfLine(of, i)
      expect(drawn.filter((key) => key.startsWith('does '))).toEqual(choicesIn(acts?.names ?? []).map((names) => `does ${names.join(' ')}`))
      expect(choicesIn(acts?.names ?? []).flat().toSorted()).toEqual([...(acts?.names ?? [])].toSorted())
      if (!tags.some(({ look }) => look === 'advanced')) plainOnes++
      lines++
    }
    expect(lines).toBeGreaterThan(300)
    expect(plainOnes / lines).toBeGreaterThan(0.5)
  })

  it('are left as they are by what is chosen again, and by one cell all but that cell is', () => {
    const others = (of: unknown, i: number, cell: Cell) => canonicalJson([rowsIn(of).filter((_, k) => k !== i), piecesOf(of, i).filter((one) => one.cell !== cell).map(({ node }) => node), { ...rowsIn(of)[i], when: null, then: cell === 'may' ? null : rowsIn(of)[i]?.['then'], ...(cell === 'may' ? { anonymous: null } : {}) }])
    for (const [file, of] of shipped) for (const [i, row] of rowsIn(of).entries()) {
      const why = `${file} ${String(row['key'])}`
      const pieces = piecesOf(of, i)
      const [ids, out] = [namedBy(pieces), leftOutBy(pieces)]
      if (ids.length > 1) expect(sameTable(withSubject(of, i, { ids }), of), why).toBe(true)
      if (out.length > 1) expect(sameTable(withLeftOut(of, i, out), of), why).toBe(true)
      const names = partsOfLine(of, i).acts?.names
      if (names !== undefined) expect(sameTable(withDoes(of, i, names), of), why).toBe(true)
      const hidden = (now: unknown) => piecesOf(now, i).filter(({ is: sort }) => sort === 'advanced' || sort === 'but').map(({ node }) => canonicalJson(node))
      for (const subject of [{ ids: [BOB] }, 'owners', 'all'] as const) {
        const next = withSubject(of, i, subject)
        expect(others(next, i, 'who'), why).toBe(others(of, i, 'who'))
        // (what stands under "Advanced", and whom it leaves out, is never dropped by that)
        expect(hidden(next), why).toEqual(expect.arrayContaining([...hidden(of)]))
      }
      expect(others(withHow(of, i, true), i, 'who'), why).toBe(others(of, i, 'who'))
      if (names !== undefined) expect(others(withDoes(of, i, ['get']), i, 'does'), why).toBe(others(of, i, 'does'))
      for (const effect of ['allow', 'deny'] as const) {
        // (a refusal that lets them from now on lets them in person, where it said nothing of that)
        const next = withMay(of, i, effect, [])
        const brought = piecesOf(next, i).length > pieces.filter(({ is: sort }) => sort !== 'yes').length ? piecesOf(next, i).at(-1) : undefined
        expect(brought === undefined || (effect === 'allow' && sameTable(brought.node, IN_PERSON)), why).toBe(true)
        expect(others(brought === undefined ? next : takeAt(next, brought.at), i, 'may'), why).toBe(others(of, i, 'may'))
      }
      // and a card that is taken away takes nothing with it
      for (const { at, node } of pieces.filter(({ cell, is: sort }) => cell === 'when' && sort !== 'advanced')) expect(piecesOf(takeAt(of, at), i).map((one) => canonicalJson(one.node)), why).toEqual(pieces.filter((one) => one.at !== at).map((one) => canonicalJson(one.node)).concat(node === undefined ? ['never'] : []))
    }
  })

  it('hold for conditions of any shape', () => {
    for (let seed = 1; seed <= 400; seed++) {
      const node = generator(seed).condition(3)
      const of = table([{ key: 'one', when: node, then: { effect: seed % 2 === 0 ? 'allow' : 'deny' } }], INPUTS)
      expect(piecesOf(of, 0).map(({ at }) => at), JSON.stringify(node)).toEqual(leaves(node, '/rows/0/when'))
      for (const { is: sort, node: one } of piecesOf(of, 0)) if (['card', 'subject', 'how', 'but', 'own', 'not-own'].includes(sort)) expect(JSON.stringify(one)).not.toMatch(/"not":\{"(?:any|all)"|"all"/)
    }
  })
})

describe('what a cell says', () => {
  it('of who is whom the line names, how they come and whom it leaves out', () => {
    const who = (...all: readonly unknown[]) => when(...all)['who']
    expect(who(is(BOB), IN_PERSON)).toEqual([BOB, 'In person alone'])
    expect(who(is(BOB))).toEqual([BOB, 'Also through an AI or a program'])
    expect(who({ field: '$actor.owner', eq: true }, ALSO_AI)).toEqual(['Owners', 'Also through an AI'])
    expect(who()).toEqual(['Everybody', 'Also through an AI or a program'])
    expect(who({ field: '$input.people', gte: 1 }, IN_PERSON)).toEqual(['People in members · Position: Manager', 'In person alone'])
    expect(who({ field: '$request.kind', ne: 'person' }, { field: '$actor.id', ne: FLOW })).toEqual(['Whoever is not a person', `Except: ${FLOW}`])
    expect(who({ field: '$actor.id', eq: UNSAID }, IN_PERSON)).toEqual(['Still to say', 'In person alone'])
    // (whoever wrote a record is on no list for it)
    expect(said(table([line('allow', [{ field: '$input.mine', gte: 1 }])], [{ name: 'mine', value: { count: { resource: 'member', where: { field: 'created_by', eq: { ref: '$actor.id' } } } } }]))['who']).toEqual(['Everybody', 'Also through an AI or a program'])
    // two that both have to be so are no "or", and neither is taken for the whole of it
    expect(who(is(BOB), { field: '$actor.owner', eq: true }, IN_PERSON)).toEqual([BOB, 'In person alone', 'Owner of the app: yes'])
    expect(who({ any: [is(BOB), { field: '$actor.owner', eq: true }] }, IN_PERSON)).toEqual(['In person alone', `Any of these (The one who asks: ${BOB}; Owner of the app: yes)`])
    expect(said(table([line('allow', [asks('get')], { anonymous: true })]))['who']).toEqual(['Everybody', 'Also through an AI or a program', 'And visitors who have not signed in'])
    const ofFlow = cellsOf(table([line('allow', [is(FLOW)])]), 0, placeIn(table([]), 'invoice', terms)).who
    expect(text(saidOf(ofFlow, () => ({ ...NAMES(), isFlow: true })))).toEqual([FLOW])
  })

  it('of when is a card for each comparison, and one with none of it is one card', () => {
    const cards = (...all: readonly unknown[]) => when(is(BOB), ...all)['when']
    expect(cards()).toEqual(['Always'])
    expect(cards({ field: 'amount', lte: 100 }, { field: '$old.status', eq: 'new' }, { field: '$new.credit', gt: 5 }, { field: 'status', not_in: ['new', 'approved'] })).toEqual(['Amount ≤ 100', 'Status before: New', 'Credit after > 5', 'Status: none of New or Approved'])
    expect(cards({ any: [{ field: 'amount', eq: null }, { field: 'amount', gt: 1000 }] }, { any: [{ field: 'amount', gt: 1000 }, { field: 'amount', eq: null }] }, { field: 'note', eq: null }, { field: 'note', ne: null }, { field: 'paid', eq: true })).toEqual(['Amount > 1000, or none', 'Amount > 1000, or none', 'Note: empty', 'Note: not empty', 'Paid: yes'])
    expect(cards(MADE, NOT_MADE, WROTE, NOT_WROTE)).toEqual(['Made by them', 'Not made by them', 'Their own', 'Not their own'])
    const lookOf = (node: unknown) => { const of = table([line('allow', [is(BOB), node])]); return cellsOf(of, 0, placeIn(of, 'invoice', terms)).when.map(({ look }) => look) }
    for (const hidden of [{ any: [{ field: 'amount', eq: null }, { field: 'credit', gt: 1 }] }, { any: [{ field: 'amount', eq: null }, { field: '$old.amount', gt: 1 }] }, { not: { any: [{ field: 'amount', gt: 1 }] } }, { any: [{ field: 'amount', gt: 1 }] }, { field: 'amount', gt: { ref: '$old.amount' } }, { field: '$request.writers', has: { ref: '$actor.id' } }, { field: 'note', sounds_like: 'x' }]) expect(lookOf(hidden), JSON.stringify(hidden)).toEqual(['advanced'])
    expect(said(table([line('allow', [asks('get')], { mask: 'x' })]))['when']).toEqual(['{"mask":"x"}'])
  })

  it('says nothing of how somebody comes where a group reads it, and calls a group by its kind and how many it has', () => {
    const person = { field: '$request.kind', eq: 'person' }
    const line_ = (...all_: readonly unknown[]) => { const of = table([line('allow', all_)]); return Object.values(cellsOf(of, 0, placeIn(of, 'invoice', terms))).map((tags) => tags.map(({ says }) => plain(wordsIn(says)))) }
    expect(line_(asks('get'), { any: [person, { field: '$actor.owner', eq: true }] })[0]).toEqual(['Any of 2'])
    expect(line_(asks('get'), { any: [person, { field: 'amount', lt: 5 }] })).toEqual([['Everybody'], ['Allowed'], ['Open'], ['Any of 2']])
    expect(line_(asks('get'), { any: [{ field: 'paid', eq: true }, { field: 'amount', lt: 5 }, { field: 'amount', gt: 9 }] }, { not: { any: [{ field: 'paid', eq: null }, { field: 'note', eq: 'x' }] } })).toEqual([['Everybody', 'Also through an AI or a program'], ['Allowed'], ['Open'], ['Any of 3', 'None of 2']])
  })
  it('of what are the actions, and of whether they may the yeses that it takes', () => {
    expect([when(asks('get', 'approve'))['does'], when()['does'], when({ field: '$request.action', not_in: ['get'] })['does']]).toEqual([['Open', 'Approve'], ['Anything'], ['Anything but Open']])
    // two that are one choice are one card, and one of them alone never reads as both
    expect([when(asks('list', 'approve', 'get'))['does'], when(asks('create', 'patch', 'update'))['does'], when({ field: '$request.action', not_in: ['get', 'list'] })['does']]).toEqual([['See', 'Approve'], ['Create', 'Edit'], ['Anything but See']])
    expect([['get'], ['list'], ['patch'], ['update']].map((names) => when(asks(...names))['does'])).toEqual([['Open'], ['List'], ['Edit, not Replace'], ['Replace']])
    expect(when({ not: asks('get') }, asks('list'))['does']).toEqual(['List', 'What is asked: none of open'])
    expect(when(asks())['does']).toEqual(['Still to say'])
    const some = said(table([{ key: 'one', when: asks('get'), then: { effect: 'allow', fields: ['amount', 'note'] } }]))
    expect(some['does']).toEqual(['Open', 'Only the fields Amount and Note'])
    const may = (effect: string, ...all: readonly unknown[]) => said(table([line(effect, all)], [PEOPLE, VOTES]))['may']
    expect([may('allow'), may('deny'), may('deny', asks('approve'), WAITS), may('deny', { any: [WAITS.any[0], { field: '$input.votes', lt: 2 }] })]).toEqual([['Allowed'], ['Refused'], ['Needs a yes', '1 yes'], ['Needs a yes', '2 yeses']])
    expect(may('deny', { field: '$request.approval_request', eq: null })).toEqual(['Needs a yes', 'The request for approval that is cited: empty'])
  })
})

const named = (field: string, kind: string, cmps: readonly string[], more: Partial<Name> = {}): Name => ({ field, from: field.startsWith('$old') ? 'old' : field.startsWith('$new') ? 'new' : field.startsWith('$') ? 'how' : 'record', kind, empty: false, cmps, refused: [], ...more })
const NUMBER = ['eq', 'lte', 'gt']
const STATES = { among: ['new', 'approved'] }
const NO_CHANGE = ['get', 'list', 'create']
const ASKED: Asked = {
  names: [named('amount', 'decimal', NUMBER), named('credit', 'decimal', NUMBER, { empty: true }), named('$new.credit', 'decimal', NUMBER, { empty: true, refused: ['get', 'list'] }), named('status', 'string', ['eq', 'in'], STATES), named('$old.status', 'string', ['eq', 'in'], { ...STATES, refused: NO_CHANGE }), named('created_by', 'string', ['eq', 'ne']), named('$request.writers', '[]string', ['intersects'])],
  actions: ['approve', 'grant', 'get', 'list', 'create', 'patch', 'delete'], steps: ['approve', 'grant'], unknown: false,
  operations: new Map([['approve_invoice', { name: 'approve', sets: 'status', from: ['new'], takes: [] }], ['grant_invoice', { name: 'grant', takes: ['credit'] }]]) as unknown as ReadonlyMap<string, Operation>,
}
const offered = (effect: string, names: readonly string[] | undefined, isFlow = false, more: readonly unknown[] = []) => offersOf(table([line(effect, [...(names === undefined ? [] : [asks(...names)]), ...more])]), 0, ASKED, isFlow)
const nodeOf = (effect: string, names: readonly string[] | undefined, key: string) => offered(effect, names).find((one) => one.key.endsWith(key))

describe('what the cell of when offers', () => {
  it('compares a state before a step and a number that it is given after it, and closes where there is no number', () => {
    expect([nodeOf('allow', ['approve'], '$old.status')?.node, nodeOf('allow', ['get'], ' status')?.node]).toEqual([{ field: '$old.status', in: [] }, { field: 'status', in: [] }])
    expect([nodeOf('allow', ['grant'], 'credit')?.node, nodeOf('deny', ['grant'], 'credit')?.node, nodeOf('deny', ['get'], ' credit')?.node, nodeOf('deny', ['get'], ' amount')?.node, nodeOf('allow', ['get'], ' amount')?.node]).toEqual([
      { field: '$new.credit', lte: UNSAID }, { any: [{ field: '$new.credit', eq: null }, { field: '$new.credit', gt: UNSAID }] }, { any: [{ field: 'credit', eq: null }, { field: 'credit', gt: UNSAID }] }, { field: 'amount', gt: UNSAID }, { field: 'amount', lte: UNSAID },
    ])
    // a step among others is given the number: no one limit is of all of them
    expect([nodeOf('allow', ['grant', 'get'], ' credit')?.isGiven, nodeOf('allow', ['grant', 'delete'], ' credit')?.isGiven, nodeOf('allow', undefined, ' credit')?.isGiven]).toEqual([true, true, true])
  })
  it('says which actions cannot read one, speaks of who wrote it where that is known, and has neither own nor not for a flow', () => {
    expect(offered('allow', ['approve']).filter(({ is: sort }) => sort.includes('own')).map(({ node, refused }) => [node, refused])).toEqual([[MADE, []], [NOT_WROTE, []]])
    expect(offered('deny', ['approve']).filter(({ is: sort }) => sort.includes('own')).map(({ node }) => node)).toEqual([WROTE, NOT_WROTE])
    expect(offered('allow', ['approve', 'get']).find(({ is: sort }) => sort === 'not-own')).toMatchObject({ node: NOT_WROTE, refused: ['get'] })
    expect(offered('allow', ['get']).find(({ is: sort }) => sort === 'not-own')?.node).toEqual(NOT_MADE)
    expect(offered('allow', ['approve'], true).some(({ is: sort }) => sort.includes('own'))).toBe(false)
    expect(offered('allow', ['get'], false, [{ field: 'status', eq: 'new' }, MADE]).map(({ key }) => key)).toEqual(['number amount', 'number credit'])
  })
  it('takes one that has no number, or leaves it out, and a line that refuses says that too', () => {
    const of = (effect: string) => table([line(effect, [asks('get'), { field: 'credit', gt: 5 }])])
    const turn = (one: unknown, on: boolean) => withNone(one, 0, piecesOf(one, 0).find(({ is: sort }) => sort === 'card') as Piece, on)
    const NONE_TOO = { any: [{ field: 'credit', eq: null }, { field: 'credit', gt: 5 }] }
    expect(['allow', 'deny'].map((effect) => all(turn(of(effect), true), 0))).toEqual([[asks('get'), NONE_TOO], [asks('get'), NONE_TOO]])
    expect(['allow', 'deny'].map((effect) => all(turn(turn(of(effect), true), false), 0))).toEqual([[asks('get'), { field: 'credit', gt: 5 }], [asks('get'), { field: 'credit', gt: 5 }, { field: 'credit', ne: null }]])
    expect(all(turn(turn(turn(of('deny'), true), false), true), 0)).toEqual([asks('get'), NONE_TOO])
  })
  it('puts a card where the records are still to be said, else behind the others', () => {
    const of = table([line('allow', [asks('get'), BLANK, MADE])])
    expect(withOffer(of, 0, { field: 'amount', lte: 1 })).toMatchObject({ at: '/rows/0/when/all/1', table: { rows: [{ when: { all: [asks('get'), { field: 'amount', lte: 1 }, MADE] } }] } })
    expect(withOffer(table([line('allow', [])]), 0, MADE).at).toBe('/rows/0/when')
    expect(withOffer(table([{ key: 'one', when: asks('get'), then: { effect: 'allow' } }]), 0, MADE).at).toBe('/rows/0/when/all/1')
  })
})

/** One press after the other on a new line, each of them followed by what the page does of itself. */
function pressed(...steps: readonly ((of: unknown, earlier: readonly unknown[]) => unknown)[]) {
  const begun = openLine(table([OTHER]), undefined)
  const earlier: unknown[] = []
  return steps.reduce<{ readonly table: unknown; readonly fresh: Fresh }>((now, step) => {
    const next = step(now.table, earlier.toReversed())
    earlier.push(now.table)
    return freshened(next, 1, now.fresh, ASKED, namedBy(piecesOf(now.table, 1)).includes(FLOW))
  }, { table: begun.table, fresh: {} })
}
const all = (of: unknown, i = 1): readonly unknown[] => piecesOf(of, i).map(({ node }) => node)
const who = (ids: readonly string[]) => (of: unknown) => withSubject(of, 1, { ids, isFlow: ids.includes(FLOW) })
const does = (...names: string[]) => (of: unknown) => withDoes(of, 1, names)
const may = (effect: 'allow' | 'deny') => (of: unknown, earlier: readonly unknown[] = []) => withMay(of, 1, effect, earlier)

describe('a new line', () => {
  it('is open, and not finished before it is said for whom and what; one that refuses wants a name too', () => {
    const { table: of } = openLine(table([OTHER]), undefined)
    expect(unfinishedIn(of)).toMatchObject([{ needs: ['who', 'does'] }])
    expect(unfinishedIn(who([BOB])(of))).toMatchObject([{ needs: ['does'] }])
    expect(unfinishedIn(does('get')(who([BOB])(of)))).toEqual([])
    expect(unfinishedIn(may('deny')(does('get')(who([BOB])(of))))).toMatchObject([{ needs: ['name'] }])
    expect(rowsIn(openLine(table([OTHER]), ['amount']).table)[1]?.['then']).toEqual({ effect: 'allow', fields: ['amount'] })
  })
  it('has “in person” and “not their own” with its first step, once, and not with a flow, a refusal or what only opens a record', () => {
    expect(all(pressed(who([BOB]), does('approve')).table)).toEqual([{ field: '$request.action', in: ['approve'] }, is(BOB), IN_PERSON, NOT_WROTE])
    expect(all(pressed(who([BOB]), does('get')).table)).toEqual([{ field: '$request.action', in: ['get'] }, is(BOB)])
    const [step] = [pressed(who([BOB]), does('approve'))]
    const bare = takeAt(step.table, '/rows/1/when/all/3')
    expect(freshened(does('approve', 'grant')(bare), 1, step.fresh, ASKED, false).table).toEqual(does('approve', 'grant')(bare)) // (what was taken away is not brought again)
    // in the order in which a hand may press: a refusal is not narrower for what nobody asked for, and a step that is allowed again is in person again
    expect(all(pressed(who([BOB]), does('approve'), may('deny')).table)).toEqual([{ field: '$request.action', in: ['approve'] }, is(BOB)])
    expect(all(pressed(who([BOB]), may('deny'), does('approve'), may('allow')).table)).toContainEqual(IN_PERSON)
    const everybody = (of: unknown) => withSubject(of, 1, 'all')
    expect(all(pressed(everybody, does('get')).table)).toEqual([{ field: '$request.action', in: ['get'] }, ALSO_AI])
    for (const order of [[everybody, does('approve')], [does('approve'), everybody], [does('get'), everybody, does('approve')]]) expect(all(pressed(...order).table)).toEqual([{ field: '$request.action', in: ['approve'] }, IN_PERSON, NOT_WROTE])
    expect(all(pressed(everybody, does('get'), may('deny')).table)).toEqual([{ field: '$request.action', in: ['get'] }])
    expect(all(pressed(everybody, does('get'), may('deny'), may('allow')).table)).toContainEqual(ALSO_AI)
    const also = withHow(withSubject(openLine(table([OTHER]), undefined).table, 1, 'all'), 1, false)
    expect(all(freshened(does('approve')(also), 1, { how: true }, ASKED, false).table)).toContainEqual(ALSO_AI) // (somebody said it)
    expect(all(freshened(who([FLOW])(step.table), 1, step.fresh, ASKED, true).table)).toEqual([{ field: '$request.action', in: ['approve'] }, is(FLOW)])
    // (to open it nobody can be told who wrote it: that is then not brought, and said)
    expect(all(pressed(who([BOB]), does('get', 'approve')).table)).toEqual([{ field: '$request.action', in: ['get', 'approve'] }, is(BOB), IN_PERSON])
  })
  it('is never for everybody, for anything or for an AI by what is taken out of it', () => {
    const of = table([line('allow', [asks('approve'), is(BOB), IN_PERSON, { field: 'amount', lte: 100 }])])
    expect(piecesOf(withSubject(of, 0, { ids: [] }), 0).map(({ is: sort }) => sort)).toContain('open')
    expect(partsOfLine(withDoes(of, 0, []), 0).acts?.names).toEqual([])
    for (const next of [withSubject(of, 0, { ids: [KIM] }), withSubject(of, 0, 'owners'), withSubject(of, 0, 'all')]) expect(all(next, 0)).toContainEqual(IN_PERSON)
    // for everybody a line that allows is for people and an AI of theirs, and no program
    expect(all(withSubject(table([line('allow', [asks('get'), is(BOB)])]), 0, 'all'), 0)).toEqual([asks('get'), ALSO_AI])
    expect(all(withSubject(table([line('deny', [asks('get'), is(BOB)])]), 0, 'all'), 0)).toEqual([asks('get')])
    expect(all(withSubject(table([line('allow', [asks('get'), is(BOB)])]), 0, 'all', true), 0)).toEqual([asks('get'), { field: '$actor.present', eq: true }])
  })
  it('comes back from a yes as it went, with its fields, whatever it is called by then', () => {
    const rows = [{ ...line('allow', [asks('approve'), is(BOB), IN_PERSON]), title: 'Bob: approve', then: { effect: 'allow', fields: ['amount'] } }]
    const of = table(rows)
    const waits = putAt(waitingFor(of, 0, ONE_YES, ASKED), '/rows/0/title', 'Bob: somebody else says yes')
    expect([waitsIn(waits, 0), yesIn(waits, 0)]).toEqual([true, ONE_YES])
    const back = withMay(waits, 0, 'allow', [waits, of])
    expect(canonicalJson(putAt(back, '/rows/0/title', 'Bob: approve'))).toBe(canonicalJson(of))
    // one that was changed meanwhile shows no field more than it did
    expect(literalAt(withMay(withSubject(waits, 0, { ids: [KIM] }), 0, 'allow', [waits, of]), '/rows/0/then')).toEqual({ effect: 'allow', fields: ['amount'] })
    // and a line for a flow waits for nobody's yes: it refuses
    const flow = withSubject(waits, 0, { ids: [FLOW], isFlow: true })
    expect([waitsIn(flow, 0), literalAt(flow, '/rows/0/then/effect'), all(flow, 0)]).toEqual([false, 'deny', [asks('approve'), is(FLOW)]])
  })
})

describe('a line that is in the rule', () => {
  const [PEOPLE_TOO, SAVED] = [[IN_PERSON, ALSO_AI, { field: '$request.kind', ne: 'person' }], (effect: string, ...more: readonly unknown[]) => table([line(effect, [asks('approve'), ...more])])]
  const isFlow = (id: string) => id === FLOW
  const how = (of: unknown) => all(of, 0).filter((node) => JSON.stringify(node).includes('"$request.kind"'))
  it('is for no AI by going to a flow and back, or from a flow to somebody, whoever it is', () => {
    for (const was of [IN_PERSON, ALSO_AI]) {
      const flow = withSubject(SAVED('allow', is(BOB), was), 0, { ids: [FLOW], isFlow: true })
      expect(how(flow)).toEqual([])
      for (const subject of [{ ids: [BOB] }, { ids: [] }, 'owners', 'all', { count: PEOPLE.value }] as const) expect(how(withSubject(flow, 0, subject, false, isFlow)), JSON.stringify(subject)).toEqual([IN_PERSON])
      // (the sign-in that tells no person would let nobody in, and a refusal would be narrower)
      expect(how(withSubject(flow, 0, { ids: [BOB] }, true, isFlow))).toEqual([])
      expect(how(withSubject(withMay(flow, 0, 'deny', []), 0, { ids: [BOB] }, false, isFlow))).toEqual([])
      expect(how(withSubject(flow, 0, { ids: [FLOW], isFlow: true }, false, isFlow))).toEqual([])
    }
    // somebody in the place of somebody comes as the line said, and nothing is brought to it
    for (const was of [[], ...PEOPLE_TOO.map((one) => [one])]) expect(how(withSubject(SAVED('allow', is(BOB), ...was), 0, { ids: [KIM] }))).toEqual(was)
  })
  it('lets no AI in by any way of four presses, but where one of them was for that', { timeout: 60_000 }, () => {
    interface At { readonly of: unknown; readonly earlier: readonly unknown[]; readonly isPressed: boolean; readonly way: string }
    const press = (at: At, name: string, next: (of: unknown) => unknown): At => ({ of: next(at.of), earlier: [at.of, ...at.earlier], isPressed: at.isPressed || name === 'also', way: `${at.way}, ${name}` })
    /** What the line offers now, by the functions that the page calls. */
    const pressesOf = (at: At): readonly At[] => {
      const { of, earlier } = at
      const ids = namedBy(piecesOf(of, 0))
      const isOf = isOfFlow(of, 0, isFlow)
      const isPeople = ids.length > 0 && !isOf
      const ticked = (id: string) => { const mine = isFlow(id) === isOf ? ids : []; return mine.includes(id) ? mine.filter((one) => one !== id) : [...mine, id] }
      const given = (name: string, subject: Subject) => press(at, name, (now) => withSubject(now, 0, subject, false, isFlow))
      const mayBe = (effect: 'allow' | 'deny') => press(at, effect, (now) => withMay(now, 0, effect, [now, ...earlier], !isOf))
      return [
        given('Bob', { ids: ticked(BOB) }), given('Kim', { ids: ticked(KIM) }), given('the flow', { ids: ticked(FLOW), isFlow: true }), ...(isPeople ? [given('nobody', { ids: [] })] : []), ...(isOf ? [given('no flow', { ids: [], isFlow: true })] : []),
        given('everybody', 'all'), given('owners', 'owners'), given('a list', { count: PEOPLE.value }), given('no list', { ids: [] }),
        mayBe('allow'), mayBe('deny'), ...(isOf ? [] : [press(at, 'a yes', (now) => waitingFor(now, 0, ONE_YES, ASKED))]),
        ...(isOf || literalAt(of, '/rows/0/then/effect') !== 'allow' ? [] : [press(at, 'also', (now) => withHow(now, 0, false))]),
      ]
    }
    const faults = new Set<string>()
    let ways = 0
    for (const [way, of] of [['a flow', SAVED('allow', is(FLOW))], ['Bob in person', SAVED('allow', is(BOB), IN_PERSON)]] as const) {
      let now: readonly At[] = [{ of, earlier: [], isPressed: false, way }]
      for (let step = 0; step < 4; step++) {
        now = now.flatMap(pressesOf)
        for (const at of now) if (literalAt(at.of, '/rows/0/then/effect') === 'allow' && !isOfFlow(at.of, 0, isFlow) && !at.isPressed && comesIn(at.of, 0) !== 'alone') faults.add(at.way)
        ways += now.length
      }
    }
    expect([...faults].slice(0, 5)).toEqual([])
    expect(ways).toBeGreaterThan(20_000)
  })
  it('gives, by any way of four presses, what was pressed and nothing beside it: a name, a copy, a limit, a refusal and a line that sees the record', { timeout: 60_000 }, () => {
    interface Line { readonly allows: boolean; readonly does: string; readonly alone: boolean; readonly above: boolean; readonly limit: number }
    const WORLDS = ['approve', 'get'].flatMap((action) => [BOB, KIM].flatMap((id) => ['person', 'agent'].flatMap((kind) => [50, 150, 300].map((amount) => ({ '$request.action': action, '$actor.id': id, '$request.kind': kind, amount })))))
    type World = (typeof WORLDS)[number]
    /** Whether the line as it is written is so: a judge of its own, of the few comparisons that are made here. */
    const isSo = (node: unknown, world: World): boolean => {
      if (!isObject(node)) return true
      if (Array.isArray(node['all'])) return node['all'].every((one) => isSo(one, world))
      if (Array.isArray(node['any'])) return node['any'].some((one) => isSo(one, world))
      const has = world[node['field'] as keyof World]
      const [op, against] = Object.entries(node).find(([key]) => key !== 'field') ?? []
      if (op === 'eq') return has === against
      if (op === 'in') return (against as readonly unknown[]).includes(has)
      if (op === 'lte' || op === 'gt') return (Number(has) <= Number(against)) === (op === 'lte')
      throw new Error(JSON.stringify(node))
    }
    const opens = (lets: (world: World) => readonly boolean[]) => WORLDS.filter((world) => { const say = lets(world); return say.includes(true) && !say.includes(false) })
    const given = (of: unknown) => opens((world) => rowsIn(of).filter((row) => isSo(row['when'], world)).map((row) => literalAt(row, '/then/effect') === 'allow'))
    const meant = (lines: readonly Line[]) => opens((world) => lines.filter(({ does: name, alone, above, limit }) => world['$actor.id'] === BOB && name === world['$request.action'] && (!alone || world['$request.kind'] === 'person') && (world.amount > limit) === above).map(({ allows }) => allows))
    interface At { readonly of: unknown; readonly lines: readonly Line[]; readonly earlier: readonly unknown[]; readonly way: string }
    const pressesOf = ({ of, lines, earlier, way }: At): readonly At[] => lines.flatMap((mine, k) => {
      const press = (name: string, next: unknown, ...now: readonly Line[]): At => ({ of: next, lines: lines.toSpliced(k, 1, ...now), earlier: [of, ...earlier], way: `${way}, ${name} ${String(k + 1)}` })
      const at = literalAt(of, `${rowAt(k)}/when/all`) as readonly Json[]
      const limit = at.findIndex(({ field }) => field === 'amount')
      return [
        press('a name', putAt(of, `${rowAt(k)}/title`, 'Anything: all may do all'), mine), press('no name', putAt(of, `${rowAt(k)}/title`, undefined), mine),
        press('a copy', copyLine(of, k).table, mine, mine), press('away', withoutLines(of, [String(rowsIn(of)[k]?.['key'])])),
        press('200', putAt(of, `${rowAt(k)}/when/all/${String(limit)}/${mine.above ? 'gt' : 'lte'}`, 200), { ...mine, limit: 200 }),
        // (a refusal is of whoever comes, and what is allowed again is in person)
        mine.allows ? press('refused', withMay(of, k, 'deny', [of, ...earlier]), { ...mine, allows: false, alone: false }) : press('allowed', withMay(of, k, 'allow', [of, ...earlier]), { ...mine, allows: true, alone: true }),
        ...(mine.allows ? [{ ...press('sees it', sightBeside(of, k, ASKED.actions, undefined, undefined, [at[limit]]).table, mine), lines: [...lines, { ...mine, does: 'get' }] }] : []),
      ]
    })
    const begun = table([{ ...line('deny', [asks('approve'), is(BOB), { field: 'amount', gt: 100 }]), key: 'no', title: 'Above 100' }, { ...line('allow', [asks('approve'), is(BOB), IN_PERSON, { field: 'amount', lte: 200 }]), title: 'Bob' }])
    const [no, yes]: readonly Line[] = [{ allows: false, does: 'approve', alone: false, above: true, limit: 100 }, { allows: true, does: 'approve', alone: true, above: false, limit: 200 }]
    if (no === undefined || yes === undefined) return
    let now: readonly At[] = [{ of: begun, lines: [no, yes], earlier: [], way: '' }]
    const faults: string[] = []
    let ways = 0
    for (let step = 0; step < 4; step++) {
      now = [...new Map(now.flatMap(pressesOf).map((at) => [canonicalJson([at.of, at.lines]), at])).values()]
      for (const at of now) if (canonicalJson(given(at.of)) !== canonicalJson(meant(at.lines))) faults.push(at.way)
      ways += now.length
    }
    expect(faults.slice(0, 5)).toEqual([])
    expect(ways).toBeGreaterThan(5000)
  })
  it('that refused lets them in person, unless it said how they come, or what it allowed before', () => {
    const refuses = SAVED('deny', { field: 'amount', gt: 5 })
    expect(how(withMay(refuses, 0, 'allow', [refuses]))).toEqual([IN_PERSON])
    expect(how(withMay(refuses, 0, 'allow', [refuses], false))).toEqual([]) // (a flow, or a sign-in that tells no person)
    for (const was of PEOPLE_TOO) expect(how(withMay(SAVED('deny', was), 0, 'allow', []))).toEqual([was])
    const either = { any: [is(BOB), { field: '$request.kind', eq: 'agent' }] }
    expect(all(withMay(SAVED('deny', either), 0, 'allow', []), 0)).toEqual([asks('approve'), either])
    // there and back is as it was, and one that was changed meanwhile comes as it did
    const allows = SAVED('allow', is(BOB))
    const turned = withMay(allows, 0, 'deny', [allows])
    expect(sameTable(withMay(turned, 0, 'allow', [turned, allows]), allows)).toBe(true)
    expect(how(withMay(withSubject(turned, 0, { ids: [KIM] }), 0, 'allow', [turned, allows]))).toEqual([IN_PERSON])
    expect(how(withMay(SAVED('deny', is(KIM)), 0, 'allow', [SAVED('allow', is(BOB), ALSO_AI)]))).toEqual([ALSO_AI])
  })
})

describe('whose yes a line waits for', () => {
  const of = table([line('deny', [asks('approve'), is(BOB)]), OTHER])
  const list = idsOf({ resource: 'member', edge: 'account_id', only: { field: 'position', value: 'manager' }, empty: ['account_id'] })
  it('is of a list that is still to be said until one is chosen, and the line is not finished until then', () => {
    const waits = waitingFor(of, 0, { ...ONE_YES, voters: UNSAID }, ASKED)
    expect([yesIn(waits, 0), unfinishedIn(waits)]).toEqual([{ ...ONE_YES, voters: UNSAID }, [{ key: 'one', needs: ['voters'] }]])
    expect(said(waits)['may']).toEqual(['Needs a yes', '1 yes'])
    // another choice beside it does not end it, and a list does
    expect(yesIn(waitingFor(waits, 0, { ...ONE_YES, n: 2, voters: UNSAID }, ASKED), 0)).toEqual({ ...ONE_YES, n: 2, voters: UNSAID })
    const chosen = waitingFor(waits, 0, { ...ONE_YES, voters: list }, ASKED)
    expect([yesIn(chosen, 0), unfinishedIn(chosen)]).toEqual([{ ...ONE_YES, voters: list }, []])
    expect([votersIn(list), votersIn(idsOf({ resource: 'member', edge: 'account_id', empty: [] })), votersIn(UNSAID), votersIn({ values: { resource: 'member', field: 'account_id', where: { field: 'size', gt: 1 } } })]).toEqual([{ resource: 'member', edge: 'account_id', only: { field: 'position', value: 'manager' } }, { resource: 'member', edge: 'account_id' }, undefined, undefined])
  })
  it('goes with its line, with all that was counted for it alone', () => {
    const waits = waitingFor(table([line('deny', [asks('approve')]), { ...OTHER, when: { field: '$input.people', gte: 1 } }], [PEOPLE]), 0, { ...ONE_YES, voters: list }, ASKED)
    expect((literalAt(waits, '/inputs') as unknown[]).length).toBe(3)
    expect(literalAt(withoutLines(waits, ['one']), '/inputs')).toEqual([PEOPLE])
    expect(literalAt(withoutLines(waits, ['one', 'other']), '/inputs')).toEqual([])
  })
  it('is read as it was written, and another choice of it leaves nothing behind', () => {
    for (const yes of [ONE_YES, { n: 3, writer: true, ai: false }, { n: 1, writer: true, ai: true, voters: list }]) {
      const waits = waitingFor(waitingFor(of, 0, { ...ONE_YES, voters: list }, ASKED), 0, yes, ASKED)
      expect(yesIn(waits, 0), JSON.stringify(yes)).toEqual(yes)
      expect((literalAt(waits, '/inputs') as unknown[]).length).toBe('voters' in yes ? 2 : 1)
      expect(canonicalJson(withMay(waits, 0, 'deny', []))).toBe(canonicalJson(of))
    }
    // another line that reads the same count keeps it
    const both = waitingFor(waitingFor(table([line('deny', [asks('approve')]), { ...line('deny', [asks('grant')]), key: 'two' }]), 0, ONE_YES, ASKED), 1, ONE_YES, ASKED)
    const one = waitingFor(both, 0, { ...ONE_YES, writer: true }, ASKED)
    expect([yesIn(one, 0), yesIn(one, 1)]).toEqual([{ ...ONE_YES, writer: true }, ONE_YES])
    expect(yesIn(table([line('deny', [WAITS])], [{ ...VOTES, value: { count: { resource: 'approval', where: { all: [...VOTES.value.count.where.all, { field: 'reason', ne: null }] } } } }]), 0)).toBeUndefined()
  })
})

describe('a line that is made beside another', () => {
  const STEP = [asks('approve'), is(BOB), IN_PERSON, NOT_WROTE, { field: 'amount', lte: 100 }, { field: '$old.status', eq: 'new' }, { field: '$new.credit', lte: 5 }, { field: '$actor.id', ne: KIM }, { any: [{ field: '$actor.owner', eq: true }, is(BOB, KIM)] }]
  const of = table([line('allow', STEP)])
  it('sees the record for the same people, all that says who they are, and of which records is still to be said', () => {
    const { table: next } = sightBeside(of, 0, ASKED.actions, ['amount'])
    expect(rowsIn(next)[1]).toMatchObject({ when: { all: [asks('get', 'list'), is(BOB), IN_PERSON, { field: '$actor.id', ne: KIM }, STEP[8], {}] }, then: { effect: 'allow', fields: ['amount'] } })
    expect(unfinishedIn(next)).toMatchObject([{ needs: ['which'] }])
    // the same records, as far as whoever opens one can be asked that
    const some = (...more: readonly unknown[]) => sameFor(table([line('allow', [asks('approve'), is(BOB), ...more])]), 0, ASKED.names)
    expect(some(IN_PERSON, NOT_WROTE, ...STEP.slice(4, 6))).toEqual([{ field: 'amount', lte: 100 }, { field: 'status', eq: 'new' }])
    expect([some(), some(NOT_MADE), some(MADE)]).toEqual([[], [], [MADE]])
    // and where one of them cannot be asked that, they are not said to be the same
    for (const one of [{ field: '$new.credit', lte: 5 }, WROTE, { any: [{ field: 'amount', gt: 5 }, { field: 'note', eq: null }] }, BLANK]) expect(some({ field: 'amount', lte: 100 }, one), JSON.stringify(one)).toBeUndefined()
    expect(sameFor(of, 0, ASKED.names)).toBeUndefined()
    // what is somebody's own is not that of whoever says yes to it
    const owns = table([line('allow', [asks('approve'), is(BOB), MADE])])
    expect([sameFor(owns, 0, ASKED.names), sameFor(owns, 0, ASKED.names, true)]).toEqual([[MADE], undefined])
    const { table: ready } = sightBeside(table([line('allow', STEP.slice(0, 5))]), 0, ASKED.actions, undefined, undefined, [STEP[4]])
    expect([all(ready), unfinishedIn(ready)]).toEqual([[asks('get', 'list'), is(BOB), IN_PERSON, { field: 'amount', lte: 100 }], []])
    // a line that names nobody makes none for everybody, and somebody else is in person
    expect(unfinishedIn(sightBeside(table([line('allow', [asks('approve'), IN_PERSON])]), 0, ASKED.actions, undefined).table)).toMatchObject([{ needs: ['who', 'which'] }])
    expect(all(sightBeside(of, 0, ASKED.actions, undefined, KIM).table)).toEqual([asks('get', 'list'), is(KIM), IN_PERSON, {}])
  })
  it('opens no field that the line does not list, whatever the other lines show', () => {
    const few = { ...line('allow', STEP.slice(0, 5)), then: { effect: 'allow', fields: ['amount'] } }
    for (const fields of [undefined, ['amount', 'note']]) expect(rowsIn(sightBeside(table([few]), 0, ASKED.actions, fields, undefined, [STEP[4]]).table)[1]?.['then']).toEqual({ effect: 'allow', fields: ['amount'] })
  })
  it('is parted from a step that is not their own, for the same people and the same records, and each does what the one did and no more', () => {
    const both = { ...line('allow', [asks('get', 'approve', 'list', 'patch'), is(BOB), IN_PERSON, { field: 'amount', lte: 100 }]), title: 'Bob', then: { effect: 'allow', fields: ['amount'] } }
    const offer = offersOf(table([both]), 0, ASKED, false).find(({ is: sort }) => sort === 'not-own')
    expect(offer?.refused).toEqual(['get', 'list'])
    if (offer === undefined) return
    const [step, sees, ...more] = rowsIn(parted(table([both]), 0, offer).table)
    expect(step).toEqual({ ...both, when: { all: [asks('approve', 'patch'), is(BOB), IN_PERSON, { field: 'amount', lte: 100 }, NOT_WROTE] } })
    expect({ ...sees, key: '' }).toEqual({ key: '', when: { all: [asks('get', 'list'), is(BOB), IN_PERSON, { field: 'amount', lte: 100 }] }, then: both.then })
    expect(more).toEqual([])
  })
  it('lets the same people do with a yes what is held back, and nothing that is not', () => {
    const waits = table([line('deny', [asks('approve', 'grant'), is(BOB), { any: [{ field: 'amount', eq: null }, { field: 'amount', gt: 500 }] }, WAITS])], [VOTES])
    const { table: next } = throughYes(waits, 0, ['approve'], ASKED, undefined)
    expect(rowsIn(next)[1]).toMatchObject({ when: { all: [{ field: '$request.action', eq: 'approve' }, is(BOB), { any: [{ field: 'amount', eq: null }, { field: 'amount', gt: 500 }] }, IN_PERSON, NOT_WROTE] }, then: { effect: 'allow' } })
  })
})

it('a card that is not finished is one, and one that is added to a line nests no deeper than it may', () => {
  const open = { field: 'amount', lte: UNSAID }
  const of = table([line('allow', [asks('get'), open])])
  expect([piecesOf(of, 0).map(({ is: sort }: Piece) => sort), isUnsaid(open), said(of)['when']]).toEqual([['acts', 'card'], true, ['Amount ≤ …']])
  expect(isTooDeep(addCondition(of, 0, { any: [{ field: 'amount', eq: null }, open] }), 0)).toBe(false)
})
