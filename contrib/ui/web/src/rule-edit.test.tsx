// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
// A value of a rule that is changed in its sentence, in the whole app, against a service that keeps two rules, a table of values and their versions. The way of an
// owner by the keyboard, in a browser and against a real app, is e2e/choose.spec.ts.
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { toast } from 'sonner'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import golden from '../../testdata/config.golden.json'
import { standInForABrowser } from './__fixtures__/browser'
import { type Answer, type Asked, collectionOf, problemOf, serve } from './__fixtures__/service'
import { App } from './app'
import type { UIConfig } from './config'
import { dropDraftForGood, dropDraftOfOthers, keepRuleDrafts, ruleDraftOf } from './logic/drafts'
import { literalAt } from './logic/rule-edit'
import { rowsIn } from './logic/words'
import { canonicalJson, parseJson } from './sdk'

type Json = Readonly<Record<string, unknown>>
const uuid = (n: number) => `${String(n).padStart(8, '0')}-0000-4000-8000-000000000000`
const [ME, BOB, KIM, RULE, OTHER, VALUES] = [uuid(1), uuid(2), uuid(3), uuid(4), uuid(5), uuid(6)]
const [FIRST, SECOND, OF_OTHER, OF_VALUES, SAVED] = [uuid(11), uuid(12), uuid(13), uuid(14), uuid(19)]
const link = (path: string, label: string, one: string) => ({ path, label, one })
const config: UIConfig = {
  ...golden,
  user: { ...golden.user, id: ME },
  menus: [{ group: '', icon: '', system: false, links: [link('/invoices', 'Invoices', 'invoice')] }, { group: '', icon: '', system: true, links: [link('/decisions', 'Rules', 'rule'), link('/users', 'Users', 'user')] }],
  lists: [link('/decision_versions', 'Versions of the rules', 'version of a rule')],
}

beforeEach(() => {
  standInForABrowser()
  window.innerWidth = 1280
  dropDraftOfOthers('nobody') // (of the test before)
})
afterEach(() => {
  toast.dismiss()
  cleanup()
})

const row = (key: string, effect: string, when: unknown, more: object = {}) => ({ key, when, then: { effect }, ...more })
const asks = (...names: string[]) => ({ field: '$request.action', in: names })
const amount = (op: string, right: unknown) => ({ field: 'amount', [op]: right })
const permission = (rows: readonly object[], inputs: readonly object[] = []) => ({ hit: 'PRIORITY', inputs, outputs: [{ name: 'effect', values: ['deny', 'allow'] }], default: { effect: 'deny' }, rows })
const LARGE = row('over-500', 'deny', { all: [asks('approve'), amount('gt', 500)] })
const BOBS = row('bob-approves', 'allow', { all: [{ field: '$actor.id', eq: BOB }, asks('approve'), amount('lte', 100), { field: '$old.amount', lte: 100 }] })
const TABLE = permission([LARGE, BOBS, row('all-read', 'allow', asks('get', 'list'))])

const FIELDS = [{ name: 'number', type: 'string', title: true }, { name: 'amount', type: 'decimal' }, { name: 'status', type: 'string', options: ['draft', 'approved'] }]
const CATALOGUE = {
  resources: [{ name: 'invoice' }, { name: 'decision' }, { name: 'user', actor: true }],
  operations: [
    { id: 'list_invoices', name: 'list', resource: 'invoice', path: '/invoices' },
    { id: 'get_invoice', name: 'get', resource: 'invoice', path: '/invoices/{id}' },
    { id: 'create_invoice', name: 'create', resource: 'invoice', path: '/invoices', fields: FIELDS },
    { id: 'approve_invoice', name: 'approve', resource: 'invoice', path: '/invoices/{id}/approve', op: 'patch', effect: 'write', sets: 'status', to: 'approved' },
    { id: 'list_decisions', name: 'list', resource: 'decision', path: '/decisions' },
    { id: 'list_users', name: 'list', resource: 'user', path: '/users' },
  ],
}
/** What a line of the invoices may read, as the catalogue has it. */
const equal = ['eq', 'ne', 'in', 'not_in']
const ordered = ['eq', 'ne', 'gt', 'gte', 'lt', 'lte']
const readable = (name: string, kind: string, cmps: readonly string[], more: object = {}) => ({ name, kind, cmps, empty: false, ...(name.startsWith('$') ? {} : { places: ['bare', 'old', 'new'] }), ...more })
const NAMES = [
  readable('number', 'string', equal),
  readable('amount', 'decimal', ordered, { empty: true, refused: { bare: ['create'], new: ['create'] } }),
  readable('status', 'string', equal, { enum: ['draft', 'approved'] }),
  readable('created_by', 'string', equal, { empty: true }),
  readable('$actor.id', 'string', equal, { empty: true }),
  readable('$actor.owner', 'bool', equal, { empty: true }),
  readable('$request.action', 'string', equal, { enum: ['approve', 'create', 'get', 'list'] }),
]
const rule = (id: string, active: string, more: object = {}) => ({ id, version: 3, name: 'invoice', resource: 'invoice', active_version_id: active, created_at: '2026-12-01T10:00:00Z', updated_at: '2026-12-02T10:00:00Z', updated_by: ME, _controls: {}, ...more })
const version = (id: string, of: string, table: unknown, more: object = {}) => ({ id, version: 1, decision_id: of, table, created_at: `2026-12-${id === SECOND ? '03' : '02'}T10:00:00Z`, created_by: ME, created_kind: 'person', ...more })
const CREATE = { create: { method: 'POST', href: '/decision_versions', type: 'application/json' } }
const BATCH = { batch: { method: 'POST', href: '/batch', type: 'application/json' } }
const REASON = [{ name: 'reason', type: 'text', maxLength: 500 }]

interface Service {
  table?: unknown
  rules?: Json[]
  versions?: Json[]
  create?: object
  answers?: (asked: Asked) => Answer | Promise<Answer> | undefined
}

/** A service whose records a test may change while the page is open. */
function world({ table = TABLE, rules, versions, create = CREATE, answers }: Service = {}) {
  const kept = { rules: rules ?? [rule(RULE, FIRST), rule(OTHER, OF_OTHER, { resource: 'user', name: 'user' })], versions: versions ?? [version(FIRST, RULE, table), version(OF_OTHER, OTHER, permission([row('few', 'allow', { field: 'version', lt: 7 })]))] }
  const { transport, asked } = serve((a) => {
    const given = answers?.(a)
    if (given !== undefined) return given
    const document = (one: Json) => ({ body: { _links: { self: { href: a.path } }, _fields: [], _controls: {}, ...one } })
    if (a.path === '/batch') return { body: { dry_run: true, results: [{ op: 'create', status: 201, record: { warnings: [] } }] } }
    if (a.init.method === 'POST') {
      const made = version(SAVED, String(bodyOf(a)['decision_id']), bodyOf(a)['table'])
      kept.versions.push(made)
      return { ...document(made), status: 201 }
    }
    const record = [...kept.rules, ...kept.versions].find((one) => a.path === `/decisions/${String(one['id'])}` || a.path === `/decision_versions/${String(one['id'])}`)
    if (record !== undefined) return document(record)
    switch (a.path) {
      case '/':
        return { body: { _links: { item: CATALOGUE.operations.filter(({ name }) => name === 'list').map((one) => ({ name: one.resource, href: one.path })) }, _controls: BATCH } }
      case '/catalogue.json':
        if (a.query.get('view') === 'rule') return { body: { resource: a.query.get('resource'), names: a.query.get('resource') === 'invoice' ? NAMES : [] } }
        return { body: { ...CATALOGUE, operations: CATALOGUE.operations.filter(({ resource }) => [null, resource].includes(a.query.get('resource'))) } }
      case '/users':
        return collectionOf('/users', [{ name: 'name', type: 'string', title: true }], [{ id: ME, name: 'Lan' }, { id: BOB, name: 'Bob' }, { id: KIM, name: 'Kim' }])
      case '/decisions':
        return collectionOf('/decisions', [], kept.rules)
      case '/decision_versions':
        return collectionOf('/decision_versions', REASON, kept.versions.filter((one) => one['decision_id'] === a.query.get('decision_id')), undefined, create)
      default:
        return problemOf(404, 'Not Found', 'no such record', 'not_found')
    }
  })
  return { kept, asked, transport, posts: () => asked.filter(({ path, init }) => path === '/decision_versions' && init.method === 'POST').map((a): Json => ({ ...bodyOf(a), key: new Headers(a.init.headers).get('Idempotency-Key') })) }
}
const bodyOf = (a: Asked): Json => parseJson(typeof a.init.body === 'string' ? a.init.body : '{}') as Json

const show = (of: ReturnType<typeof world>, path: string, app = config) => {
  cleanup()
  window.history.replaceState(null, '', `/app${path}`)
  render(<App config={app} transport={of.transport} />)
}
/** Whether this tab keeps something of a rule that this person changed. */
const isKept = () => [RULE, OTHER, VALUES].some((id) => ruleDraftOf(config.user.mark, id) !== undefined)
const EDIT = `/decision_versions/new?decision_id=${RULE}`
const main = () => document.querySelector('[data-home]')?.textContent ?? ''
const button = (name: string | RegExp) => screen.findByRole('button', { name })
/** The line that is chosen, by a press of its name on the left. */
async function choose(name: string) {
  fireEvent.click(await within(await screen.findByRole('navigation', { name: 'The lines' })).findByRole('link', { name: new RegExp(`^${name}`) }))
  return screen.findByRole('region', { name })
}
/** Types another value in the box of one and takes it, as Enter does. */
async function change(from: HTMLElement, held: string) {
  fireEvent.click(from)
  const input = await screen.findByRole('textbox', { name: /^Instead of/ })
  fireEvent.change(input, { target: { value: held } })
  fireEvent.submit(input)
}
const press = async (name: string | RegExp) => {
  fireEvent.click(await button(name))
}

describe('a value of a rule', () => {
  it('is changed where it is pressed: of two that read alike the second alone, and nothing else of the table', async () => {
    const service = world()
    show(service, `/decisions/${RULE}`)
    fireEvent.click(await screen.findByRole('link', { name: 'Edit the rule' }))
    const line = await choose('Bob approves')
    await waitFor(() => { expect(line.textContent).toContain('Bob asks to approve an invoice whose amount is 100 or less and whose amount was 100 or less') })
    const both = within(line).getAllByRole('button', { name: 'Change 100, the amount' })
    expect(both).toHaveLength(2)
    if (both[1] !== undefined) await change(both[1], '200')
    await waitFor(() => { expect(line.textContent).toContain('is 100 or less and whose amount was 200 or less') })
    expect(main()).toContain('1 line changed, not saved')
    fireEvent.change(await screen.findByRole('textbox', { name: 'What did you change, and why?' }), { target: { value: 'Bob may do more' } })
    await press('Save as a new version')
    await waitFor(() => { expect(window.location.pathname).toBe(`/app/decision_versions/${SAVED}`) })
    const [sent] = service.posts()
    expect(canonicalJson(sent?.['table'])).toBe(canonicalJson(TABLE).replace('{"field":"$old.amount","lte":100}', '{"field":"$old.amount","lte":200}'))
    expect([sent?.['decision_id'], sent?.['reason']]).toEqual([RULE, 'Bob may do more'])
    await waitFor(() => { expect(main()).toContain('Not in force') })
    expect(isKept()).toBe(false)
  })

  it('is left as it was by Esc, with the focus on it again, and says what is wrong with what cannot be one', async () => {
    show(world(), EDIT)
    const line = await choose('Over 500')
    const value = await within(line).findByRole('button', { name: 'Change 500, the amount' })
    await change(value, 'many')
    expect(await screen.findByText(/number/i)).toBeTruthy()
    fireEvent.keyDown(screen.getByRole('textbox', { name: 'Instead of 500' }), { key: 'Escape' })
    await waitFor(() => { expect(screen.queryByRole('textbox', { name: 'Instead of 500' })).toBeNull() })
    await waitFor(() => { expect(document.activeElement).toBe(value) })
    expect(main()).toContain('Nothing changed yet')
    // (a button that does nothing now is reached all the same, and beside it stands why)
    for (const name of ['Undo', 'Save as a new version']) {
      const idle = await button(name)
      expect([idle.getAttribute('aria-disabled'), (idle as HTMLButtonElement).disabled]).toEqual(['true', false])
      expect(document.getElementById(idle.getAttribute('aria-describedby') ?? '')?.textContent).toContain('Nothing changed yet')
      fireEvent.click(idle)
    }
    expect(main()).toContain('Nothing changed yet')
  })

  it('that several lines read says so, with their names, before it is changed', async () => {
    const reads = (key: string, op: string, more: object = {}) => row(key, 'allow', { all: [asks('approve'), amount(op, { ref: '$input.limit' })] }, more)
    show(world({ table: permission([reads('a-line', 'lte'), reads('b-line', 'lt', { title: 'Dưới hạn mức' }), reads('c-line', 'gt'), LARGE], [{ name: 'limit', value: 100 }]) }), EDIT)
    const line = await choose('A line')
    fireEvent.click(await within(line).findByRole('button', { name: 'Change 100, the limit' }))
    const box = await screen.findByRole('dialog', { name: 'Instead of 100' })
    expect(document.getElementById(box.getAttribute('aria-describedby') ?? '')?.textContent).toBe('This changes 3 lines: “A line”, “Dưới hạn mức”, “C line”Nothing changes in the app until a new version is put in force.')
    fireEvent.change(screen.getByRole('textbox', { name: 'Instead of 100' }), { target: { value: '250' } })
    fireEvent.submit(screen.getByRole('textbox', { name: 'Instead of 100' }))
    await waitFor(() => { expect(main()).toContain('3 lines changed, not saved') })
  })

  it('that is somebody is chosen from the list of them, and no id is typed', async () => {
    const service = world()
    show(service, EDIT)
    const line = await choose('Bob approves')
    fireEvent.click(await within(line).findByRole('button', { name: 'Change Bob' }))
    fireEvent.click(await screen.findByRole('option', { name: 'Kim' }))
    await waitFor(() => { expect(line.textContent).toContain('Kim asks to approve') })
    await press('Save as a new version')
    await waitFor(() => { expect(service.posts()).toHaveLength(1) })
    expect(canonicalJson(service.posts()[0]?.['table'])).toBe(canonicalJson(TABLE).replace(BOB, KIM))
  })

  it('of a table of values is a text, a number or one of its list, and so is what there is when no line fits', async () => {
    const values = { hit: 'FIRST', inputs: [{ name: 'n', type: 'int' }], outputs: [{ name: 'risk', values: ['high', 'low'] }, { name: 'note', type: 'string' }], default: { risk: 'low', note: 'none' }, rows: [{ key: 'large', when: { field: '$input.n', gte: 10 }, then: { risk: 'high', note: 'look' } }] }
    const service = world({ rules: [rule(VALUES, OF_VALUES, { resource: undefined, name: 'risks' })], versions: [version(OF_VALUES, VALUES, values)] })
    const told = { ...service.kept.rules[0], _controls: { patch: { method: 'PATCH', href: `/decisions/${VALUES}`, type: 'application/merge-patch+json' } } }
    service.kept.rules[0] = told
    show(service, `/decision_versions/new?decision_id=${VALUES}`)
    const line = await choose('Large')
    await change(await within(line).findByRole('button', { name: 'Change “look”, the note' }), 'look twice')
    await change(await within(line).findByRole('button', { name: 'Change 10, the n' }), '20')
    fireEvent.click(await screen.findByRole('link', { name: /^When no line fits/ }))
    const rest = await screen.findByRole('region', { name: 'What it gives when no line fits' })
    fireEvent.click(await within(rest).findByRole('button', { name: 'Change “low”, the risk' }))
    const box = await screen.findByRole('combobox', { name: 'Instead of “low”' })
    fireEvent.change(box, { target: { value: 'high' } })
    fireEvent.submit(box)
    await waitFor(() => { expect(rest.textContent).toContain('risk is “high”') })
    await press('Save as a new version')
    await waitFor(() => { expect(service.posts()).toHaveLength(1) })
    expect(canonicalJson(service.posts()[0]?.['table'])).toBe(canonicalJson({ ...values, default: { risk: 'high', note: 'none' }, rows: [{ key: 'large', when: { field: '$input.n', gte: 20 }, then: { risk: 'high', note: 'look twice' } }] }))
  })

  it('that a line says twice opens the box that was pressed, and one alone after the page was loaded anew', async () => {
    const mine = { field: '$input.mine', gte: 1 }
    const teams = { name: 'mine', value: { count: { resource: 'team', where: { all: [{ field: 'created_by', eq: { ref: '$actor.id' } }, { field: 'size', gt: 3 }] } } } }
    const service = world({ table: permission([row('either', 'allow', { any: [{ all: [mine, amount('gt', 5)] }, { all: [mine, amount('lt', 2)] }] })], [teams]) })
    show(service, EDIT)
    const line = await choose('Either')
    const both = await within(line).findAllByRole('button', { name: 'Change 3, the size' })
    expect(both).toHaveLength(2)
    fireEvent.click(both[1] ?? line)
    fireEvent.change(await screen.findByRole('textbox', { name: 'Instead of 3' }), { target: { value: '4' } })
    expect(both.map((one) => one.getAttribute('aria-expanded'))).toEqual(['false', 'true'])
    show(service, EDIT)
    expect((await screen.findByRole<HTMLInputElement>('textbox', { name: 'Instead of 3' })).value).toBe('4')
    expect(screen.getAllByRole('button', { name: 'Change 3, the size', hidden: true }).map((one) => one.getAttribute('aria-expanded'))).toEqual(['true', 'false', 'false']) // (and in what the rule counts, below)
    fireEvent.submit(screen.getByRole('textbox', { name: 'Instead of 3' }))
    await waitFor(() => { expect(main()).toContain('1 line changed') })
    expect(main().split('is above 4')).toHaveLength(8) // (twice in the list, twice in the sentence of the line, twice in its condition, and in what the rule counts)
  })

  it('has its last change taken back, and all of them', async () => {
    show(world(), EDIT)
    const line = await choose('Over 500')
    await change(await within(line).findByRole('button', { name: /^Change 500/ }), '600')
    await change(await within(line).findByRole('button', { name: /^Change 600/ }), '700')
    await press('Undo')
    await waitFor(() => { expect(line.textContent).toContain('above 600') })
    await press('Back to what is in force')
    await waitFor(() => { expect(main()).toContain('Nothing changed yet') })
    expect(line.textContent).toContain('above 500')
    expect(isKept()).toBe(false)
  })
})

describe('a line', () => {
  const toggle = (group: string, name: string) => within(screen.getByRole('group', { name: group })).getByRole('button', { name })
  const pressed = (group: string) => within(screen.getByRole('group', { name: group })).getAllByRole('button', { pressed: true }).map((one) => one.textContent)
  const rowsNow = () => (parseJson(ruleDraftOf(config.user.mark, RULE)?.table ?? '{}') as { rows: Json[] }).rows

  it('loses one of its actions and keeps the others, and never the last one; anything is said with what it takes in', async () => {
    const service = world()
    show(service, EDIT)
    const line = await choose('All read')
    expect(pressed('What they do')).toEqual(['Open', 'List'])
    fireEvent.click(toggle('What they do', 'List'))
    await waitFor(() => { expect(line.textContent).toContain('somebody asks to open an invoice') })
    expect(rowsNow()).toEqual([LARGE, BOBS, row('all-read', 'allow', asks('get'))])
    const last = toggle('What they do', 'Open')
    expect(last.getAttribute('aria-disabled')).toBe('true')
    expect(document.getElementById(last.getAttribute('aria-describedby') ?? '')?.textContent).toMatch(/^One has to stay/)
    fireEvent.click(last)
    expect(pressed('What they do')).toEqual(['Open'])
    fireEvent.click(toggle('What they do', 'Anything'))
    await waitFor(() => { expect(line.textContent).toContain('Also Approve, and any step that the app gets later.') })
    expect(line.textContent).toContain('Always, for everybody who signs in.')
    expect(rowsNow()[2]).toEqual({ key: 'all-read', then: { effect: 'allow' } })
  })

  it('is told what its actions cannot read, and an action that its conditions cannot be read with is not offered', async () => {
    show(world(), EDIT)
    await choose('Bob approves')
    const create = toggle('What they do', 'Create')
    expect(create.getAttribute('aria-disabled')).toBe('true')
    expect(document.getElementById(create.getAttribute('aria-describedby') ?? '')?.textContent).toContain('“Amount”')
    await choose('All read')
    fireEvent.click(toggle('What they do', 'Create'))
    await press('Add a condition')
    const names = within(await screen.findByRole('dialog', { name: 'When “All read” counts' })).getByRole('region', { name: 'What it may read' })
    const [amounts, before] = within(names).getAllByRole('button', { name: /^Amount/ })
    expect([amounts?.getAttribute('aria-disabled'), amounts?.textContent, before?.getAttribute('aria-disabled')]).toEqual(['true', 'AmountamountNot in a line about create.', 'false'])
  })

  it.each([
    ['a not', { not: { field: '$request.action', eq: 'approve' } }],
    ['a group', { any: [asks('approve'), amount('gt', 5)] }],
    ['two places', { all: [asks('approve', 'get'), asks('get')] }],
  ])('that names its actions in %s has them among its conditions, and no buttons for them', async (_, when) => {
    show(world({ table: permission([row('strange', 'allow', when)]) }), EDIT)
    const line = await choose('Strange')
    expect(screen.queryByRole('group', { name: 'What they do' })).toBeNull()
    expect(line.textContent).toContain('Its conditions say which.')
    expect(within(within(line).getByRole('list', { name: 'When' })).getAllByRole('listitem').length).toBeGreaterThan(0)
    expect(isKept()).toBe(false)
  })

  it('refuses in the place of allowing, says what that means, and what of it goes with that', async () => {
    const service = world({ table: permission([{ ...row('some', 'allow', asks('get')), then: { effect: 'allow', fields: ['number'] } }]) })
    show(service, EDIT)
    const line = await choose('Some')
    expect(line.textContent).toContain('what this one says of them goes when it refuses')
    fireEvent.click(toggle('What it does', 'Refuses'))
    await waitFor(() => { expect(line.textContent).toContain('A refusal wins over every line that allows.') })
    expect(rowsNow()).toEqual([row('some', 'deny', asks('get'))])
    expect(screen.queryByRole('group', { name: 'Which fields' })).toBeNull()
  })

  it('keeps every field when it leaves “Every field”, and says what one that is taken out means', async () => {
    show(world(), EDIT)
    const line = await choose('All read')
    fireEvent.click(toggle('Which fields', 'Only these'))
    await waitFor(() => { expect(pressed('Only these')).toEqual(['Number', 'Amount', 'Status', 'Maker', 'Last writer']) })
    fireEvent.click(toggle('Only these', 'Amount'))
    await waitFor(() => { expect(line.textContent).toContain('By this line they do not see what is left out, and do not change it.') })
    expect(rowsNow()[2]?.['then']).toEqual({ effect: 'allow', fields: ['number', 'status', 'created_by', 'updated_by'] })
    fireEvent.click(toggle('Which fields', 'Every field'))
    await waitFor(() => { expect(rowsNow()[2]?.['then']).toEqual({ effect: 'allow' }) })
  })

  it('that refuses for a moment allows again just what it allowed', async () => {
    const some = { ...row('some', 'allow', asks('get')), then: { effect: 'allow', fields: ['number'] }, anonymous: true }
    show(world({ table: permission([some, LARGE]) }), EDIT)
    await choose('Some')
    fireEvent.click(toggle('What it does', 'Refuses'))
    await waitFor(() => { expect(rowsNow()[0]).toEqual(row('some', 'deny', asks('get'))) })
    fireEvent.click(toggle('What it does', 'Allows'))
    await waitFor(() => { expect(pressed('Only these')).toEqual(['Number']) })
    expect(isKept()).toBe(false)
  })

  const ask = () => screen.findByRole('dialog', { name: 'Add a line' })
  const soFar = (box: HTMLElement) => within(box).getByRole('region', { name: 'What it says so far' }).textContent
  const tick = (box: HTMLElement, name: string | RegExp) => { fireEvent.click(within(box).getByRole('radio', { name })) }
  const on = (box: HTMLElement, name: string) => { fireEvent.click(within(box).getByRole('button', { name })) }
  async function pick(box: HTMLElement, label: string, name: string) {
    fireEvent.keyDown(within(box).getByRole('combobox', { name: label }), { key: 'ArrowDown' })
    fireEvent.click(await screen.findByRole('option', { name }))
  }

  it('for a flow cannot wait for somebody’s yes, which no step of one ever brings: chosen before, it becomes a refusal', async () => {
    const LATE = uuid(41)
    const OF_FLOW = row('late', 'allow', { all: [asks('approve'), { field: '$actor.id', eq: LATE }] })
    const service = world({ table: permission([LARGE, BOBS, OF_FLOW]), answers: (a) => (a.path === '/catalogue.json' && a.query.get('view') === 'compact' ? { body: { resources: [...CATALOGUE.resources, { name: 'flow', actor: true }], operations: [...CATALOGUE.operations, { id: 'list_flows', name: 'list', resource: 'flow', path: '/flows' }] } } : a.path === '/flows' ? collectionOf('/flows', [{ name: 'title', type: 'string', title: true }], [{ id: LATE, title: 'Late invoices' }]) : undefined) })
    show(service, EDIT, { ...config, menus: [...config.menus, { group: '', icon: '', system: true, links: [link('/flows', 'Flows', 'flow')] }] })
    await choose('Bob approves')
    await press('Add a line')
    const box = await ask()
    const yes = () => within(box).queryByRole('radio', { name: /^Only with somebody’s yes/ })
    const may = (name: RegExp) => within(box).getByRole('radio', { name }).getAttribute('aria-checked')
    tick(box, /^Only with somebody’s yes/)
    on(box, 'Approve')
    tick(box, 'A flow, by name')
    await pick(box, 'Which flow', 'Late invoices')
    expect([yes(), may(/^They may not/), may(/^They may(?! not)/)]).toEqual([null, 'true', 'false'])
    await waitFor(() => { expect(soFar(box)).toMatch(/^Refused when/) })
    on(box, 'Put it in the rule')
    await waitFor(() => { expect(rowsNow().at(-1)).toMatchObject({ when: { all: [{ field: '$request.action', eq: 'approve' }, { field: '$actor.id', eq: LATE }] }, then: { effect: 'deny' } }) })
    expect(JSON.stringify(rowsNow().at(-1))).not.toContain('approval_request')
    // a line that is made beside one of a flow is for that flow, and has no such answer either
    fireEvent.click(within(await choose('Late')).getByRole('button', { name: 'Let them see it too' }))
    const beside = await ask()
    await waitFor(() => { expect(within(beside).getByRole('radio', { name: 'A flow, by name' }).getAttribute('aria-checked')).toBe('true') })
    expect(within(beside).queryByRole('radio', { name: /^Only with somebody’s yes/ })).toBeNull()
  })

  it('is made from questions, with a sentence of its own words that grows: somebody, a step, up to an amount, and the record they have to see', async () => {
    const service = world()
    show(service, EDIT)
    await choose('Bob approves')
    await press('Add a line')
    const box = await ask()
    expect(soFar(box)).toBe('Allowed whenIt is still to be said who it is for. It is still to be said what they do.')
    tick(box, 'Somebody, by name')
    await pick(box, 'The value', 'Kim')
    await waitFor(() => { expect(soFar(box)).toContain('The one who asks is Kim'.slice(4)) })
    on(box, 'Approve')
    // the step is not of what they wrote themselves, in person, and the record is opened with it: a line beside it, for nobody can be told who wrote one that is only opened
    await waitFor(() => { expect(soFar(box)).toContain('Kim, in person and not through an AI, asks to approve an invoice that they did not make') })
    expect(soFar(box)).toContain('Kim, in person and not through an AI, asks to read an invoice')
    expect(within(box).getByRole('button', { name: 'Not what they made themselves' }).getAttribute('aria-pressed')).toBe('true')
    fireEvent.change(within(box).getByRole('textbox', { name: 'Amount up to' }), { target: { value: 'much' } })
    on(box, 'Put the 2 lines in the rule')
    expect(await within(box).findByText('A number above cannot be read. Change it, or empty it.')).toBeTruthy()
    fireEvent.change(within(box).getByRole('textbox', { name: 'Amount up to' }), { target: { value: '100' } })
    fireEvent.change(within(box).getByRole('textbox', { name: 'What this line is called' }), { target: { value: 'Kim approves' } })
    await waitFor(() => { expect(soFar(box)).toContain('that they did not make, whose amount is 100 or less') })
    // it is there again after the page was loaded anew
    show(service, EDIT)
    const again = await ask()
    await waitFor(() => { expect(soFar(again)).toContain('Kim, in person') })
    on(again, 'Put the 2 lines in the rule')
    const line = await screen.findByRole('region', { name: 'Kim approves' })
    expect(line.textContent).not.toContain('finds no line')
    const [step, sees] = rowsNow().slice(-2)
    const kim = [{ field: '$request.kind', eq: 'person' }, { field: '$actor.id', eq: KIM }]
    expect(step).toMatchObject({ title: 'Kim approves', when: { all: [{ field: '$request.action', eq: 'approve' }, ...kim, { field: 'created_by', ne: { ref: '$actor.id' } }, amount('lte', 100)] }, then: { effect: 'allow' } })
    expect(sees).toMatchObject({ title: 'Kim sees up to 100', when: { all: [asks('get', 'list'), ...kim, amount('lte', 100)] }, then: { effect: 'allow' } })
    await press('Undo')
    await waitFor(() => { expect(main()).toContain('Nothing changed yet') })
  })

  it('whose answers may wait is not finished, says what is open, and is neither saved, checked nor tried', async () => {
    const evaluate = { evaluate: { method: 'POST', href: `/decisions/${RULE}/evaluate`, type: 'application/json' } }
    const service = world({ rules: [rule(RULE, FIRST, { _controls: evaluate }), rule(OTHER, OF_OTHER, { resource: 'user', name: 'user' })] })
    show(service, EDIT)
    await choose('Bob approves')
    await press('Add a line')
    on(await ask(), 'Put it in the rule')
    let line = await screen.findByRole('region', { name: 'A line without a name' })
    expect(line.textContent).toContain('Nothing yet: this line is not finished')
    expect(line.textContent).toContain('Choose what they do.')
    expect(line.textContent).not.toContain('everybody')
    expect(line.textContent).not.toMatch(/line.[a-z]{6}(?=What)/i)
    const save = await button('Save as a new version')
    expect(save.getAttribute('aria-disabled')).toBe('true')
    expect(document.getElementById(save.getAttribute('aria-describedby') ?? '')?.textContent).toContain('“A line without a name” is not finished, so nothing can be saved')
    fireEvent.click(save)
    await press('Check')
    const open = 'It is still to be said who it is for. It is still to be said what they do.'
    expect(await screen.findByText(open)).toBeTruthy()
    expect([...service.posts(), ...service.asked.filter(({ path }) => path === '/batch')]).toEqual([])
    // and it is not tried: the page of the trial says why, and asks nothing
    fireEvent.click(await screen.findByRole('link', { name: 'Try it as…' }))
    expect(await screen.findByText(open)).toBeTruthy()
    expect(document.body.textContent).toContain('“A line without a name”: It is still')
    expect(service.asked.filter(({ path }) => path.endsWith('/evaluate'))).toEqual([])
    fireEvent.click(await screen.findByRole('link', { name: 'Back' }))
    line = await screen.findByRole('region', { name: 'A line without a name' })
    // what they do alone is not enough: it would be for everybody
    fireEvent.click(toggle('What they do', 'Open'))
    await waitFor(() => { expect(pressed('What they do')).toEqual(['Open']) })
    expect((await button('Save as a new version')).getAttribute('aria-disabled')).toBe('true')
    fireEvent.click(within(line).getByRole('button', { name: 'Change: Nobody yet' }))
    const again = await screen.findByRole('dialog', { name: 'When “A line without a name” counts' })
    fireEvent.keyDown(within(again).getByRole('combobox', { name: 'The value' }), { key: 'ArrowDown' })
    fireEvent.click(await screen.findByRole('option', { name: 'Kim' }))
    fireEvent.click(within(again).getByRole('button', { name: 'Put it in the line' }))
    await waitFor(() => { expect(line.textContent).toContain('Kim asks to open an invoice') })
    await press('Save as a new version')
    await waitFor(() => { expect(service.posts()).toHaveLength(1) })
    const [sent] = service.posts() as { table: { rows: Json[] } }[]
    expect(sent?.table.rows.at(-1)).toMatchObject({ title: 'Kim sees', when: { all: [asks('get'), { field: '$actor.id', eq: KIM }] }, then: { effect: 'allow' } })
  })

  it('whose records are said in the box opens it, and is not of all of them when the box is left', async () => {
    show(world(), EDIT)
    await choose('Bob approves')
    await press('Add a line')
    const box = await ask()
    tick(box, 'The owners of the app')
    on(box, 'Create')
    tick(box, 'Others: I say it in the box')
    await waitFor(() => { expect(soFar(box)).toContain('It is still to be said which records it is about.') })
    on(box, 'Put it in the rule')
    const open = await screen.findByRole('dialog', { name: 'When “A line without a name” counts' })
    expect(within(open).getByText('Choose what is compared.')).toBeTruthy()
    fireEvent.click(within(open).getByRole('button', { name: 'Leave it' }))
    await waitFor(() => { expect(screen.queryByRole('dialog')).toBeNull() }) // (nothing was said in it, so nothing is asked)
    const line = await screen.findByRole('region', { name: 'A line without a name' })
    expect(line.textContent).toContain('This line is not finished')
    expect(within(line).getByRole('button', { name: 'Change: Which records: still to be said' })).toBeTruthy()
    expect((await button('Save as a new version')).getAttribute('aria-disabled')).toBe('true')
  })

  it('asks before its answers go, and a refusal is never narrowed for the sake of its sentence', async () => {
    show(world(), EDIT)
    await choose('Bob approves')
    await press('Add a line')
    const box = await ask()
    tick(box, 'Everybody who signs in')
    on(box, 'Approve')
    await waitFor(() => { expect(soFar(box)).toContain('that they did not make') })
    tick(box, 'They may not')
    // no record is left out of it, and nobody is kept from seeing one
    await waitFor(() => { expect(soFar(box)).toBe('Refused whenSomebody asks to approve an invoice'.replace('S', 's')) })
    expect(within(box).queryByRole('button', { name: 'In person alone' })).toBeNull()
    expect(within(box).getByRole('radio', { name: 'Everybody, an owner too' })).toBeTruthy()
    fireEvent.keyDown(box, { key: 'Escape' })
    const question = await screen.findByRole('alertdialog')
    await waitFor(() => { expect(within(question).getByRole('button', { name: 'Leave it' }).getAttribute('aria-disabled')).toBe('false') })
    fireEvent.click(within(question).getByRole('button', { name: 'Leave it' }))
    await waitFor(() => { expect(screen.queryByRole('dialog')).toBeNull() })
    expect(isKept()).toBe(false)
  })

  it('that lets somebody take a step on what no line lets them see says so, and lets them see it too', async () => {
    const step = { field: '$old.status', eq: 'draft' }
    show(world({ table: permission([row('bobs', 'allow', { all: [asks('approve'), { field: '$actor.id', eq: BOB }, step, amount('lte', 100)] }), row('few', 'allow', { all: [asks('get', 'list'), { field: '$actor.id', eq: BOB }, amount('lte', 50)] }), row('kims', 'allow', { all: [asks('approve'), { field: '$actor.id', eq: KIM }, amount('lte', 40)] }), row('kim-sees', 'allow', { all: [asks('get'), { field: '$actor.id', in: [BOB, KIM] }, { field: '$request.kind', in: ['person', 'agent'] }, amount('lte', 40)] })]) }), EDIT)
    expect((await choose('Kims')).textContent).not.toContain('has to see')
    expect((await choose('Bobs')).textContent).toContain('Whoever does this has to see the invoice. This page finds no line that lets them.')
    await press('Let them see it too')
    // the line stands above the questions, whose answers are who and seeing it, and nothing else of it
    const box = await ask()
    expect(within(box).getByRole('region', { name: 'The line it is for' }).textContent).toContain('whose status was Draft and whose amount is 100 or less')
    expect(soFar(box)).toBe('Allowed whenBob asks to read an invoiceIt is still to be said which records it is about. Something of its conditions is still to be said.')
    expect(within(box).getAllByRole('radio', { checked: true }).map((one) => one.closest('label')?.textContent ?? one.getAttribute('aria-label') ?? one.textContent)).toHaveLength(2)
    on(box, 'Put it in the rule')
    expect(await within(box).findByText('Something is still open. Say which records it is about, and up to how much.')).toBeTruthy()
    tick(box, 'All of them')
    on(box, 'Put it in the rule')
    expect(await within(box).findByText('Something is still open. Say which records it is about, and up to how much.')).toBeTruthy()
    on(box, 'No limit')
    on(box, 'Put it in the rule')
    await screen.findByRole('region', { name: 'Bob sees' })
    expect(rowsNow().at(-1)).toMatchObject({ title: 'Bob sees', when: { all: [asks('get', 'list'), { field: '$actor.id', eq: BOB }] } })
    expect((await choose('Bobs')).textContent).not.toContain('has to see')
  })

  it('that is made ready in two rules is kept in both or in none', () => {
    const draft = (table: string) => ({ from: FIRST, inForce: FIRST, table, reason: '' })
    expect(keepRuleDrafts('lan', new Map([['one', draft('{"rows":[]}')]]))).toBe(true)
    const full = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new DOMException('full', 'QuotaExceededError') })
    expect(keepRuleDrafts('lan', new Map([['one', draft('{"rows":[1]}')], ['two', draft('{}')]]))).toBe(false)
    full.mockRestore()
    expect([ruleDraftOf('lan', 'one')?.table, ruleDraftOf('lan', 'two')]).toEqual(['{"rows":[]}', undefined])
  })

  it('has a name of the page that goes with what is changed in it, and “Changed” where the page has none', async () => {
    const sees = { ...row('bobs', 'allow', { all: [asks('get'), { field: '$actor.id', eq: BOB }, amount('lte', 100)] }), title: 'Bob sees up to 100' }
    show(world({ table: permission([sees]) }), EDIT)
    await choose('Bob sees up to 100')
    await waitFor(() => { expect(document.body.textContent).toContain('Bob asks') })
    fireEvent.click(toggle('What it does', 'Refuses'))
    await waitFor(() => { expect(rowsNow()[0]?.['title']).toBe('Bob: may not open up to 100') })
    await press('Undo')
    await waitFor(() => { expect(screen.getByRole('region', { name: 'Bob sees up to 100' })).toBeTruthy() })
    expect(isKept()).toBe(false)
  })

  it('that says nobody any more is for everybody who signs in, and says so', async () => {
    show(world(), EDIT)
    const line = await choose('Bob approves')
    expect(line.textContent).not.toContain('verybody who signs in')
    fireEvent.click(within(line).getByRole('button', { name: 'Take this condition away: the one who asks is Bob' }))
    await waitFor(() => { expect(line.textContent).toContain('Everybody who signs in.') })
  })

  it('whose step writes the field that it compares is told that it never holds, and compares it before the change', async () => {
    const isDraft = { field: 'status', eq: 'draft' }
    show(world({ table: permission([row('one', 'allow', { all: [asks('approve'), isDraft] }), row('two', 'allow', { all: [asks('approve', 'get'), isDraft] }), row('three', 'deny', { all: [asks('approve'), isDraft] })]) }), EDIT)
    const never = 'Approve makes the status Approved, and a line has to be so before and after it: this is never so.'
    expect((await choose('Three')).textContent).not.toContain(never)
    const two = await choose('Two')
    expect(two.textContent).toContain(`${never}Give Approve a line of its own.`)
    expect(within(two).queryByRole('button', { name: 'Compare it before the change' })).toBeNull()
    const one = await choose('One')
    expect(one.textContent).toContain(never)
    fireEvent.click(within(one).getByRole('button', { name: 'Compare it before the change' }))
    await waitFor(() => { expect(one.textContent).toContain('its status was Draft') })
    expect(one.textContent).not.toContain(never)
    expect(rowsNow()[0]?.['when']).toEqual({ all: [asks('approve'), { field: '$old.status', eq: 'draft' }] })
  })

  it('has its key in small only where that says something, and never one that the page made', async () => {
    show(world({ table: permission([row('owners', 'allow', asks('get'), { title: 'Owners' }), row('line-krxcmj', 'allow', asks('list'), { title: 'Helpers' }), row('line-bcdfgh', 'allow', asks('approve')), row('small', 'allow', asks('create'), { title: 'Up to 100' })]) }), EDIT)
    await choose('Owners')
    const names = within(screen.getByRole('navigation', { name: 'The lines' })).getAllByRole('link').map((one) => one.querySelector('.font-medium')?.textContent)
    expect(names).toEqual(['Owners', 'Helpers', 'A line without a name', 'Up to 100Small'])
  })

  it('that is taken away is followed by the one that stood behind it, and Undo has it chosen again', async () => {
    show(world({ table: permission([row('a', 'allow', asks('get')), row('b', 'allow', asks('get')), row('c', 'allow', asks('get'))]) }), EDIT)
    await choose('B')
    await press('Take this line away')
    expect(await screen.findByRole('region', { name: 'C' })).toBeTruthy()
    await press('Take this line away')
    expect(await screen.findByRole('region', { name: 'A' })).toBeTruthy()
    fireEvent.click(within((await screen.findByText('“C” was taken away.')).closest<HTMLElement>('output') ?? document.body).getByRole('button', { name: 'Undo' }))
    expect(await screen.findByRole('region', { name: 'C' })).toBeTruthy()
  })

  it('is copied under a neutral key, and taken away without a question, with the way back beside it', async () => {
    show(world(), EDIT)
    await choose('Bob approves')
    await press('Copy this line')
    await screen.findByRole('region', { name: 'Bob approves (copy)' })
    const [, , copy] = rowsNow()
    expect(copy).toEqual({ ...BOBS, key: copy?.['key'], title: 'Bob approves (copy)' })
    expect(copy?.['key']).toMatch(/^line-[a-z]{6}$/)
    await choose('Over 500')
    await press('Take this line away')
    const told = await screen.findByText('“Over 500” was taken away.')
    expect(rowsNow().map((one) => one['key'])).toEqual(['bob-approves', copy?.['key'], 'all-read'])
    expect(screen.queryByRole('alertdialog')).toBeNull()
    fireEvent.click(within(told.closest<HTMLElement>('output') ?? document.body).getByRole('button', { name: 'Undo' }))
    await waitFor(() => { expect(rowsNow()[0]?.['key']).toBe('over-500') })
    expect(screen.queryByText('“Over 500” was taken away.')).toBeNull()
  })

  it('that opens nothing says so where it stands, with the line that is why', async () => {
    show(world({ answers: (a) => (a.path === '/batch' ? { body: { dry_run: true, results: [{ op: 'create', status: 201, record: { warnings: [{ code: 'row_idle', field: '/rows/2', detail: 'x', by: ['over-500'] }] } }] } } : undefined) }), EDIT)
    await choose('All read')
    await press('Check')
    await waitFor(() => { expect(screen.getByRole('region', { name: 'All read' }).textContent).toContain('“All read” opens nothing: “Over 500” refuses it.') })
    expect((await choose('Bob approves')).textContent).not.toContain('opens nothing')
  })

  it('that waits for a yes says what cannot be told, where the two other rules cannot be read, and that the pages ask for a yes to steps alone', async () => {
    const votes = { name: 'votes', value: { count: { resource: 'approval', where: { all: [{ field: 'approval_request_id', eq: { ref: '$request.approval_request' } }, { field: 'verdict', eq: 'approve' }, { field: 'by_author', eq: false }, { field: 'created_kind', eq: 'person' }] } } } }
    const waits = (action: string) => ({ all: [asks(action), amount('gt', 500), { any: [{ field: '$request.approval_request', eq: null }, { field: '$input.votes', lt: 2 }] }] })
    show(world({ table: permission([row('large', 'deny', waits('approve')), row('made', 'deny', waits('create')), row('noes', 'deny', { all: [asks('approve'), { field: '$input.noes', gte: 1 }] })], [votes, { name: 'noes', value: { count: { resource: 'approval', where: { all: [{ field: 'approval_request_id', eq: { ref: '$request.approval_request' } }, { field: 'verdict', eq: 'reject' }] } } } }]) }), EDIT)
    const line = await choose('Large')
    expect(line.textContent).toContain('until 2 other people have said yes')
    await waitFor(() => { expect(line.textContent).toContain('Who may ask for this yes cannot be told: that rule could not be read. Who may give it cannot be told: that rule could not be read. Is it somebody else too?') })
    expect(line.textContent).toContain('A no does not hold it back: what counts is the number of yeses.')
    expect(line.textContent).not.toContain('and to nothing else')
    expect((await choose('Made')).textContent).toContain('The page of a record can ask others for a yes to a step or a delete, and to nothing else.')
    const noes = await choose('Noes')
    expect(noes.textContent).not.toContain('others have said yes')
    expect(within(screen.getByRole('navigation', { name: 'The lines' })).getByRole('heading', { name: 'Refused when' }).parentElement?.textContent).toContain('Noes')
  })

  it('of a table of values has none of this', async () => {
    const values = { hit: 'FIRST', inputs: [{ name: 'n', type: 'int' }], outputs: [{ name: 'fee', type: 'int' }], rows: [{ key: 'large', when: { field: '$input.n', gte: 10 }, then: { fee: 1 } }] }
    show(world({ rules: [rule(VALUES, OF_VALUES, { resource: undefined, name: 'fees', _controls: { patch: { method: 'PATCH', href: `/decisions/${VALUES}`, type: 'application/merge-patch+json' } } })], versions: [version(OF_VALUES, VALUES, values)] }), `/decision_versions/new?decision_id=${VALUES}`)
    const line = await choose('Large')
    expect(within(line).getByRole('button', { name: 'Change 10, the n' })).toBeTruthy()
    for (const name of ['Add a condition', 'Copy this line', 'Take this line away', 'Allows']) expect(screen.queryByRole('button', { name })).toBeNull()
  })
})

describe('the box of the conditions', () => {
  const box = (name: string) => screen.findByRole('dialog', { name: `When “${name}” counts` })
  const EVALUATE = { evaluate: { method: 'POST', href: `/decisions/${RULE}/evaluate`, type: 'application/json' } }
  const STRANGE = { all: [asks('approve'), { any: [{ not: { all: [amount('gt', 1), { field: 'status', eq: 'draft' }] } }, amount('sounds_like', 5)] }, { field: '$input.old', gte: 1 }] }
  const OLD = { name: 'old', value: { count: { resource: 'invoice', where: { field: 'created_by', eq: { ref: '$actor.id' } } } } }

  it('puts back what was not touched as it was, whatever it has no boxes for, and shows that as it is written', async () => {
    const service = world({ table: permission([row('strange', 'allow', STRANGE)], [OLD]) })
    show(service, EDIT)
    const line = await choose('Strange')
    const [first] = within(line).getAllByRole('button', { name: /^Change: / })
    fireEvent.click(first ?? line)
    const open = await box('Strange')
    expect(open.textContent).toContain('it is not so that')
    expect(open.textContent).toContain('sounds_like')
    expect(within(open).getAllByText('The page has no boxes for this one. It stays as it is written, or you take it away.')).toHaveLength(2)
    fireEvent.click(within(open).getByRole('button', { name: 'Put it in the line' }))
    await waitFor(() => { expect(screen.queryByRole('dialog')).toBeNull() })
    expect(main()).toContain('Nothing changed yet')
    // what stands beside it is changed, and it stays to the letter
    fireEvent.click(within(line).getByRole('button', { name: /^Change: (?!it is not|either)/ }))
    const again = await box('Strange')
    fireEvent.change(within(again).getByRole('textbox', { name: 'The value' }), { target: { value: '3' } })
    fireEvent.click(within(again).getByRole('button', { name: 'Put it in the line' }))
    await press('Save as a new version')
    await waitFor(() => { expect(service.posts()).toHaveLength(1) })
    expect(canonicalJson(service.posts()[0]?.['table'])).toBe(canonicalJson(permission([row('strange', 'allow', STRANGE)], [OLD])).replace('"field":"$input.old","gte":1', '"field":"$input.old","gte":3'))
  })

  it('is there again after the page was loaded anew, with what was changed in it, and Esc asks before that goes', async () => {
    const service = world()
    show(service, EDIT)
    await choose('All read')
    await press('Add a condition')
    const open = await box('All read')
    fireEvent.click(within(open).getByRole('button', { name: /^Whether they are an owner/ }))
    await waitFor(() => { expect(open.textContent).toContain('the one who asks is an owner of the app') })
    show(service, EDIT)
    const again = await box('All read')
    expect(again.textContent).toContain('the one who asks is an owner of the app')
    fireEvent.keyDown(again, { key: 'Escape' })
    const question = await screen.findByRole('alertdialog')
    expect(question.textContent).toContain('Leave what you have changed here?')
    await waitFor(() => { expect(within(question).getByRole('button', { name: 'Leave it' }).getAttribute('aria-disabled')).toBe('false') })
    fireEvent.click(within(question).getByRole('button', { name: 'Leave it' }))
    await waitFor(() => { expect(screen.queryByRole('dialog')).toBeNull() })
    expect(main()).toContain('Nothing changed yet')
    expect(isKept()).toBe(false)
  })

  it('takes nothing that is not finished, and leads to it', async () => {
    show(world(), EDIT)
    await choose('All read')
    await press('Add a condition')
    const open = await box('All read')
    fireEvent.change(within(open).getByRole('combobox', { name: 'What is compared' }), { target: { value: 'amount' } })
    fireEvent.change(await within(open).findByRole('textbox', { name: 'The value' }), { target: { value: 'many' } })
    fireEvent.click(within(open).getByRole('button', { name: 'Put it in the line' }))
    expect(await within(open).findByText('This condition is not finished. Finish it, or take it away.')).toBeTruthy()
    expect(isKept()).toBe(true)
    fireEvent.change(within(open).getByRole('textbox', { name: 'The value' }), { target: { value: '1,250.50' } })
    fireEvent.change(within(open).getByRole('combobox', { name: 'How it is compared' }), { target: { value: '2' } })
    expect(open.textContent).toContain('its amount is 1,250.5 or less')
    expect(open.textContent).toContain('Where its amount is empty, this is not so.')
    fireEvent.click(within(open).getByRole('button', { name: 'Put it in the line' }))
    await waitFor(() => { expect(main()).toContain('somebody asks to read an invoice whose amount is 1,250.5 or less') })
  })

  it('says one number for one condition: while it is open its value is in its box alone', async () => {
    show(world(), EDIT)
    const line = await choose('Over 500')
    fireEvent.click(within(line).getByRole('button', { name: /^Change: its amount/ }))
    const open = await box('Over 500')
    expect(within(open).queryByRole('button', { name: 'Change 500, the amount' })).toBeNull()
    fireEvent.change(within(open).getByRole('textbox', { name: 'The value' }), { target: { value: '700' } })
    expect(open.textContent).toContain('its amount is above 700')
    fireEvent.click(within(open).getByRole('button', { name: /^Done: / }))
    expect(within(open).getByRole('button', { name: 'Change 700, the amount' })).toBeTruthy()
  })

  it('takes back its own changes one by one, a number that is typed as one, and the second press of a double one takes nothing', async () => {
    show(world(), EDIT)
    const line = await choose('Bob approves')
    fireEvent.click(within(line).getAllByRole('button', { name: /^Change: its amount/ })[0] ?? line)
    const open = await box('Bob approves')
    const undo = within(open).getByRole('button', { name: 'Undo' })
    expect(undo.getAttribute('aria-disabled')).toBe('true')
    for (const value of ['2', '25', '250']) fireEvent.change(within(open).getByRole('textbox', { name: 'The value' }), { target: { value } })
    const [bin] = within(open).getAllByRole('button', { name: /^Take away: its amount is/ })
    fireEvent.click(bin ?? open, { detail: 1 })
    expect(open.textContent).not.toContain('250')
    // (what stood behind it is under the same button now)
    expect(bin?.getAttribute('aria-label')).toBe('Take away: its amount was 100 or less')
    fireEvent.click(bin ?? open, { detail: 2 })
    expect(open.querySelectorAll('[data-piece]')).toHaveLength(2)
    fireEvent.click(undo)
    expect(open.textContent).toContain('its amount is 250 or less')
    fireEvent.click(undo)
    expect(open.textContent).toContain('its amount is 100 or less')
    expect(within(open).getByRole<HTMLInputElement>('textbox', { name: 'The value' }).value).toBe('100')
    expect(undo.getAttribute('aria-disabled')).toBe('true')
    fireEvent.keyDown(open, { key: 'Escape' })
    await waitFor(() => { expect(screen.queryByRole('dialog')).toBeNull() })
    expect(isKept()).toBe(false)
  })

  it('is left without a question where one was only begun, and nothing of that is kept or put in', async () => {
    const few = permission([row('few', 'allow', amount('lt', 7))])
    show(world({ table: few }), EDIT)
    const line = await choose('Few')
    await press('Add a condition')
    expect(isKept()).toBe(false)
    fireEvent.keyDown(await box('Few'), { key: 'Escape' })
    await waitFor(() => { expect(screen.queryByRole('dialog')).toBeNull() })
    fireEvent.click(within(line).getByRole('button', { name: 'Add a condition' }))
    const open = await box('Few')
    fireEvent.click(within(open).getByRole('button', { name: 'Take away: Something of this is still to be said.' }))
    fireEvent.click(within(open).getByRole('button', { name: 'Put it in the line' }))
    await waitFor(() => { expect(screen.queryByRole('dialog')).toBeNull() })
    expect(main()).toContain('Nothing changed yet')
  })

  it('says which values go when one is asked for, and has them again when several are', async () => {
    show(world({ table: permission([row('some', 'allow', { all: [asks('get'), { field: 'status', in: ['draft', 'approved'] }] })]) }), EDIT)
    const line = await choose('Some')
    fireEvent.click(within(line).getByRole('button', { name: /^Change: / }))
    const open = await box('Some')
    const way = within(open).getByRole<HTMLSelectElement>('combobox', { name: 'How it is compared' })
    const to = (name: string) => { fireEvent.change(way, { target: { value: within(way).getByRole<HTMLOptionElement>('option', { name }).value } }) }
    to('is …')
    expect(open.textContent).toContain('It takes one value, so these are left out: Approved.')
    to('is none of …')
    expect(open.textContent).toContain('its status is none of Draft or Approved')
  })

  it('is where a fault of the check leads that is of no single value', async () => {
    show(world({ table: permission([row('strange', 'allow', STRANGE)], [OLD]), answers: (a) => (a.path === '/batch' ? { status: 422, body: { status: 422, title: 'Unprocessable', code: 'hook_refused', errors: [{ index: 0, field: '/table/rows/0/when/all/1/any/1/sounds_like', code: 'x', detail: 'no such word' }] } } : undefined) }), EDIT)
    await choose('Strange')
    await press('Check')
    const told = (await screen.findByText('It cannot be saved as it is.')).closest<HTMLElement>('[role="alert"]') ?? document.body
    fireEvent.click(within(told).getByRole('link', { name: 'Strange' }))
    const open = await box('Strange')
    await waitFor(() => { expect(document.activeElement?.closest('[data-piece]')?.getAttribute('data-piece')).toBe('/rows/0/when/all/1/any/1') })
    // a name that is pressed now begins another condition, and takes nothing away that the box cannot say
    fireEvent.click(within(open).getByRole('button', { name: /^Whether they are an owner/ }))
    await waitFor(() => { expect(open.textContent).toContain('the one who asks is an owner of the app') })
    expect(within(open).getByText(/sounds_like/)).toBeTruthy()
  })

  it('says that a condition is not finished, and not that it asks, and tells a change before from after', async () => {
    const isNew = { field: 'status', eq: 'draft' }
    const service = world({
      table: permission([row('drafts', 'allow', { all: [asks('approve'), isNew] })]),
      rules: [rule(RULE, FIRST, { _controls: EVALUATE }), rule(OTHER, OF_OTHER, { resource: 'user', name: 'user' })],
      answers: (a) => {
        if (a.path === '/invoices') return collectionOf('/invoices', FIELDS, [{ id: uuid(31), number: '31', created_by: ME }])
        if (a.path !== `/decisions/${RULE}/evaluate`) return undefined
        const table = JSON.stringify(bodyOf(a)['table'])
        // (a draft before the step, and none after it)
        return { body: { effect: 'deny', row: 'default', fields: [], near: { row: 'line', failed: ['/rows/0/when/all/1', table.includes('$old.version') ? '/rows/0/when/all/2' : '/rows/0/when/all/3'] } } }
      },
    })
    show(service, EDIT)
    const line = await choose('Drafts')
    fireEvent.click(within(line).getByRole('button', { name: /^Change: / }))
    const open = await box('Drafts')
    expect(within(open).getAllByRole('group', { name: 'The record, before and after the change' })).toHaveLength(2) // (of the names on the left, and of the choice of them)
    expect(within(open).getByRole('option', { name: 'Status, before the change' })).toBeTruthy()
    const answer = within(open).getByRole('region', { name: 'Is it so?' })
    fireEvent.change(await within(answer).findByRole('combobox', { name: 'The record' }), { target: { value: uuid(31) } })
    await waitFor(() => { expect(answer.textContent).toContain('So before the change, not after itA line that allows a change has to be so before and after it.') })
    expect([...open.querySelectorAll('[data-so]')].map((one) => one.textContent)).toEqual(['So before the change, not after it'])
    fireEvent.click(within(open).getByRole('button', { name: 'Add a condition' }))
    await waitFor(() => { expect(answer.textContent).toContain('One condition is not finished yet.') })
    expect(answer.textContent).not.toContain('It is being asked')
  })

  it('says of each condition whether it is so here, from one question for each of the two records of a change, and what cannot be told', async () => {
    const asked: Json[] = []
    const service = world({
      rules: [rule(RULE, FIRST, { _controls: EVALUATE }), rule(OTHER, OF_OTHER, { resource: 'user', name: 'user' })],
      answers: (a) => {
        if (a.path === '/invoices') return collectionOf('/invoices', FIELDS, [{ id: uuid(31), number: '31', created_by: ME }])
        if (a.path !== `/decisions/${RULE}/evaluate`) return undefined
        asked.push(bodyOf(a))
        const all = ((bodyOf(a)['table'] as { rows: { when: { all: unknown[] } }[] }).rows[0]?.when.all ?? []).map((one) => JSON.stringify(one))
        // Bob it is not; the amount is above 100; and what it was nobody can tell
        const failed = all.flatMap((text, i) => (text.includes('"$request.action"') || text.startsWith(`{"any":[{"field":"$actor.id","ne"`) || text.startsWith('{"any":[{"field":"amount","gt"') ? [] : [`/rows/0/when/all/${String(i)}`]))
        return { body: { effect: 'deny', row: 'default', fields: [], near: { row: 'line', failed } } }
      },
    })
    show(service, EDIT)
    const line = await choose('Bob approves')
    fireEvent.click(within(line).getAllByRole('button', { name: /^Change: / })[0] ?? line)
    const open = await box('Bob approves')
    const answer = within(open).getByRole('region', { name: 'Is it so?' })
    expect(open.querySelectorAll('[data-so]')).toHaveLength(0)
    fireEvent.change(await within(answer).findByRole('combobox', { name: 'The record' }), { target: { value: uuid(31) } })
    await waitFor(() => { expect([...open.querySelectorAll('[data-so]')].map((one) => one.textContent)).toEqual(['Not so here', 'Not so here', 'Not so here', 'It cannot be told here']) })
    expect(answer.textContent).toContain('Not so here')
    expect(asked[0]).toMatchObject({ action: 'approve', record_id: uuid(31) })
    expect(asked.filter((one) => 'record_id' in one).map((one) => JSON.stringify(one['table']).includes('$old.version'))).toEqual([false, true])
    expect(open.querySelector('.text-destructive')).toBeNull()
  })
})

describe('the name of a line', () => {
  it('is written over its sentence, says who reads it, and that it still says the old number; the key stays', async () => {
    const service = world()
    show(service, EDIT)
    const line = await choose('Over 500')
    const name = within(line).getByRole('textbox', { name: 'What this line is called' })
    expect(name.getAttribute('placeholder')).toBe('Over 500')
    expect(line.textContent).toContain('Whoever is refused reads this.')
    expect(line.textContent).not.toContain('still says')
    await change(await within(line).findByRole('button', { name: /^Change 500/ }), '1000')
    await waitFor(() => { expect(line.textContent).toContain('The name still says 500.') })
    for (const typed of ['Hóa đơn ', 'Hóa đơn trên 1000 cần hai người ']) fireEvent.change(name, { target: { value: typed } })
    fireEvent.blur(name)
    await waitFor(() => { expect(line.textContent).not.toContain('still says') })
    await press('Save as a new version')
    await waitFor(() => { expect(service.posts()).toHaveLength(1) })
    expect(service.posts()[0]?.['table']).toMatchObject({ rows: [{ key: 'over-500', title: 'Hóa đơn trên 1000 cần hai người' }, {}, {}] })
  })

  it('has its key in small beside it wherever a line is named, for a warning speaks of keys', async () => {
    const [was, will] = [permission([{ ...LARGE, title: 'Hóa đơn lớn' }]), permission([row('over-500', 'deny', { all: [asks('approve'), amount('gt', 900)] }, { title: 'Hóa đơn lớn' })])]
    const service = world({ versions: [version(FIRST, RULE, was), version(SECOND, RULE, will)] })
    show(service, `/decision_versions/${SECOND}`)
    await screen.findByRole('heading', { level: 2, name: /^What changes/ })
    expect(document.querySelector('dl dt')?.textContent).toBe('Hóa đơn lớnchangedOver 500')
    show(service, EDIT)
    const line = await choose('Hóa đơn lớn')
    expect(within(line).getByRole('heading', { level: 2 }).textContent).toBe('Hóa đơn lớnOver 500')
    expect(within(screen.getByRole('navigation', { name: 'The lines' })).getByRole('link', { name: /^Hóa đơn lớn/ }).textContent).toContain('Hóa đơn lớnOver 500somebody asks')
  })

  it('never stands without the sentence where a version is put in force, whatever it says', async () => {
    const [was, will] = [permission([LARGE]), permission([{ ...LARGE, title: 'Ai cũng duyệt\u200b được' }])]
    const activate = { method: 'POST', href: `/decisions/${RULE}/activate`, type: 'application/json' }
    show(world({ rules: [rule(RULE, FIRST, { _controls: { activate } })], versions: [version(FIRST, RULE, was), version(SECOND, RULE, will)] }), `/decision_versions/${SECOND}`)
    const asked = await button('Put in force…')
    await waitFor(() => { expect(asked.getAttribute('aria-disabled')).toBe('false') })
    fireEvent.click(asked)
    const question = await screen.findByRole('alertdialog')
    await waitFor(() => { expect(question.textContent).toContain('Ai cũng duyệt⟨U+200B⟩ được') })
    for (const place of [question, document.body]) {
      const said = [...place.querySelectorAll('dl > div')].filter((one) => one.textContent.includes('Ai cũng duyệt'))
      expect(said.length).toBeGreaterThan(0)
      for (const one of said) expect(one.textContent).toContain('somebody asks to approve an invoice whose amount is above 500')
    }
    expect(question.textContent).toContain('It has no name of its own.')
  })
})

describe('what was changed', () => {
  it('is there again after the page was loaded anew, with what stood in the open box; each rule has its own, and nobody else sees one', async () => {
    const service = world()
    show(service, EDIT)
    await change(await within(await choose('Over 500')).findByRole('button', { name: /^Change 500/ }), '600')
    const line = await choose('Bob approves')
    fireEvent.click(within(line).getAllByRole('button', { name: /^Change 100/ })[0] ?? line)
    fireEvent.change(await screen.findByRole('textbox', { name: 'Instead of 100' }), { target: { value: '17' } })
    // (the session ended: the page goes to the sign-in, and comes back to its path and query, which name no line)
    show(service, EDIT)
    expect(await screen.findByRole('region', { name: 'Bob approves', hidden: true })).toBeTruthy()
    expect((await screen.findByRole<HTMLInputElement>('textbox', { name: 'Instead of 100' })).value).toBe('17')
    expect(document.body.textContent).toContain('What you typed is here again')
    expect(document.body.textContent).toContain('whose amount is above 600')

    show(service, `/decision_versions/new?decision_id=${OTHER}`)
    await change(await within(await choose('Few')).findByRole('button', { name: /^Change 7/ }), '8')
    await waitFor(() => { expect(main()).toContain('1 line changed') })
    show(service, `${EDIT}#row-over-500`)
    await waitFor(() => { expect(document.body.textContent).toContain('whose amount is above 600') })
    show(service, `/decision_versions/new?decision_id=${OTHER}`)
    await waitFor(() => { expect(main()).toContain('1 line changed') })

    show(service, EDIT, { ...config, user: { ...config.user, mark: 'somebody else' } })
    await waitFor(() => { expect(main()).toContain('Nothing changed yet') })
    expect(isKept()).toBe(false)
    show(service, EDIT)
    await waitFor(() => { expect(main()).toContain('Nothing changed yet') })
  })

  it('goes when the person signs out', async () => {
    show(world(), EDIT)
    await change(await within(await choose('Over 500')).findByRole('button', { name: /^Change 500/ }), '600')
    await waitFor(() => { expect(isKept()).toBe(true) })
    dropDraftForGood()
    expect(isKept()).toBe(false)
    await press('Undo') // (and nothing is written down while the page goes)
    expect(isKept()).toBe(false)
    fireEvent.keyDown(document.body, { key: 'Tab' }) // (they stay after all)
  })

  it('stays when the session has ended at the save, which leads to the sign-in', async () => {
    let signedIn = false
    const service = world({ answers: (a) => (a.init.method === 'POST' && a.path === '/decision_versions' && !signedIn ? { status: 401, body: { status: 401, title: 'Unauthorized', code: 'unauthorized' } } : undefined) })
    show(service, EDIT)
    await change(await within(await choose('Over 500')).findByRole('button', { name: /^Change 500/ }), '600')
    await press('Save as a new version')
    await screen.findByText('Your session has ended')
    signedIn = true
    show(service, EDIT)
    await waitFor(() => { expect(document.body.textContent).toContain('above 600') })
    await press('Save as a new version')
    await waitFor(() => { expect(window.location.pathname).toBe(`/app/decision_versions/${SAVED}`) })
  })

  it('is asked about before the page is left, and is kept', async () => {
    show(world(), EDIT)
    await change(await within(await choose('Over 500')).findByRole('button', { name: /^Change 500/ }), '600')
    await waitFor(() => { expect(main()).toContain('1 line changed') })
    fireEvent.click(screen.getAllByRole('link', { name: 'Invoices' })[0] ?? document.body)
    expect((await screen.findByRole('alertdialog')).textContent).toContain('It stays in this tab until you save it')
  })

  it('is no change while a box is only open: nothing is asked and nothing is kept', async () => {
    const service = world()
    show(service, EDIT)
    fireEvent.click(await within(await choose('Over 500')).findByRole('button', { name: /^Change 500/ }))
    await screen.findByRole('textbox', { name: 'Instead of 500' })
    expect(isKept()).toBe(false)
    show(service, EDIT)
    await waitFor(() => { expect(main()).toContain('Nothing changed yet') })
    expect(document.body.textContent).not.toContain('What you typed is here again')
  })

  it('that the tab cannot keep is said to be lost, and nothing older comes back in its place', async () => {
    const service = world()
    show(service, EDIT)
    const line = await choose('Over 500')
    await change(await within(line).findByRole('button', { name: /^Change 500/ }), '600')
    await waitFor(() => { expect(isKept()).toBe(true) })
    const full = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new DOMException('full', 'QuotaExceededError') })
    try {
      await change(await within(line).findByRole('button', { name: /^Change 600/ }), '700')
      await waitFor(() => { expect(line.textContent).toContain('above 700') })
      fireEvent.click(screen.getAllByRole('link', { name: 'Invoices' })[0] ?? document.body)
      const question = await screen.findByRole('alertdialog')
      expect(question.textContent).toContain('will be lost')
      expect(question.textContent).not.toContain('It stays in this tab')
      expect(isKept()).toBe(false)
    } finally {
      full.mockRestore()
    }
  })

  it('begins over with the version it began from, and not with the one in force', async () => {
    const service = world({ versions: [version(FIRST, RULE, TABLE), version(SECOND, RULE, permission([row('over-500', 'deny', amount('gt', 900))]))] })
    show(service, `${EDIT}&from=${SECOND}`)
    await change(await within(await choose('Over 500')).findByRole('button', { name: /^Change 900/ }), '950')
    await waitFor(() => { expect(isKept()).toBe(true) })
    show(service, `${EDIT}&from=${SECOND}`)
    await press('Start over')
    await waitFor(() => { expect(main()).toContain('From “Invoice, version 2” · Nothing changed yet') })
    expect(main()).toContain('above 900')
    expect(isKept()).toBe(false)
  })

  it('goes on where the version it began with does not tell its table any more', async () => {
    const service = world({ versions: [version(FIRST, RULE, TABLE), version(SECOND, RULE, permission([row('over-500', 'deny', amount('gt', 900))]))] })
    show(service, `${EDIT}&from=${SECOND}`)
    await change(await within(await choose('Over 500')).findByRole('button', { name: /^Change 900/ }), '950')
    await waitFor(() => { expect(isKept()).toBe(true) })
    service.kept.versions[1] = version(SECOND, RULE, undefined)
    show(service, EDIT)
    await waitFor(() => { expect(main()).toContain('above 950') })
    show(service, `${EDIT}&from=${SECOND}`)
    expect(await screen.findByText('You may not read what this version says.')).toBeTruthy()
  })

  it('takes nothing while a save is on its way', async () => {
    const waiting: ((answer: Answer) => void)[] = []
    show(world({ answers: (a) => (a.init.method === 'POST' && a.path === '/decision_versions' ? new Promise<Answer>((answer) => waiting.push(answer)) : undefined) }), EDIT)
    await change(await within(await choose('Over 500')).findByRole('button', { name: /^Change 500/ }), '600')
    await press('Save as a new version')
    await waitFor(() => { expect(waiting).toHaveLength(1) })
    await press('Undo')
    await press('Back to what is in force')
    expect(main()).toContain('above 600')
    expect(screen.getByLabelText('What did you change, and why?').closest('[inert]')).not.toBeNull()
  })

  it('that is another request by now is sent only after a look at what is in force', async () => {
    let lost = true
    const service = world({ answers: (a) => {
      if (a.init.method !== 'POST' || a.path !== '/decision_versions' || !lost) return undefined
      lost = false
      return { status: 502, body: '', headers: { 'Content-Type': 'text/html' } }
    } })
    show(service, EDIT)
    await change(await within(await choose('Over 500')).findByRole('button', { name: /^Change 500/ }), '600')
    await press('Save as a new version')
    await waitFor(() => { expect(document.body.textContent).toContain('The same request is done once at most.') })
    service.kept.versions.push(version(SECOND, RULE, permission([LARGE])))
    service.kept.rules[0] = rule(RULE, SECOND, { version: 4 })
    await change(await button(/^Change 600/), '700')
    await press('Save as a new version')
    expect(await screen.findByText(/is in force now/)).toBeTruthy()
    expect(service.posts()).toHaveLength(1)
  })

  it('says that nobody knows how a save ended, and sends the same request again', async () => {
    let lost = true
    const service = world({ answers: (a) => {
      if (a.init.method !== 'POST' || a.path !== '/decision_versions' || !lost) return undefined
      lost = false
      return { status: 502, body: '', headers: { 'Content-Type': 'text/html' } }
    } })
    show(service, EDIT)
    await change(await within(await choose('Over 500')).findByRole('button', { name: /^Change 500/ }), '600')
    await press('Save as a new version')
    await waitFor(() => { expect(document.body.textContent).toContain('The same request is done once at most.') })
    await press('Save as a new version')
    await waitFor(() => { expect(service.posts()).toHaveLength(2) })
    const [first, second] = service.posts()
    expect(first).toEqual(second)
  })
})

it('a save that ends after the person has left is told where they are, and takes them nowhere', async () => {
  const waiting: ((answer: Answer) => void)[] = []
  const service = world({ answers: (a) => (a.init.method === 'POST' && a.path === '/decision_versions' ? new Promise<Answer>((answer) => waiting.push(answer)) : undefined) })
  show(service, EDIT)
  await change(await within(await choose('Over 500')).findByRole('button', { name: /^Change 500/ }), '600')
  await press('Save as a new version')
  await waitFor(() => { expect(service.posts()).toHaveLength(1) })
  fireEvent.click(screen.getAllByRole('link', { name: 'Invoices' })[0] ?? document.body)
  const yes = within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Leave' })
  await waitFor(() => { expect(yes.getAttribute('aria-disabled')).toBe('false') })
  fireEvent.click(yes)
  await waitFor(() => { expect(window.location.pathname).toBe('/app/invoices') })
  expect(isKept()).toBe(true)
  waiting[0]?.({ status: 201, body: { ...version(SAVED, RULE, TABLE), _links: { self: { href: `/decision_versions/${SAVED}` } } } })
  expect(await screen.findByText(/Invoice/, { selector: '[data-sonner-toast] *' })).toBeTruthy()
  expect(window.location.pathname).toBe('/app/invoices')
  expect(isKept()).toBe(false)
})

describe('another version that somebody put in force meanwhile', () => {
  const NEXT = permission([row('over-500', 'deny', { all: [asks('approve'), amount('gt', 900)] })])
  async function between() {
    const service = world()
    show(service, EDIT)
    await change(await within(await choose('Over 500')).findByRole('button', { name: /^Change 500/ }), '600')
    service.kept.versions.push(version(SECOND, RULE, NEXT, { created_by: KIM }))
    service.kept.rules[0] = rule(RULE, SECOND, { version: 4, updated_by: KIM, updated_at: '2026-12-03T10:00:00Z' })
    await press('Save as a new version')
    const told = await screen.findByText(/is in force now/)
    return { service, told: told.closest<HTMLElement>('[role="alert"]') ?? document.body }
  }

  it('is said before anything is sent: who changed the rule, when, and what is different; and the save goes on as a proposal', async () => {
    const { service, told } = await between()
    expect(service.posts()).toEqual([])
    await waitFor(() => { expect(told.textContent).toMatch(/The rule was last changed by Kim, .*2026/) })
    fireEvent.click(within(told).getByRole('button', { name: 'See what is different' }))
    await waitFor(() => { expect(told.textContent).toMatch(/above 500.*above 900/) })
    fireEvent.click(within(told).getByRole('button', { name: 'Go on with mine' }))
    await press('Save as a new version')
    await waitFor(() => { expect(service.posts()).toHaveLength(1) })
    expect(canonicalJson(service.posts()[0]?.['table'])).toBe(canonicalJson(TABLE).replace('"gt":500', '"gt":600'))
  })

  it('is what the change begins from again, when they want it, and nothing of the two is mixed', async () => {
    const { service, told } = await between()
    fireEvent.click(within(told).getByRole('button', { name: /^Start again from/ }))
    await waitFor(() => { expect(main()).toContain('Nothing changed yet') })
    expect(main()).toContain('above 900')
    expect(service.posts()).toEqual([])
  })

  it('is said when the page comes back into sight', async () => {
    const service = world()
    show(service, EDIT)
    await choose('Over 500')
    service.kept.versions.push(version(SECOND, RULE, NEXT))
    service.kept.rules[0] = rule(RULE, SECOND, { version: 4 })
    fireEvent(document, new Event('visibilitychange'))
    expect(await screen.findByText(/is in force now/)).toBeTruthy()
  })

  it('that does not tell its table is no start for another change', async () => {
    const service = world()
    show(service, EDIT)
    await change(await within(await choose('Over 500')).findByRole('button', { name: /^Change 500/ }), '600')
    service.kept.versions.push(version(SECOND, RULE, undefined))
    service.kept.rules[0] = rule(RULE, SECOND, { version: 4 })
    await press('Save as a new version')
    await screen.findByText(/is in force now/)
    expect(screen.queryByRole('button', { name: /^Start again from/ })).toBeNull()
    await press('Go on with mine')
    await press('Save as a new version')
    await waitFor(() => { expect(service.posts()).toHaveLength(1) })
  })

  it('is said when the page is opened again with what was changed before', async () => {
    const { service } = await between()
    show(service, EDIT)
    expect(await screen.findByText(/is in force now/)).toBeTruthy()
    const save = await button('Save as a new version')
    expect(save.getAttribute('aria-disabled')).toBe('true')
    expect(document.getElementById(save.getAttribute('aria-describedby') ?? '')?.textContent).toMatch(/is in force now/)
    fireEvent.click(save)
    await waitFor(() => { expect(service.posts()).toEqual([]) })
  })
})

describe('a check', () => {
  const answering = (answer: Answer) => world({ answers: (a) => (a.path === '/batch' ? answer : undefined) })
  async function checked(answer: Answer) {
    const service = answering(answer)
    show(service, EDIT)
    await change(await within(await choose('Over 500')).findByRole('button', { name: /^Change 500/ }), '600')
    await press('Check')
    return service
  }

  it('asks the service for a dry run of the save, and says that it can be saved and not that it is right', async () => {
    const service = await checked({ body: { dry_run: true, results: [{ op: 'create', status: 201, record: { warnings: [{ code: 'row_idle', field: '/rows/2', detail: 'x', by: ['over-500'] }] } }] } })
    expect(await screen.findByText('It can be saved. Read what it changes after that.')).toBeTruthy()
    expect(document.body.textContent).toContain('“All read” opens nothing: “Over 500” refuses it.')
    const [sent] = service.asked.filter(({ path }) => path === '/batch').map(bodyOf)
    expect(sent).toMatchObject({ dry_run: true, operations: [{ resource: 'decision_versions', op: 'create', body: { decision_id: RULE } }] })
    expect(service.posts()).toEqual([])
    // what is changed after it was not checked
    await change(await button(/^Change 600/), '700')
    await waitFor(() => { expect(screen.queryByText(/It can be saved/)).toBeNull() })
  })

  it('that was asked before another change says nothing of what there is now', async () => {
    const waiting: ((answer: Answer) => void)[] = []
    const service = world({ answers: (a) => (a.path === '/batch' ? new Promise<Answer>((answer) => waiting.push(answer)) : undefined) })
    show(service, EDIT)
    const line = await choose('Over 500')
    await change(await within(line).findByRole('button', { name: /^Change 500/ }), '600')
    await press('Check')
    await waitFor(() => { expect(waiting).toHaveLength(1) })
    await change(await within(line).findByRole('button', { name: /^Change 600/ }), '700')
    await press('Check')
    await waitFor(() => { expect(waiting).toHaveLength(2) })
    waiting[0]?.({ body: { dry_run: true, results: [{ op: 'create', status: 201, record: {} }] } })
    waiting[1]?.({ status: 422, body: { status: 422, title: 'Unprocessable', code: 'hook_refused', errors: [{ index: 0, field: '/table/rows/0/when/all/1/gt', code: 'x', detail: 'too much' }] } })
    expect(await screen.findByText('It cannot be saved as it is.')).toBeTruthy()
    expect(screen.queryByText(/It can be saved/)).toBeNull()
  })

  it('leads from a fault to its value, on whatever line that is', async () => {
    await checked({ status: 422, body: { status: 422, title: 'Unprocessable', code: 'hook_refused', errors: [{ index: 0, status: 422, field: '/table/rows/1/when/all/3/lte', code: 'x', detail: 'the amount is too much' }] } })
    const told = (await screen.findByText('It cannot be saved as it is.')).closest<HTMLElement>('[role="alert"]') ?? document.body
    expect(told.textContent).toContain('the amount is too much')
    fireEvent.click(within(told).getByRole('link', { name: 'Bob approves' }))
    const line = await screen.findByRole('region', { name: 'Bob approves' })
    await waitFor(() => { expect(document.activeElement).toBe(within(line).getAllByRole('button', { name: /^Change 100/ })[1]) })
  })

  it.each([['no answer', { status: 503, body: { status: 503, title: 'Unavailable', code: 'timeout' } }], ['an answer that is of no dry run', { body: { results: [{ op: 'create', status: 201 }] } }]] as const)('says that nothing was checked after %s', async (_, answer) => {
    await checked(answer)
    expect(await screen.findByText('It was not checked.')).toBeTruthy()
    expect(screen.queryByText(/It can be saved/)).toBeNull()
  })
})

describe('the page of a version that takes the place of another', () => {
  const NEXT = permission([row('over-500', 'deny', { all: [asks('approve'), amount('gt', 900)] })])
  const HEADS = ['What changes: 1 line', 'Who this change could affect', '“All read” opens nothing', 'Put in force…', 'It works as it is written', 'The whole version']
  const activate = { method: 'POST', href: `/decisions/${RULE}/activate`, type: 'application/json' }
  const warned = { warnings: [{ code: 'row_idle', field: '/rows/0', detail: 'x', by: [] }, { field: '/rows/0/when', detail: 'look' }] }
  const orderOf = (heads: readonly string[]) => heads.map((head) => main().indexOf(head))

  it('says what changes and whom it touches, then has the button, and the whole of it last', async () => {
    const table = permission([row('all-read', 'allow', asks('get')), ...NEXT.rows])
    show(world({ rules: [rule(RULE, FIRST, { _controls: { activate } })], versions: [version(FIRST, RULE, permission([LARGE, row('all-read', 'allow', asks('get'))])), version(SECOND, RULE, table, { ...warned, _replacement: { scope: 'visible', touched: [], visitors: false, handlers: [], flows: [] } })] }), `/decision_versions/${SECOND}`)
    await button('Put in force…')
    await waitFor(() => { expect(main()).toContain('The whole version') })
    const places = orderOf(HEADS)
    expect(places).not.toContain(-1)
    expect(places).toEqual(places.toSorted((a, b) => a - b))
  })

  /** A rule that lets in the people of a list, and what touches Bob by his name: the note and the name come after the page. */
  const STAFF = { name: 'staff', value: { count: { resource: 'staff_member', where: { field: 'user_id', eq: { ref: '$actor.id' } } } } }
  const staffed = permission([LARGE, row('staff', 'allow', { all: [asks('approve'), { field: '$input.staff', gte: 1 }] })], [STAFF])
  const bobs = { scope: 'visible', visitors: false, handlers: [], flows: [], touched: [{ who: 'named', actor: BOB, owner: false, kind: 'person', actions: ['approve'], before: 'denied', after: 'unknown', fields: [] }] }
  const NOTE = 'are let in by this version'

  /** The page of a version whose answers at `path` are held back until they are let go; the first version of its rule without `active`. */
  function holding(path: string, active: boolean) {
    const waiting: ((answer: Answer | undefined) => void)[] = []
    const held = (a: Asked) => `${a.path}${a.query.get('resource') === 'staff_member' ? '#staff' : ''}`
    const patch = { method: 'PATCH', href: `/decisions/${RULE}`, type: 'application/merge-patch+json' }
    const service = world({
      rules: [rule(RULE, active ? FIRST : '', { _controls: { activate, patch }, ...(active ? {} : { active_version_id: undefined }) })],
      versions: [...(active ? [version(FIRST, RULE, permission([LARGE]))] : []), version(SECOND, RULE, staffed, active ? { _replacement: bobs } : {})],
      answers: (a) => {
        if (held(a) === path) return new Promise<Answer>((answer) => waiting.push((given) => { answer(given ?? usual(a)) }))
        return a.path === '/catalogue.json' && a.query.get('resource') === 'staff_member' ? usual(a) : undefined
      },
    })
    const usual = (a: Asked): Answer => (a.path === '/users' ? collectionOf('/users', [{ name: 'name', type: 'string', title: true }], [{ id: BOB, name: 'Bob' }, { id: ME, name: 'Lan' }]) : { body: { resources: [{ name: 'staff_member' }], operations: [{ id: 'list_staff_members', name: 'list', resource: 'staff_member', path: '/staff_members' }] } })
    show(service, `/decision_versions/${SECOND}`)
    return { waiting, letGo: (answer?: Answer) => { for (const one of waiting.splice(0)) one(answer) } }
  }
  const UNREAD: Answer = { status: 503, body: { status: 503, title: 'Unavailable', code: 'timeout' } }

  it.each([
    ['the note comes', '/catalogue.json#staff', true, undefined, NOTE],
    ['the note cannot be read', '/catalogue.json#staff', true, UNREAD, 'Put in force…'],
    ['a name comes', '/users', true, undefined, 'Bob in person, not an owner: approve.'],
    ['a name cannot be read', '/users', true, UNREAD, 'Somebody you may not see'],
    ['the note of a first version comes', '/catalogue.json#staff', false, undefined, NOTE],
    ['the note of a first version cannot be read', '/catalogue.json#staff', false, UNREAD, 'Put in force…'],
  ])('takes no press of its button until %s', async (_, path, active, answer, said) => {
    const { waiting, letGo } = holding(path, active)
    const yes = await button('Put in force…')
    await waitFor(() => { expect(waiting.length).toBeGreaterThan(0) })
    await waitFor(() => { expect(main()).toContain('The whole version') })
    expect(yes.getAttribute('aria-disabled')).toBe('true')
    fireEvent.click(yes)
    expect(screen.queryByRole('alertdialog')).toBeNull()
    letGo(answer)
    await waitFor(() => { letGo(answer); expect(yes.getAttribute('aria-disabled')).toBe('false') })
    expect(main()).toContain(said)
    fireEvent.click(yes)
    expect(await screen.findByRole('alertdialog')).toBeTruthy()
  })

  it('takes no press of the button that asks others for their yes, either', async () => {
    const asking = { create: { method: 'POST', href: '/approval_requests', type: 'application/json', fields: [] } }
    const lists: UIConfig = { ...config, lists: [...(config.lists ?? []), link('/approval_requests', 'Approvals', 'request for approval')] }
    let letGo: (() => void) | undefined
    const service = world({
      rules: [rule(RULE, FIRST, { _approvable: [{ name: 'activate', operation: 'activate_decision' }] })],
      versions: [version(FIRST, RULE, permission([LARGE])), version(SECOND, RULE, staffed, { _replacement: bobs })],
      answers: (a) => (a.path === '/approval_requests' ? collectionOf('/approval_requests', [], [], undefined, asking) : a.path === '/users' && letGo === undefined ? new Promise<Answer>((answer) => { letGo = () => { answer(UNREAD) } }) : undefined),
    })
    show(service, `/decision_versions/${SECOND}`, lists)
    const ask = await button(/^Ask for approval/)
    expect(ask.getAttribute('aria-disabled')).toBe('true')
    fireEvent.click(ask)
    expect(service.asked.filter(({ init }) => init.method === 'POST')).toEqual([])
    letGo?.()
    await waitFor(() => { expect(ask.getAttribute('aria-disabled')).toBe('false') })
  })

  it('keeps its order where nothing was in force before it', async () => {
    show(world({ rules: [rule(RULE, '', { active_version_id: undefined, _controls: { activate, patch: { method: 'PATCH', href: `/decisions/${RULE}`, type: 'application/merge-patch+json' } } })], versions: [version(SECOND, RULE, NEXT)] }), `/decision_versions/${SECOND}`)
    await button('Put in force…')
    const [whole = -1, yes = -1] = orderOf(['The whole version', 'Put in force…'])
    expect(whole).toBeGreaterThan(-1)
    expect(yes).toBeGreaterThan(whole)
  })
})

it('the menu says where the page of editing stands', async () => {
  show(world(), EDIT)
  await choose('Over 500')
  expect(screen.getAllByRole('link', { name: 'Rules' }).map((one) => one.getAttribute('aria-current'))).toContain('true') // (its group is open for it)
})

it('a table of values has the way to its lines beside that to its values', async () => {
  const values = { hit: 'FIRST', inputs: [], outputs: [{ name: 'fee', type: 'int' }], rows: [{ key: 'all', then: { fee: 1 } }] }
  const patch = { method: 'PATCH', href: `/decisions/${VALUES}`, type: 'application/merge-patch+json' }
  show(world({ rules: [rule(VALUES, OF_VALUES, { resource: undefined, name: 'fees', _controls: { patch } })], versions: [version(OF_VALUES, VALUES, values)] }), `/decisions/${VALUES}`)
  expect(await screen.findByRole('link', { name: 'Edit the rule' })).toBeTruthy()
  expect(screen.getByRole('link', { name: 'New version' }).getAttribute('href')).toBe('/app/decision_versions/new')
})

describe('whoever may not', () => {
  it.each([
    ['write a version', { create: {} }, 'You may not write a version of this rule.'],
    ['read the whole table', { versions: [version(FIRST, RULE, undefined)] }, 'You may not read the version that is in force.'],
  ])('%s has no way to change it, and the address says why', async (_, of, why) => {
    show(world(of), `/decisions/${RULE}`)
    await screen.findByRole('heading', { level: 1, name: /Invoice/ })
    await waitFor(() => { expect(screen.queryByRole('list', { name: 'Versions' })).toBeTruthy() })
    expect(screen.queryByRole('link', { name: 'Edit the rule' })).toBeNull()
    show(world(of), EDIT)
    expect(await screen.findByText(why)).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Save as a new version' })).toBeNull()
  })

  it('and a list of versions that could not be read is no word on what they may do, and is asked for again', async () => {
    let fails = true
    show(world({ answers: (a) => (a.path === '/decision_versions' && fails ? { status: 503, body: { status: 503, title: 'Unavailable', code: 'timeout' } } : undefined) }), EDIT)
    expect(await screen.findByText(/^Its versions could not be read/)).toBeTruthy()
    expect(document.body.textContent).not.toContain('You may not write a version')
    fails = false
    await press('Try again')
    expect(await button('Save as a new version')).toBeTruthy()
  })

  it('and who had begun from one version is told so at another one, and chooses', async () => {
    const service = world({ versions: [version(FIRST, RULE, TABLE), version(SECOND, RULE, permission([row('over-500', 'deny', amount('gt', 900))]))] })
    show(service, EDIT)
    await change(await within(await choose('Over 500')).findByRole('button', { name: /^Change 500/ }), '600')
    await waitFor(() => { expect(main()).toContain('1 line changed') })
    show(service, `${EDIT}&from=${SECOND}`)
    expect(await screen.findByText('You had begun already, from “Invoice, version 1”.')).toBeTruthy()
    await waitFor(() => { expect(main()).toContain('above 600') })
    await press('Start again from “Invoice, version 2”')
    await waitFor(() => { expect(main()).toContain('above 900') })
    await press('Undo') // (nothing was lost by that)
    await waitFor(() => { expect(main()).toContain('above 600') })
  })

  it('and a version that is not in force can be gone on from, and has a form of its own without a rule', async () => {
    const service = world({ versions: [version(FIRST, RULE, TABLE), version(SECOND, RULE, permission([row('over-500', 'deny', amount('gt', 900))]))] })
    show(service, `/decision_versions/${SECOND}`)
    fireEvent.click(await screen.findByRole('link', { name: 'Go on from this one' }))
    await waitFor(() => { expect(main()).toContain('above 900') })
    show(service, '/decision_versions/new')
    expect(await screen.findByRole('heading', { level: 1, name: /^New/ })).toBeTruthy()
  })
})

describe('what a rule counts', () => {
  const EVALUATE = { evaluate: { method: 'POST', href: `/decisions/${RULE}/evaluate`, type: 'application/json' } }
  const ofAccount = { name: 'user_id', type: 'ref', label: 'User', options: { href: '/users', value: 'id' } }
  const OF_WARNING = { resources: [{ name: 'warning' }], operations: [{ id: 'list_warnings', name: 'list', resource: 'warning', path: '/warnings' }, { id: 'create_warning', name: 'create', resource: 'warning', path: '/warnings', fields: [ofAccount, { name: 'points', type: 'int' }] }] }
  const OF = [readable('id', 'ref', equal), readable('created_by', 'string', equal, { empty: true }), readable('user_id', 'ref', equal), readable('points', 'int', ordered, { empty: true })]
  const warnings = (where: object) => ({ count: { resource: 'warning', where } })
  const MADE = { field: 'user_id', eq: { ref: '$record.created_by' } }
  const THREE = { name: 'warnings', value: warnings(MADE) }
  const over = (n: number) => ({ all: [asks('approve'), { field: '$input.warnings', gt: n }] })
  const withWarnings: UIConfig = { ...config, shut: { ...config.shut, warning: link('/warnings', 'Warnings', 'warning') } }
  /** A service whose app has warnings; the number that they come to, or the code of a refusal. `faults`: what a save refuses of the inputs, by what stands in them. */
  const counting = ({ table, number = 3, faults }: { table: unknown; number?: number | string | ((record: unknown) => number | string); faults?: string }) =>
    world({
      table,
      rules: [rule(RULE, FIRST, { _controls: EVALUATE }), rule(OTHER, OF_OTHER, { resource: 'user', name: 'user' })],
      answers: (a) => {
        if (a.path === '/catalogue.json' && a.query.get('view') === 'compact') return { body: { resources: [...CATALOGUE.resources, ...OF_WARNING.resources], operations: [...CATALOGUE.operations, ...OF_WARNING.operations] } }
        if (a.path === '/catalogue.json' && a.query.get('resource') === 'warning') return { body: a.query.get('view') === 'rule' ? { resource: 'warning', names: OF } : OF_WARNING }
        if (a.path === '/invoices') return collectionOf('/invoices', FIELDS, [{ id: uuid(31), number: '31', created_by: BOB }, { id: uuid(32), number: '32', created_by: KIM }])
        if (a.path === '/batch' && faults !== undefined) {
          const [{ body: { table: sent } } = { body: { table: {} as Json } }] = bodyOf(a)['operations'] as { body: { table: Json } }[]
          const errors = (sent['inputs'] as Json[]).flatMap((one, i) => (JSON.stringify(one).includes(faults) ? [{ field: `/table/inputs/${String(i)}`, code: 'unindexed_read', detail: 'no index' }] : []))
          if (errors.length > 0) return { status: 422, body: { status: 422, title: 'Unprocessable', detail: 'no index', code: 'hook_refused', errors } }
        }
        if (a.path !== `/decisions/${RULE}/evaluate`) return undefined
        const actual = typeof number === 'function' ? (bodyOf(a)['record_id'] === undefined ? 0 : number(bodyOf(a)['record_id'])) : number
        if (typeof actual === 'string') return { status: 422, body: { status: 422, title: 'Unprocessable', detail: 'x', code: actual, field: '/rows/0/when/all/1' } }
        const line = ((bodyOf(a)['table'] as Json)['rows'] as { key: string; when: { all: readonly Json[] } }[]).find(({ when: { all: [, when = {}] } }) => (typeof when['gte'] === 'number' ? actual >= when['gte'] : typeof when['lt'] === 'number' ? actual < when['lt'] : actual === when['eq']))
        return { body: { effect: line === undefined ? 'deny' : 'allow', row: line?.key ?? 'default', fields: [] } }
      },
    })
  const open = () => screen.findByRole('dialog', { name: 'Count or add up' })
  const list = () => screen.findByRole('list', { name: 'What it counts' })
  const TWO = permission([row('large', 'deny', over(3)), row('few', 'allow', { all: [asks('approve'), { field: '$input.warnings', lte: 1 }] }), row('all-read', 'allow', asks('get', 'list'))], [THREE])

  it('is listed in a sentence each with the lines that read it, which are changed by one change, said before, and it is not taken away under them', async () => {
    const service = counting({ table: TWO })
    show(service, EDIT, withWarnings)
    const item = within(await list()).getByRole('listitem')
    expect(item.textContent).toContain('how many warnings the one who made this invoice has')
    expect(item.textContent).toContain('Read by “Large” and “Few”.')
    const take = within(item).getByRole('button', { name: 'Take away: warnings' })
    expect(take.getAttribute('aria-disabled')).toBe('true')
    fireEvent.click(take)
    expect(main()).toContain('Nothing changed yet')

    fireEvent.click(within(item).getByRole('button', { name: 'Change: warnings' }))
    const box = await open()
    expect(box.textContent).toContain('2 lines read it, and change with it: “Large” and “Few”.')
    const radio = await within(box).findByRole('radio', { name: 'Warnings of the one who asks' })
    expect(within(box).getByRole('radio', { name: 'Warnings of the one who made this invoice' }).getAttribute('aria-checked')).toBe('true')
    fireEvent.click(radio)
    await waitFor(() => { expect(box.querySelector('[data-sentence]')?.textContent).toContain('how many warnings the one who asks has') })
    // (it is there again after the page was loaded anew)
    show(service, EDIT, withWarnings)
    const again = await open()
    await waitFor(() => { expect(again.querySelector('[data-sentence]')?.textContent).toContain('how many warnings the one who asks has') })
    fireEvent.click(within(again).getByRole('button', { name: 'Change it' }))
    await waitFor(() => { expect(main()).toContain('2 lines changed') })
    await press('Save as a new version')
    await waitFor(() => { expect(service.posts()).toHaveLength(1) })
    expect(canonicalJson(service.posts()[0]?.['table'])).toBe(canonicalJson(TWO).replace('$record.created_by', '$actor.id'))
  })

  it('is begun in the box of the conditions: nothing is chosen of whose, the number of somebody stands beside, and it waits there for what it is compared with', async () => {
    const service = counting({ table: permission([LARGE, row('all-read', 'allow', asks('get', 'list'))]), faults: '"created_by"' })
    show(service, EDIT, withWarnings)
    const line = await choose('Over 500')
    fireEvent.click(within(line).getByRole('button', { name: 'Add a condition' }))
    fireEvent.click(await button('Count or add up…'))
    const box = await open()
    fireEvent.click(within(box).getByRole('button', { name: 'Warnings' }))
    await within(box).findByRole('radio', { name: 'Warnings of the one who asks' })
    expect(within(box).getAllByRole('radio').map((one) => [one.getAttribute('aria-checked'), one.parentElement?.parentElement?.textContent])).toEqual([['false', 'Warnings of the one who asks'], ['false', 'Warnings of the one who made this invoice'], ['false', 'Warnings that the one who asks wrote'], ['false', 'All warnings, whoever they are about']])
    // (what the service refuses for each invoice is not there, and nobody is told of it: an owner can do nothing with that)
    fireEvent.click(within(box).getByRole('button', { name: 'Use this number' }))
    expect((await within(box).findByRole('alert')).textContent).toBe('Say whose they are first.')
    fireEvent.click(within(box).getByRole('radio', { name: 'Warnings of the one who made this invoice' }))
    fireEvent.change(await within(box).findByRole('combobox', { name: 'The record' }), { target: { value: uuid(31) } })
    await waitFor(() => { expect(box.querySelector('[data-number]')?.textContent).toBe('3') }, { timeout: 5000 })
    // a sum over what may be empty is said, and put right by one press
    fireEvent.click(within(box).getByRole('button', { name: 'The sum of a number of theirs' }))
    expect(box.textContent).toContain('If one of them has no points, there is no number, and a line that refuses will refuse everybody it is about.')
    fireEvent.click(within(box).getByRole('button', { name: 'Only those that have one' }))
    await waitFor(() => { expect(box.textContent).not.toContain('has no points') })
    // (a page that is loaded anew opens it over the conditions again: a screen reader is told of it, and of it alone)
    show(service, EDIT, withWarnings)
    const again = await open()
    expect(screen.getAllByRole('dialog')).toEqual([again])
    expect(again.closest('[aria-hidden="true"]')).toBeNull()
    fireEvent.click(await screen.findByRole('button', { name: 'Use this number' }))
    const conditions = await screen.findByRole('dialog', { name: 'When “Over 500” counts' })
    const typed = await within(conditions).findByRole('textbox', { name: 'The value' })
    await waitFor(() => { expect(document.activeElement).toBe(typed) })
    fireEvent.change(typed, { target: { value: '9' } })
    fireEvent.click(within(conditions).getByRole('button', { name: 'Put it in the line' }))
    await waitFor(() => { expect(main()).toContain('and the warnings of the one who made this invoice add up to more than 9 in points, of those that have one') })
    await press('Save as a new version')
    await waitFor(() => { expect(service.posts()).toHaveLength(1) })
    expect(literalAt(service.posts()[0]?.['table'], '/inputs')).toEqual([{ name: 'points_of_warnings', value: { sum: { resource: 'warning', field: 'points', where: { all: [MADE, { field: 'points', ne: null }] } } } }])
  })

  it.each([[9, 2], [8, 12]])('never shows a number inferred across a change from %i to %i, and can ask anew', async (before, after) => {
    let reads = 0
    show(counting({ table: TWO, number: () => (++reads === 1 ? before : after) }), EDIT, withWarnings)
    fireEvent.click(within(await list()).getByRole('button', { name: 'Change: warnings' }))
    const box = await open()
    fireEvent.change(await within(box).findByRole('combobox', { name: 'The record' }), { target: { value: uuid(31) } })
    const retry = await within(box).findByRole('button', { name: 'Try again' }, { timeout: 5000 })
    expect(box.querySelector('[data-number]')).toBeNull()
    expect(reads).toBe(3)
    fireEvent.click(retry)
    // (the button goes with what it said, and the focus stays where the answer will be)
    expect(document.activeElement?.getAttribute('aria-live')).toBe('polite')
    await waitFor(() => { expect(box.querySelector('[data-number]')?.textContent).toBe(String(after)) }, { timeout: 5000 })
  }, 12_000)

  it('asks anew for a record that is chosen again, and shows nothing of what it said before', async () => {
    let first = 3
    show(counting({ table: TWO, number: (record) => (record === uuid(31) ? first : 'not_shown') }), EDIT, withWarnings)
    fireEvent.click(within(await list()).getByRole('button', { name: 'Change: warnings' }))
    const box = await open()
    const number = () => box.querySelector('[data-number]')?.textContent
    const pick = async (n: number) => { fireEvent.change(await within(box).findByRole('combobox', { name: 'The record' }), { target: { value: uuid(n) } }) }
    await pick(31)
    await waitFor(() => { expect(number()).toBe('3') }, { timeout: 5000 })
    await pick(32)
    await waitFor(() => { expect(box.textContent).toContain('You may not see what it reads') }, { timeout: 5000 })
    first = 5
    await pick(31)
    expect(number()).toBeUndefined()
    await waitFor(() => { expect(number()).toBe('5') }, { timeout: 5000 })
  }, 15_000)

  it.each([['list_not_shown', 'You may not see this list whole. The rule may count it all the same, and nobody can show you its number.'], ['not_shown', 'You may not see what it reads, so its number is not shown.'], ['undetermined', 'It cannot be told here']])('shows no number where the service tells none: %s', async (code, says) => {
    show(counting({ table: TWO, number: code }), EDIT, withWarnings)
    fireEvent.click(within(await list()).getByRole('button', { name: 'Change: warnings' }))
    const box = await open()
    fireEvent.change(await within(box).findByRole('combobox', { name: 'The record' }), { target: { value: uuid(31) } })
    await waitFor(() => { expect(box.textContent).toContain(says) }, { timeout: 5000 })
    expect(box.querySelector('[data-number]')).toBeNull()
  })

  it('has its numbers changed by a press where it has no box, and goes once nothing reads it', async () => {
    const service = counting({ table: permission([row('left', 'deny', { all: [asks('approve'), amount('gt', { ref: '$input.left' })] })], [{ name: 'left', value: { '-': [1000, 5] } }, { name: 'spare', value: { max: { resource: 'warning', field: 'points', where: { field: 'points', gt: 7 } } } }]) })
    show(service, EDIT, withWarnings)
    const [first, second] = within(await list()).getAllByRole('listitem')
    expect([first?.textContent, second?.textContent].map((one) => one?.includes('The page has no box for this one.'))).toEqual([true, true])
    await change(within(first ?? document.body).getByRole('button', { name: 'Change 1000' }), '2000')
    await waitFor(() => { expect(main()).toContain('1 line changed') })
    fireEvent.click(within(within(await list()).getAllByRole('listitem')[1] ?? document.body).getByRole('button', { name: 'Take away: spare' }))
    await waitFor(async () => { expect(within(await list()).getAllByRole('listitem')).toHaveLength(1) })
    await press('Save as a new version')
    await waitFor(() => { expect(service.posts()).toHaveLength(1) })
    expect(literalAt(service.posts()[0]?.['table'], '/inputs')).toEqual([{ name: 'left', value: { '-': [2000, 5] } }])
  })
})

describe('the lines that were made with another', () => {
  const bob = { field: '$actor.id', eq: BOB }
  const MADE = permission([row('approves', 'allow', { all: [asks('approve'), bob, amount('lte', 100)] }), row('sees', 'allow', { all: [asks('get', 'list'), bob, amount('lte', 100)] }), row('all-read', 'allow', { all: [asks('get'), { field: 'status', eq: 'draft' }] })])
  it('are changed with it by one press, and taken away with it or left, as is said at the press', async () => {
    const service = world({ table: MADE })
    show(service, EDIT)
    const line = await choose('Approves')
    await change(within(line).getByRole('button', { name: 'Change 100, the amount' }), '200')
    await waitFor(() => { expect(line.textContent).toContain('“Sees” lets them see the records of this line, and still says what this line said before.') })
    fireEvent.click(within(line).getByRole('button', { name: 'Change that one too' }))
    await waitFor(() => { expect(line.textContent).not.toContain('still says') })
    expect(main()).toContain('2 lines changed')
    fireEvent.click(within(line).getByRole('button', { name: 'Take this line away' }))
    const asked = await within(line).findByRole('group', { name: 'Take this line away' })
    expect(asked.textContent).toContain('“Sees” was made with it and stays: they go on seeing what it opens.')
    fireEvent.click(within(asked).getByRole('button', { name: 'Leave it' }))
    await waitFor(() => { expect(within(line).queryByRole('group', { name: 'Take this line away' })).toBeNull() })
    fireEvent.click(within(line).getByRole('button', { name: 'Take this line away' }))
    fireEvent.click(await within(line).findByRole('button', { name: 'Take all 2 away' }))
    await press('Save as a new version')
    await waitFor(() => { expect(service.posts()).toHaveLength(1) })
    expect(rowsIn(service.posts()[0]?.['table']).map(({ key }) => key)).toEqual(['all-read'])
  })
})
