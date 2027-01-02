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
/** The line that is open, by a press of its name: of a table of values, in the list beside it. */
async function choose(name: string) {
  const first = new RegExp(`^${name}`)
  const at = await screen.findByText((_, one) => one !== null && ['A', 'BUTTON'].includes(one.tagName) && first.test(one.textContent) && (one.hasAttribute('data-line') || one.closest('nav[aria-label="The lines"]') !== null))
  if (at.getAttribute('aria-expanded') !== 'true') fireEvent.click(at)
  return screen.findByRole('region', { name })
}
/** The row of a line in the table, as its cells say it. */
const cells = (name: string): Readonly<Record<string, readonly (string | null)[]>> => Object.fromEntries([...(screen.getByText((_, one) => one !== null && one.hasAttribute('data-line') && one.textContent.startsWith(name)).closest('tr')?.querySelectorAll('[data-cell]') ?? [])].map((cell) => [String(cell.getAttribute('data-cell')), [...cell.querySelectorAll(':scope > div > div')].map((tag) => tag.textContent)]))
/** Types another value in the box of one and takes it, as Enter does. */
async function change(from: HTMLElement, held: string) {
  fireEvent.click(from)
  const input = await screen.findByRole('textbox', { name: /^Instead of/ })
  fireEvent.change(input, { target: { value: held } })
  fireEvent.submit(input)
}
/** Types another number in the `n`th card of the line that is open. */
const retype = (line: HTMLElement, held: string, n = 0) => { fireEvent.change(within(line).getAllByRole('textbox', { name: 'The value' })[n] ?? line, { target: { value: held } }) }
const press = async (name: string | RegExp) => {
  fireEvent.click(await button(name))
}

describe('a value of a rule', () => {
  it('is changed where it is pressed: of two that read alike the second alone, and nothing else of the table', async () => {
    const service = world()
    show(service, `/decisions/${RULE}`)
    fireEvent.click(await screen.findByRole('link', { name: 'Edit the rule' }))
    const line = await choose('Bob approves')
    await waitFor(() => { expect(cells('Bob approves')).toEqual({ who: ['Bob', 'Also through an AI or a program'], may: ['Allowed'], does: ['Approve'], when: ['Amount ≤ 100', 'Amount before ≤ 100'] }) })
    expect(within(line).getAllByRole('textbox', { name: 'The value' })).toHaveLength(2)
    retype(line, '200', 1)
    await waitFor(() => { expect(cells('Bob approves')['when']).toEqual(['Amount ≤ 100', 'Amount before ≤ 200']) })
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

  it('that is none says what is wrong with it, and nothing is saved until it is one again; Undo has it in its box as it was', async () => {
    show(world(), EDIT)
    const line = await choose('Over 500')
    retype(line, 'many')
    expect(await within(line).findByText(/number/i)).toBeTruthy()
    expect(cells('Over 500')['when']).toEqual(['Amount > …'])
    expect((await button('Save as a new version')).getAttribute('aria-disabled')).toBe('true')
    expect(main()).toContain('“Over 500” is not finished, so nothing can be saved')
    await press('Undo')
    await waitFor(() => { expect(within(line).getByRole<HTMLInputElement>('textbox', { name: 'The value' }).value).toBe('500') })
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
    await choose('A line')
    expect(cells('A line')['when']).toEqual(['Advanced'])
    fireEvent.click(await within(await screen.findByRole('list', { name: 'What it counts' })).findByRole('button', { name: 'Change Limit: 100' }))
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
    fireEvent.click(within(line).getByRole('button', { name: 'Somebody' }))
    fireEvent.click(await within(line).findByRole('option', { name: 'Kim' }))
    await waitFor(() => { expect(cells('Bob approves')['who']?.[0]).toBe('Bob or Kim') })
    fireEvent.click(within(line).getByRole('option', { name: 'Bob' }))
    await waitFor(() => { expect(cells('Bob approves')['who']?.[0]).toBe('Kim') })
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
    await change(await within(line).findByRole('button', { name: 'Change Note: “look”' }), 'look twice')
    await change(await within(line).findByRole('button', { name: 'Change N: 10' }), '20')
    fireEvent.click(await screen.findByRole('link', { name: /^What it gives when no line fits/ }))
    const rest = await screen.findByRole('region', { name: 'What it gives when no line fits' })
    fireEvent.click(await within(rest).findByRole('button', { name: 'Change Risk: “low”' }))
    const box = await screen.findByRole('combobox', { name: 'Instead of “low”' })
    fireEvent.change(box, { target: { value: 'high' } })
    fireEvent.submit(box)
    await waitFor(() => { expect(rest.textContent).toContain('Risk“high”') })
    await press('Save as a new version')
    await waitFor(() => { expect(service.posts()).toHaveLength(1) })
    expect(canonicalJson(service.posts()[0]?.['table'])).toBe(canonicalJson({ ...values, default: { risk: 'high', note: 'none' }, rows: [{ key: 'large', when: { field: '$input.n', gte: 20 }, then: { risk: 'high', note: 'look twice' } }] }))
  })

  it('of a table of values is left as it was by Esc, with the focus on it again, and says what is wrong with what cannot be one', async () => {
    const values = { hit: 'FIRST', inputs: [{ name: 'n', type: 'int' }], outputs: [{ name: 'fee', type: 'int' }], rows: [{ key: 'large', when: { field: '$input.n', gte: 10 }, then: { fee: 1 } }] }
    show(world({ rules: [rule(VALUES, OF_VALUES, { resource: undefined, name: 'fees', _controls: { patch: { method: 'PATCH', href: `/decisions/${VALUES}`, type: 'application/merge-patch+json' } } })], versions: [version(OF_VALUES, VALUES, values)] }), `/decision_versions/new?decision_id=${VALUES}`)
    const value = await within(await choose('Large')).findByRole('button', { name: 'Change N: 10' })
    await change(value, 'many')
    expect(await screen.findByText(/number/i)).toBeTruthy()
    fireEvent.keyDown(screen.getByRole('textbox', { name: 'Instead of 10' }), { key: 'Escape' })
    await waitFor(() => { expect(screen.queryByRole('textbox', { name: 'Instead of 10' })).toBeNull() })
    await waitFor(() => { expect(document.activeElement).toBe(value) })
    expect(main()).toContain('Nothing changed yet')
  })

  it('that a line says twice opens the box that was pressed, and one alone after the page was loaded anew', async () => {
    const mine = { field: '$input.mine', gte: 1 }
    const teams = { name: 'mine', value: { count: { resource: 'team', where: { all: [{ field: 'created_by', eq: { ref: '$actor.id' } }, { field: 'size', gt: 3 }] } } } }
    const service = world({ table: permission([row('either', 'allow', { all: [{ any: [mine, amount('gt', 5)] }, { any: [mine, amount('lt', 2)] }] })], [teams]) })
    show(service, EDIT)
    const line = await choose('Either')
    const both = await within(line).findAllByRole('button', { name: 'Change Size: 3' })
    expect(both).toHaveLength(2)
    fireEvent.click(both[1] ?? line)
    fireEvent.change(await screen.findByRole('textbox', { name: 'Instead of 3' }), { target: { value: '4' } })
    expect(both.map((one) => one.getAttribute('aria-expanded'))).toEqual(['false', 'true'])
    show(service, EDIT)
    expect((await screen.findByRole<HTMLInputElement>('textbox', { name: 'Instead of 3' })).value).toBe('4')
    expect(screen.getAllByRole('button', { name: 'Change Size: 3', hidden: true }).map((one) => one.getAttribute('aria-expanded'))).toEqual(['true', 'false', 'false']) // (and in what the rule counts, below)
    fireEvent.submit(screen.getByRole('textbox', { name: 'Instead of 3' }))
    await waitFor(() => { expect(main()).toContain('1 line changed') })
    expect(main().split('Size > 4')).toHaveLength(4) // (beside each of its two conditions, and in what the rule counts)
  })

  it('has its last change taken back, and all of them', async () => {
    show(world(), EDIT)
    const line = await choose('Over 500')
    for (const held of ['6', '60', '600']) retype(line, held) // (what is typed is one change)
    fireEvent.click(within(line).getByRole('button', { name: 'Take this condition away: Amount' }))
    await waitFor(() => { expect(cells('Over 500')['when']).toEqual(['Always']) })
    await press('Undo')
    await waitFor(() => { expect(cells('Over 500')['when']).toEqual(['Amount > 600']) })
    await press('Back to what is in force')
    await waitFor(() => { expect(main()).toContain('Nothing changed yet') })
    expect(cells('Over 500')['when']).toEqual(['Amount > 500'])
    expect(isKept()).toBe(false)
  })
})

describe('a line', () => {
  const toggle = (group: string, name: string) => within(screen.getByRole('group', { name: group })).getByRole('button', { name })
  const pressed = (group: string) => within(screen.getByRole('group', { name: group })).getAllByRole('button', { pressed: true }).map((one) => one.textContent)
  const pressed0 = (group: string) => within(screen.getByRole('group', { name: group })).queryAllByRole('button', { pressed: true })
  const rowsNow = () => (parseJson(ruleDraftOf(config.user.mark, RULE)?.table ?? '{}') as { rows: Json[] }).rows

  it('edits a comparison with the same formula box and restores its literal on undo', async () => {
    show(world(), EDIT)
    const line = await choose('Over 500')
    const edit = () => fireEvent.click(within(line).getByRole('button', { name: 'Edit formula for Amount' }))
    expect(within(line).queryByRole('button', { name: 'Edit formula for Amount' })).toBeNull()
    within(line).getByRole('textbox', { name: 'The value' }).focus()
    await within(line).findByRole('button', { name: 'Edit formula for Amount' })
    edit()
    const dialog = await screen.findByRole('dialog', { name: 'Amount' })
    const input = within(dialog).getByRole<HTMLTextAreaElement>('textbox', { name: 'Formula' })
    expect(input.value).toBe('500')
    fireEvent.change(input, { target: { value: 'max(2, 9007199254740993)' } })
    expect(within(dialog).getByRole('status').textContent).toBe('9007199254740993')
    const apply = within(dialog).getByRole<HTMLButtonElement>('button', { name: 'Apply to draft' })
    await waitFor(() => { expect(apply.disabled).toBe(false) })
    fireEvent.click(apply)
    await waitFor(() => { expect(JSON.stringify(rowsNow()[0])).toContain('{"max":[2,9007199254740993]}') })
    expect(within(line).getByLabelText('Sample result for Amount').textContent).toBe('9007199254740993')
    edit()
    const reopened = await screen.findByRole('dialog', { name: 'Amount' })
    expect(within(reopened).getByRole<HTMLTextAreaElement>('textbox', { name: 'Formula' }).value).toBe('max(2, 9007199254740993)')
    fireEvent.click(within(reopened).getByRole('button', { name: 'Cancel' }))
    await press('Undo')
    expect(within(line).getByRole<HTMLInputElement>('textbox', { name: 'The value' }).value).toBe('500')
  })

  it('has one choice for to open and to list, loses one of its actions and keeps the others, and is for nothing without the last; anything is said with what it takes in', async () => {
    const service = world()
    show(service, EDIT)
    const line = await choose('All read')
    expect([pressed('What'), cells('All read')['does']]).toEqual([['See'], ['See']])
    fireEvent.click(toggle('What', 'Approve'))
    await waitFor(() => { expect(cells('All read')['does']).toEqual(['See', 'Approve']) })
    fireEvent.click(toggle('What', 'See'))
    await waitFor(() => { expect(cells('All read')['does']).toEqual(['Approve']) })
    expect(rowsNow()).toEqual([LARGE, BOBS, row('all-read', 'allow', asks('approve'))])
    // the last of them goes too, and then nothing is said of what they do: it is not anything, and nothing is saved
    fireEvent.click(toggle('What', 'Approve'))
    await waitFor(() => { expect(cells('All read')['does']).toEqual(['Still to say']) })
    expect(pressed0('What')).toEqual([])
    expect((await button('Save as a new version')).getAttribute('aria-disabled')).toBe('true')
    fireEvent.click(toggle('What', 'Anything'))
    await waitFor(() => { expect(line.textContent).toContain('Also Approve, and any step that the app gets later.') })
    expect(line.textContent).toContain('Always, for everybody who signs in.')
    expect(rowsNow()[2]).toEqual({ key: 'all-read', then: { effect: 'allow' } })
  })

  it('with one of two that are one choice has its own name, and is made to be both by a press alone', async () => {
    const one = [row('opens', 'allow', asks('get')), row('lists', 'deny', { field: '$request.action', eq: 'list' })]
    show(world({ table: permission(one) }), EDIT)
    for (const [name, says] of [['Opens', 'Open'], ['Lists', 'List']] as const) {
      await choose(name)
      expect([cells(name)['does'], pressed('What')]).toEqual([[says], [says]])
      expect(toggle('What', 'See').getAttribute('aria-pressed')).toBe('false')
      await press('Done')
    }
    expect(isKept()).toBe(false)
    await choose('Opens')
    fireEvent.click(toggle('What', 'See'))
    await waitFor(() => { expect([cells('Opens')['does'], pressed('What')]).toEqual([['See'], ['See']]) })
    expect(rowsNow()[0]?.['when']).toEqual(asks('get', 'list'))
    expect(within(screen.getByRole('group', { name: 'What' })).queryByRole('button', { name: 'Open' })).toBeNull()
  })

  it('is told what its actions cannot read, and an action that its conditions cannot be read with is not offered', async () => {
    show(world(), EDIT)
    await choose('Bob approves')
    const create = toggle('What', 'Create')
    expect(create.getAttribute('aria-disabled')).toBe('true')
    expect(document.getElementById(create.getAttribute('aria-describedby') ?? '')?.textContent).toContain('“Amount”')
    await choose('All read')
    fireEvent.click(toggle('What', 'Create'))
    await press('Advanced…')
    const names = within(await screen.findByRole('dialog', { name: 'When “All read” counts' })).getByRole('region', { name: 'What it may read' })
    const [amounts, before] = within(names).getAllByRole('button', { name: /^Amount/ })
    expect([amounts?.getAttribute('aria-disabled'), amounts?.textContent, before?.getAttribute('aria-disabled')]).toEqual(['true', 'AmountamountNot in a line about create.', 'false'])
  })

  it.each([
    ['a not', { not: { field: '$request.action', eq: 'approve' } }, 'Anything but Approve', 0],
    ['a group', { any: [asks('approve'), amount('gt', 5)] }, 'Any of 2', 1],
    ['two places', { all: [asks('approve', 'get'), asks('get')] }, 'Advanced', 2],
  ])('that names its actions in %s says so in its cell, and never that they may do anything', async (_, when, says, hidden) => {
    show(world({ table: permission([row('strange', 'allow', when)]) }), EDIT)
    const line = await choose('Strange')
    expect(cells('Strange')['does']).toEqual(Array.from({ length: Math.max(hidden, 1) }, () => says))
    expect(within(line).queryByRole('button', { name: 'Anything', pressed: true })).toBeNull()
    expect(within(line).queryAllByRole('list', { name: 'Advanced' }).flatMap((list) => [...list.querySelectorAll('[data-piece]')])).toHaveLength(hidden)
    if (hidden > 0) expect(line.textContent).toContain('Its conditions say which:')
    expect(isKept()).toBe(false)
  })

  it('refuses in the place of allowing, says what that means, and what of it goes with that', async () => {
    const service = world({ table: permission([{ ...row('some', 'allow', asks('get')), then: { effect: 'allow', fields: ['number'] } }]) })
    show(service, EDIT)
    const line = await choose('Some')
    expect(line.textContent).toContain('what this one says of them goes when it refuses')
    fireEvent.click(toggle('May they?', 'Refused'))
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
    fireEvent.click(toggle('May they?', 'Refused'))
    await waitFor(() => { expect(rowsNow()[0]).toEqual(row('some', 'deny', asks('get'))) })
    fireEvent.click(toggle('May they?', 'Allowed'))
    await waitFor(() => { expect(pressed('Only these')).toEqual(['Number']) })
    expect(isKept()).toBe(false)
  })

  const on = (line: HTMLElement, name: string) => { fireEvent.click(within(line).getByRole('button', { name })) }
  /** Adds a line, which is open then, still without a name. */
  async function more() {
    await press('Add a line')
    return screen.findByRole('region', { name: /^Line \d$/ })
  }
  /** What the line that is open is called. */
  const mine = () => document.querySelector('[data-chosen]')?.getAttribute('aria-label') ?? ''
  const pick = async (line: HTMLElement, name: string) => { fireEvent.click(await within(line).findByRole('option', { name })) }
  const last = () => rowsNow().at(-1)
  const KIMS = [{ field: '$actor.id', eq: KIM }]
  const PERSON = { field: '$request.kind', eq: 'person' }
  const NOT_OWN = { field: 'created_by', ne: { ref: '$actor.id' } }

  const LATE = uuid(41)
  const withFlows = (of: unknown) => world({ table: of, answers: (a) => (a.path === '/catalogue.json' && a.query.get('view') === 'compact' ? { body: { resources: [...CATALOGUE.resources, { name: 'flow', actor: true }], operations: [...CATALOGUE.operations, { id: 'list_flows', name: 'list', resource: 'flow', path: '/flows' }] } } : a.path === '/flows' ? collectionOf('/flows', [{ name: 'title', type: 'string', title: true }], [{ id: LATE, title: 'Late invoices' }]) : undefined) })
  const appWithFlows: UIConfig = { ...config, menus: [...config.menus, { group: '', icon: '', system: true, links: [link('/flows', 'Flows', 'flow')] }] }

  it('for a flow cannot wait for somebody’s yes, which no step of one ever brings: chosen before, it becomes a refusal', async () => {
    show(withFlows(permission([LARGE, BOBS, row('late', 'allow', { all: [asks('approve'), { field: '$actor.id', eq: LATE }] })])), EDIT, appWithFlows)
    await screen.findByRole('table', { name: 'The lines' })
    const line = await more()
    await pick(line, 'Kim')
    fireEvent.click(toggle('What', 'Approve'))
    fireEvent.click(toggle('May they?', 'Needs a yes'))
    await waitFor(() => { expect(JSON.stringify(last())).toContain('approval_request') })
    fireEvent.click(toggle('Who', 'A flow'))
    await pick(line, 'Late invoices')
    await waitFor(() => { expect(pressed('May they?')).toEqual(['Refused']) })
    expect(last()).toMatchObject({ when: { all: [{ field: '$request.action', in: ['approve'] }, { field: '$actor.id', eq: LATE }] }, then: { effect: 'deny' } })
    await waitFor(() => { expect(within(line).queryByRole('button', { name: 'Needs a yes' })).toBeNull() })
    expect(within(line).queryByRole('group', { name: 'How they come to the app' })).toBeNull()
    // one that stands in the rule has no such choice either, nor one that is made beside it
    await choose('Late')
    await waitFor(() => { expect(screen.queryByRole('button', { name: 'Needs a yes' })).toBeNull() })
  })

  it('is let out of a line that refuses whoever is no person, by one press and its name', async () => {
    const service = withFlows(permission([row('people', 'deny', { all: [asks('approve'), { field: '$request.kind', ne: 'person' }] })]))
    show(service, EDIT, appWithFlows)
    const line = await choose('People')
    expect(cells('People')).toMatchObject({ who: ['Whoever is not a person'], may: ['Refused'], when: ['Always'] })
    on(line, 'Except a flow')
    await pick(line, 'Late invoices')
    await waitFor(() => { expect(cells('People')['who']).toEqual(['Whoever is not a person', 'Except: the flow Late invoices']) })
    expect(rowsNow()[0]?.['when']).toEqual({ all: [asks('approve'), { field: '$request.kind', ne: 'person' }, { field: '$actor.id', ne: LATE }] })
    await pick(line, 'Late invoices') // (and back)
    await waitFor(() => { expect(main()).toContain('Nothing changed yet') })
  })

  it('is made in the table, for somebody, with a step that brings what is usual, up to an amount, and the record they have to see by one press more, in six presses', async () => {
    const service = world({ table: permission([LARGE, BOBS]) })
    show(service, EDIT)
    await screen.findByRole('table', { name: 'The lines' })
    const line = await more()
    await waitFor(() => { expect(document.activeElement).toBe(line) })
    expect(mine()).toBe('Line 3')
    expect(cells('Line 3')).toEqual({ who: ['Still to say'], may: ['Allowed'], does: ['Still to say'], when: ['Always'] })
    expect(line.textContent).not.toMatch(/everybody who signs in/i)
    await pick(line, 'Kim')
    fireEvent.click(toggle('What', 'Approve'))
    await waitFor(() => { expect(cells('Line 3')).toEqual({ who: ['Kim', 'In person alone'], may: ['Allowed'], does: ['Approve'], when: ['Not made by them'] }) })
    on(line, 'Amount')
    await waitFor(() => { expect(document.activeElement).toBe(within(line).getByRole('textbox', { name: 'The value' })) })
    fireEvent.change(document.activeElement ?? line, { target: { value: '100' } })
    await waitFor(() => { expect(cells('Line 3')['when']).toEqual(['Not made by them', 'Amount ≤ 100']) })
    expect(last()).toMatchObject({ when: { all: [{ field: '$request.action', in: ['approve'] }, ...KIMS, PERSON, NOT_OWN, amount('lte', 100)] }, then: { effect: 'allow' } })
    // it is there again after the page was loaded anew, and what its first step brought is not brought twice
    show(service, EDIT)
    const again = await choose('Line 3')
    expect(again.textContent).toContain('This page finds no line that lets them.')
    // other ones are still to be said, and nothing is saved before they are
    on(again, 'Let them see other ones…')
    const sees = await screen.findByRole('region', { name: 'Line 4' })
    expect(sees.textContent).toContain('It is still to be said which records it is about.')
    expect((await button('Save as a new version')).getAttribute('aria-disabled')).toBe('true')
    await waitFor(() => { expect(document.activeElement?.textContent).toBe('All of them') })
    await press('Undo')
    // these are the ones that the line is of, and the line that is open stays so
    on(await choose('Line 3'), 'Let them see these: Amount ≤ 100')
    await waitFor(() => { expect(last()).toMatchObject({ when: { all: [asks('get', 'list'), ...KIMS, PERSON, amount('lte', 100)] }, then: { effect: 'allow' } }) })
    expect(screen.getByRole('region', { name: 'Line 3' }).textContent).not.toContain('has to see')
    await press('Save as a new version')
    await waitFor(() => { expect(service.posts()).toHaveLength(1) })
  })

  it('that is not finished says what is open, and is neither saved, checked nor tried', async () => {
    const evaluate = { evaluate: { method: 'POST', href: `/decisions/${RULE}/evaluate`, type: 'application/json' } }
    const service = world({ rules: [rule(RULE, FIRST, { _controls: evaluate }), rule(OTHER, OF_OTHER, { resource: 'user', name: 'user' })] })
    show(service, EDIT)
    await screen.findByRole('table', { name: 'The lines' })
    let line = await more()
    expect(line.textContent).toContain('Choose what they do.')
    const save = await button('Save as a new version')
    expect(save.getAttribute('aria-disabled')).toBe('true')
    expect(document.getElementById(save.getAttribute('aria-describedby') ?? '')?.textContent).toContain('“Line 4” is not finished, so nothing can be saved')
    fireEvent.click(save)
    await press('Check')
    const open = 'It is still to be said who it is for. It is still to be said what they do.'
    expect(await screen.findByText(open)).toBeTruthy()
    expect([...service.posts(), ...service.asked.filter(({ path }) => path === '/batch')]).toEqual([])
    // and it is not tried: the page of the trial says why, and asks nothing
    fireEvent.click(await screen.findByRole('link', { name: 'Try it as…' }))
    expect(await screen.findByText(open)).toBeTruthy()
    expect(service.asked.filter(({ path }) => path.endsWith('/evaluate'))).toEqual([])
    fireEvent.click(await screen.findByRole('link', { name: 'Back' }))
    line = await screen.findByRole('region', { name: 'Line 4' })
    // what they do alone is not enough: it would be for everybody
    fireEvent.click(toggle('What', 'See'))
    await waitFor(() => { expect(pressed('What')).toEqual(['See']) })
    expect((await button('Save as a new version')).getAttribute('aria-disabled')).toBe('true')
    await pick(line, 'Kim')
    await waitFor(() => { expect(last()).toMatchObject({ when: { all: [asks('get', 'list'), ...KIMS] }, then: { effect: 'allow' } }) })
    // and the last of whom it names goes to nobody, and not to everybody
    await pick(line, 'Kim')
    await waitFor(() => { expect(cells('Line 4')['who']).toEqual(['Still to say']) })
    expect((await button('Save as a new version')).getAttribute('aria-disabled')).toBe('true')
  })

  it('that refuses is not narrowed for what its step brought, wants a name, and is in person again when it lets them again', async () => {
    show(world(), EDIT)
    await screen.findByRole('table', { name: 'The lines' })
    const line = await more()
    await pick(line, 'Kim')
    fireEvent.click(toggle('What', 'Approve'))
    fireEvent.click(toggle('May they?', 'Refused'))
    await waitFor(() => { expect(cells(mine())).toMatchObject({ who: ['Kim'], when: ['Always'] }) })
    fireEvent.click(toggle('May they?', 'Allowed'))
    await waitFor(() => { expect(cells(mine())).toMatchObject({ who: ['Kim', 'In person alone'], when: ['Not made by them'] }) })
    // what is taken away of it stays away, and an AI comes by its own press alone
    within(line).getByRole('button', { name: 'Take this condition away: Not made by them' }).focus()
    fireEvent.click(document.activeElement ?? line)
    await waitFor(() => { expect(cells(mine())['when']).toEqual(['Always']) })
    expect(line.textContent).toContain('Whoever may change the invoice and then Approve it has no limit.')
    await waitFor(() => { expect(document.activeElement?.textContent).toBe('When') }) // (the button went with it)
    await press('Undo')
    await waitFor(() => { expect(cells(mine())['when']).toEqual(['Not made by them']) })
    fireEvent.click(within(line).getByRole('button', { name: 'Also through an AI' }))
    await waitFor(() => { expect(cells(mine())['who']).toEqual(['Kim', 'Also through an AI']) })
  })

  it('whose step was taken back brings again what it brought', async () => {
    show(world(), EDIT)
    await screen.findByRole('table', { name: 'The lines' })
    const line = await more()
    await pick(line, 'Kim')
    fireEvent.click(toggle('What', 'Approve'))
    await waitFor(() => { expect(last()?.['when']).toMatchObject({ all: [{}, {}, PERSON, NOT_OWN] }) })
    await press('Undo')
    fireEvent.click(toggle('What', 'Approve'))
    await waitFor(() => { expect(last()?.['when']).toMatchObject({ all: [{}, {}, PERSON, NOT_OWN] }) })
  })

  it('that is open stays where it is while it refuses what it allowed, and goes to its place when it is put away', async () => {
    show(world(), EDIT)
    const line = await choose('Bob approves')
    const order = () => [...document.querySelectorAll('[data-line]')].map((one) => one.getAttribute('data-line'))
    expect(order()).toEqual(['over-500', 'bob-approves', 'all-read'])
    await choose('All read')
    fireEvent.click(toggle('May they?', 'Refused'))
    await waitFor(() => { expect(cells('All read')['may']).toEqual(['Refused']) })
    expect(order()).toEqual(['over-500', 'bob-approves', 'all-read'])
    expect(line.isConnected).toBe(false)
    await press('Done')
    await waitFor(() => { expect(order()).toEqual(['over-500', 'all-read', 'bob-approves']) })
    await waitFor(() => { expect(document.activeElement?.getAttribute('data-line')).toBe('all-read') })
    expect(screen.queryByRole('region', { name: 'All read' })).toBeNull()
  })

  it('that is opened and put away changes nothing', async () => {
    show(world({ table: permission([LARGE, BOBS, row('strange', 'deny', { any: [{ not: amount('gt', 1) }, { field: '$actor.owner', eq: true }] })]) }), EDIT)
    for (const name of ['Over 500', 'Bob approves', 'Strange']) {
      await choose(name)
      await press('Done')
    }
    expect(main()).toContain('Nothing changed yet')
    expect(isKept()).toBe(false)
  })

  it('that lets somebody take a step on what no line lets them see says so, and the line that is made for it is for the same people', async () => {
    const step = { field: '$old.status', eq: 'draft' }
    show(world({ table: permission([row('bobs', 'allow', { all: [asks('approve'), { field: '$actor.id', eq: BOB }, step, amount('lte', 100)] }), row('few', 'allow', { all: [asks('get', 'list'), { field: '$actor.id', eq: BOB }, amount('lte', 50)] }), row('kims', 'allow', { all: [asks('approve'), { field: '$actor.id', eq: KIM }, amount('lte', 40)] }), row('kim-sees', 'allow', { all: [asks('get'), { field: '$actor.id', in: [BOB, KIM] }, { field: '$request.kind', in: ['person', 'agent'] }, amount('lte', 40)] })]) }), EDIT)
    expect((await choose('Kims')).textContent).not.toContain('has to see')
    expect((await choose('Bobs')).textContent).toContain('Whoever does this has to see the invoice. This page finds no line that lets them.')
    await press('Let them see other ones…')
    const sees = await screen.findByRole('region', { name: 'Line 5' })
    expect(cells('Line 5')).toEqual({ who: ['Bob', 'Also through an AI or a program'], may: ['Allowed'], does: ['See'], when: ['Which records: still to be said'] })
    on(sees, 'All of them')
    await waitFor(() => { expect(last()).toMatchObject({ when: { all: [asks('get', 'list'), { field: '$actor.id', eq: BOB }] } }) })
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

  it('has no name until somebody gives it one, is called by where it is drawn, and a refusal is not finished without one', async () => {
    const service = world()
    show(service, EDIT)
    await screen.findByRole('table', { name: 'The lines' })
    const line = await more()
    expect(mine()).toBe('Line 4')
    await pick(line, 'Kim')
    fireEvent.click(toggle('What', 'Approve'))
    await waitFor(() => { expect(cells('Line 4')['does']).toEqual(['Approve']) })
    expect(last()).not.toHaveProperty('title')
    expect((await button('Save as a new version')).getAttribute('aria-disabled')).toBe('false')
    // (it stays where it was drawn while it is open, and is called so)
    fireEvent.click(toggle('May they?', 'Refused'))
    await waitFor(() => { expect(cells('Line 4')['may']).toEqual(['Refused']) })
    expect(document.getElementById((await button('Save as a new version')).getAttribute('aria-describedby') ?? '')?.textContent).toContain('“Line 4” is not finished')
    await press('Done')
    await waitFor(() => { expect(cells('Line 2')['may']).toEqual(['Refused']) })
    const again = await choose('Line 2')
    const name = within(again).getByRole('textbox', { name: 'What this line is called' })
    expect(document.getElementById(name.getAttribute('aria-describedby') ?? '')?.textContent).toBe('Whoever is refused reads this.')
    fireEvent.change(name, { target: { value: 'Kim does not approve' } })
    await press('Save as a new version')
    await waitFor(() => { expect(service.posts()).toHaveLength(1) })
    expect(rowsIn(service.posts()[0]?.['table']).at(-1)).toMatchObject({ title: 'Kim does not approve', then: { effect: 'deny' } })
  })

  // An app with flows, and a list of people that owners alone may write.
  const [OF_MEMBERS, MEMBERS] = [uuid(7), uuid(17)]
  const MEMBER = [{ name: 'account_id', type: 'ref', label: 'Account', options: { href: '/users', value: 'id' } }, { name: 'position', type: 'string', options: ['manager', 'helper'] }]
  const withLists = (of: unknown) => world({
    table: of, rules: [rule(RULE, FIRST), rule(OF_MEMBERS, MEMBERS, { resource: 'member', name: 'member' })], versions: [version(FIRST, RULE, of), version(MEMBERS, OF_MEMBERS, permission([row('owners', 'allow', { field: '$actor.owner', eq: true })]))],
    answers: (a) => {
      const members = [{ id: 'list_members', name: 'list', resource: 'member', path: '/members' }, { id: 'create_member', name: 'create', resource: 'member', path: '/members', fields: MEMBER }]
      if (a.path === '/flows') return collectionOf('/flows', [{ name: 'title', type: 'string', title: true }], [{ id: LATE, title: 'Late invoices' }])
      if (a.path === '/decision_versions' && a.query.has('id_in')) return { body: { items: [version(MEMBERS, OF_MEMBERS, permission([row('owners', 'allow', { field: '$actor.owner', eq: true })]))] } }
      if (a.path !== '/catalogue.json') return undefined
      if (a.query.get('view') === 'templates') return { body: { resource: 'invoice', templates: [], steps: [], parts: [], people: { lists: [{ resource: 'member', edge: 'account_id', only: [{ field: 'position' }] }] } } }
      if (a.query.get('view') === 'compact') return { body: { resources: [...CATALOGUE.resources, { name: 'flow', actor: true }, { name: 'member' }], operations: [...CATALOGUE.operations, { id: 'list_flows', name: 'list', resource: 'flow', path: '/flows' }, ...members] } }
      return a.query.get('resource') === 'member' && a.query.get('view') === null ? { body: { resources: [{ name: 'member' }], operations: members } } : undefined
    },
  })
  const appWithLists: UIConfig = { ...appWithFlows, shut: { ...config.shut, member: link('/members', 'Members', 'member') } }
  /** What looks chosen in the line that is open, and what its row says. */
  const chosenNow = () => {
    const open = document.querySelector('[data-chosen]')
    const label = (one: Element) => `${one.closest('[aria-label]:not(button)')?.getAttribute('aria-label') ?? ''}: ${one.textContent === '' ? (document.getElementById(one.getAttribute('aria-labelledby') ?? '')?.textContent ?? '') : one.textContent}`.replace(/^Line \d/, 'Line')
    return { looks: [...(open?.querySelectorAll('[aria-pressed="true"], [role="radio"][aria-checked="true"]') ?? [])].map(label), says: open?.closest('tr')?.previousElementSibling?.textContent.replace(/^Line \d/, 'Line') }
  }
  it.each([['that was there', false], ['that is new', true]] as const)('%s looks as it is, whatever is pressed in its cells: what is chosen is in the table, or does not look chosen', { timeout: 90_000 }, async (_, isNew) => {
    const PEOPLE = { name: 'people', value: { count: { resource: 'member', where: { field: 'account_id', eq: { ref: '$actor.id' } } } } }
    const votes = { name: 'votes', value: { count: { resource: 'approval', where: { all: [{ field: 'approval_request_id', eq: { ref: '$request.approval_request' } }, { field: 'verdict', eq: 'approve' }, { field: 'by_author', eq: false }, { field: 'created_kind', eq: 'person' }] } } } }
    const waits = { any: [{ field: '$request.approval_request', eq: null }, { field: '$input.votes', lt: 1 }] }
    const service = withLists(permission([row('bobs', 'allow', { all: [asks('approve'), { field: '$actor.id', eq: BOB }, PERSON, { field: 'status', in: ['draft'] }, amount('lte', 100)] }), row('list', 'allow', { all: [asks('get'), { field: '$input.people', gte: 1 }] }), row('waits', 'deny', { all: [asks('approve'), waits] })], [PEOPLE, votes]))
    const open = async (key: string) => {
      show(service, EDIT, appWithLists)
      const at = await waitFor(() => document.querySelector<HTMLElement>(`[data-line="${key}"]`) ?? expect.fail(key))
      fireEvent.click(at)
      // (the lists that it may choose from have been read)
      await waitFor(() => { expect(toggle('Who', 'People in a list')).toBeTruthy() })
      await waitFor(() => { expect(document.querySelector('[data-chosen] [data-slot="skeleton"]')).toBeNull() })
    }
    const keys = ['bobs', 'list', 'waits']
    if (isNew) {
      keys.length = 0
      for (const may of ['Allowed', 'Needs a yes']) {
        show(service, EDIT, appWithLists)
        await screen.findByRole('table', { name: 'The lines' })
        await press('Add a line')
        await waitFor(() => { expect(toggle('Who', 'People in a list')).toBeTruthy() })
        fireEvent.click(toggle('Who', 'Everybody'))
        fireEvent.click(toggle('What', 'Approve'))
        fireEvent.click(toggle('May they?', may))
        await waitFor(() => { expect(pressed('May they?')).toEqual([may]) })
        keys.push(String(last()?.['key']))
      }
    }
    const begun = ruleDraftOf(config.user.mark, RULE)
    const SOME = '[data-chosen] fieldset[aria-label] > button[aria-pressed]:not([aria-disabled="true"]), [data-chosen] [role="radio"]'
    let n = 0
    for (const key of keys) for (let k = 0, all = 1; k < all; k++) {
      dropDraftOfOthers('nobody')
      if (begun !== undefined) keepRuleDrafts(config.user.mark, new Map([[RULE, begun]]))
      await open(key)
      const some = [...document.querySelectorAll<HTMLElement>(SOME)]
      all = some.length
      const one = some[k] ?? expect.fail(String(k))
      const why = `${key}: ${one.closest('[aria-label]:not(button)')?.getAttribute('aria-label') ?? ''}: ${one.textContent}`
      fireEvent.click(one)
      await new Promise((done) => { setTimeout(done, 5) })
      await waitFor(() => { expect(document.querySelector('[data-chosen] [data-slot="skeleton"]')).toBeNull() })
      const now = chosenNow()
      await open(key)
      await waitFor(() => { expect(chosenNow(), why).toEqual(now) })
      n++
    }
    expect(n).toBeGreaterThan(30)
  })
  it('whose yes is that of the people in a list is not finished until the list is chosen, or anybody is again, and is kept so', async () => {
    const service = withLists(permission([row('all-read', 'allow', asks('get', 'list'))]))
    show(service, EDIT, appWithLists)
    await screen.findByRole('table', { name: 'The lines' })
    const line = await more()
    fireEvent.click(toggle('Who', 'Everybody'))
    fireEvent.click(toggle('What', 'Approve'))
    fireEvent.click(toggle('May they?', 'Needs a yes'))
    const save = async () => (await button('Save as a new version')).getAttribute('aria-disabled')
    fireEvent.change(within(line).getByRole('textbox', { name: 'What this line is called' }), { target: { value: 'Two of us' } })
    await waitFor(async () => { expect(await save()).toBe('false') })
    const before = canonicalJson(rowsNow())
    const voters = () => canonicalJson((parseJson(ruleDraftOf(config.user.mark, RULE)?.table ?? '{}') as Json)['inputs'])
    const anybody = voters()
    const list = () => within(line).findByRole('radio', { name: 'Of the people in a list alone' })
    fireEvent.click(await list())
    await waitFor(async () => { expect(await save()).toBe('true') })
    await press('Check')
    expect(await screen.findByText('It is still to be said in which list whoever says yes has to be.')).toBeTruthy()
    // another choice beside it leaves it open, and so does a page that is loaded anew
    fireEvent.change(within(line).getByRole('textbox', { name: 'How many have to say yes?' }), { target: { value: '2' } })
    expect(await save()).toBe('true')
    fireEvent.change(within(line).getByRole('textbox', { name: 'How many have to say yes?' }), { target: { value: '1' } })
    show(service, EDIT, appWithLists)
    await screen.findByRole('table', { name: 'The lines' })
    expect(await save()).toBe('true')
    const again = await choose('Two of us')
    expect((await within(again).findByRole('radio', { name: 'Of the people in a list alone' })).getAttribute('aria-checked')).toBe('true')
    // one list, and those of one word in it: never anybody in between
    const seen: string[] = []
    const members = async (name: string, value: string) => { fireEvent.change(await within(again).findByRole('combobox', { name }), { target: { value } }); await waitFor(() => { expect(voters()).not.toBe(seen.at(-1)) }); seen.push(voters()) }
    await members('The list', 'member account_id')
    expect(await save()).toBe('false')
    await members('Who of them', 'position manager')
    expect(within(again).getByRole<HTMLSelectElement>('combobox', { name: 'Who of them' }).value).toBe('position manager')
    await members('Who of them', '')
    for (const one of seen) expect(one).toContain('"values":{"field":"account_id"')
    await members('The list', '')
    expect(await save()).toBe('true')
    fireEvent.click(within(again).getByRole('radio', { name: 'Of anybody who may give one' }))
    await waitFor(async () => { expect(await save()).toBe('false') })
    expect([canonicalJson(rowsNow()), voters()]).toEqual([before, anybody])
  })

  it('that waits for a list, taken away before one is chosen, leaves a rule that can be saved', async () => {
    show(withLists(permission([row('all-read', 'allow', asks('get', 'list'))])), EDIT, appWithLists)
    await screen.findByRole('table', { name: 'The lines' })
    const line = await more()
    fireEvent.click(toggle('Who', 'Everybody'))
    fireEvent.click(toggle('What', 'Approve'))
    fireEvent.click(toggle('May they?', 'Needs a yes'))
    fireEvent.click(await within(line).findByRole('radio', { name: 'Of the people in a list alone' }))
    await waitFor(() => { expect(line.textContent).toContain('No list is chosen yet') })
    await press('Take this line away')
    await waitFor(() => { expect(main()).toContain('Nothing changed yet') })
    expect(isKept()).toBe(false)
  })

  it('for everybody is one by a press that says so, and says it', async () => {
    show(world(), EDIT)
    const line = await choose('Bob approves')
    expect(line.textContent).not.toContain('verybody who signs in')
    on(line, 'Everybody')
    await waitFor(() => { expect(line.textContent).toContain('Everybody of that kind.') })
    expect(cells('Bob approves')['who']).toEqual(['Everybody', 'Also through an AI'])
    expect(rowsNow()[1]?.['when']).toMatchObject({ all: [asks('approve'), amount('lte', 100), { field: '$old.amount', lte: 100 }, { field: '$request.kind', in: ['person', 'agent'] }] })
  })

  it('keeps what stands under “Advanced” of whom it is for, whoever is chosen, and says so', async () => {
    const either = { any: [{ field: '$actor.owner', eq: true }, { field: '$actor.id', eq: KIM }] }
    show(world({ table: permission([row('some', 'allow', { all: [asks('get'), either] })]) }), EDIT)
    const line = await choose('Some')
    expect(line.textContent).toContain('What stands here has to be so too, whomever you choose above.')
    on(line, 'Owners')
    await waitFor(() => { expect(cells('Some')['who']).toEqual(['Owners', 'Also through an AI or a program', 'Any of 2']) })
    expect(rowsNow()[0]?.['when']).toEqual({ all: [asks('get'), either, { field: '$actor.owner', eq: true }] })
    // (pressed, it says all of itself)
    fireEvent.click(screen.getByRole('button', { name: 'Any of 2' }))
    expect((await screen.findByRole('dialog', { name: 'Any of 2' })).textContent).toBe('Any of theseOwner of the app: yesThe one who asks: Kim')
  })

  it('shows each part of whom it is for that has no button, to be taken away', async () => {
    show(world({ table: permission([row('some', 'allow', { all: [asks('get'), { field: '$request.kind', ne: 'person' }, { field: '$actor.present', eq: true }, { field: '$actor.owner', ne: true }] })]) }), EDIT)
    const line = await choose('Some')
    expect(pressed0('Who')).toEqual([])
    expect(within(line).getAllByRole('button', { name: /^Take this condition away: / })).toHaveLength(3)
    fireEvent.click(within(line).getByRole('button', { name: 'Take this condition away: The kind of the one who asks: not a person' }))
    await waitFor(() => { expect(pressed('Who')).toEqual(['Everybody']) })
    expect(rowsNow()[0]?.['when']).toEqual({ all: [asks('get'), { field: '$actor.present', eq: true }, { field: '$actor.owner', ne: true }] })
  })

  it('names two cards of one field each by all that it says, and what takes them away too', async () => {
    show(world({ table: permission([row('some', 'allow', { all: [asks('get'), amount('gte', 100), amount('lte', 500)] })]) }), EDIT)
    const line = await choose('Some')
    for (const name of ['Amount ≥ 100', 'Amount ≤ 500']) {
      expect(within(line).getByRole('group', { name })).toBeTruthy()
      expect(within(line).getByRole('button', { name: `Take this condition away: ${name}` })).toBeTruthy()
    }
  })

  it('that refuses says of what has no such number what becomes of it, and says another thing when that is pressed', async () => {
    show(world({ table: permission([row('some', 'deny', { all: [asks('get'), { any: [amount('eq', null), amount('gt', 500)] }] })]) }), EDIT)
    const line = await choose('Some')
    on(line, 'Or one where “Amount” is empty')
    await waitFor(() => { expect(cells('Some')['when']).toEqual(['Amount > 500', 'Amount: not empty']) })
    expect(line.textContent).toContain('One where “Amount” is empty is not refused by this.')
    expect(line.textContent).not.toContain('counts it as refused')
    fireEvent.click(within(line).getByRole('button', { name: 'Take this condition away: Amount: not empty' }))
    await waitFor(() => { expect(line.textContent).toContain('Where “Amount” is empty, nobody can tell, and a line that refuses counts it as refused.') })
  })

  it('that takes a step beside opening says that it has no limit, and is parted by one press; one that was there is left in peace', async () => {
    const WRITERS = readable('$request.writers', '[]string', ['intersects', 'has'], { refused: { bare: ['get', 'list', 'create'] } })
    const table = permission([row('both', 'allow', { all: [asks('get', 'list', 'approve'), { field: '$actor.id', eq: BOB }] })])
    show(world({ table, answers: (a) => (a.path === '/catalogue.json' && a.query.get('view') === 'rule' && a.query.get('resource') === 'invoice' ? { body: { resource: 'invoice', names: [...NAMES, WRITERS] } } : undefined) }), EDIT)
    expect((await choose('Both')).textContent).not.toContain('has no limit')
    const line = await more()
    await pick(line, 'Kim')
    fireEvent.click(toggle('What', 'See'))
    await waitFor(() => { expect(pressed('What')).toEqual(['See']) })
    expect(line.textContent).not.toContain('has no limit')
    fireEvent.click(toggle('What', 'Approve'))
    await waitFor(() => { expect(line.textContent).toContain('Whoever may change the invoice and then Approve it has no limit. “Not their own” cannot stand in one line with See, where nobody is told who wrote it.') })
    on(line, 'Amount')
    fireEvent.change(within(line).getByRole('textbox', { name: 'The value' }), { target: { value: '100' } })
    on(line, 'Give See a line of its own, and make this one “Not their own”')
    const NOT = { not: { field: '$request.writers', intersects: { set: [{ ref: '$actor.id' }, { ref: '$actor.via' }] } } }
    await waitFor(() => { expect(rowsNow().slice(-2)).toMatchObject([{ when: { all: [asks('approve'), ...KIMS, PERSON, amount('lte', 100), NOT] } }, { when: { all: [asks('get', 'list'), ...KIMS, PERSON, amount('lte', 100)] } }]) })
    expect(screen.getByRole('region', { name: 'Line 2' }).textContent).not.toMatch(/has no limit|has to see/)
  })

  it('that lists its fields and nests as deep as a save takes it is given to somebody else', async () => {
    const either = { any: [amount('lte', 5), { field: 'status', eq: 'draft' }] }
    show(world({ table: permission([{ ...row('some', 'allow', either), then: { effect: 'allow', fields: ['number'] } }]) }), EDIT)
    on(await choose('Some'), 'Owners')
    await waitFor(() => { expect(rowsNow()[0]?.['when']).toEqual({ all: [either, { field: '$actor.owner', eq: true }] }) })
  })

  it('that stands too deep in itself takes nothing more, and says so', async () => {
    const deep = { any: [{ all: [asks('get'), { any: [amount('gt', 1), { field: 'number', eq: 'x' }] }] }, { field: 'status', eq: 'draft' }] }
    show(world({ table: permission([row('deep', 'allow', deep)]) }), EDIT)
    const line = await choose('Deep')
    on(line, 'Owners')
    expect(await screen.findByText('Nothing was changed: the conditions of this line stand too deep in each other for that. Two lines can say the same.')).toBeTruthy()
    expect(isKept()).toBe(false)
  })

  it('whose step writes the field that it compares is told that it never holds, and compares it before the change', async () => {
    const isDraft = { field: 'status', eq: 'draft' }
    show(world({ table: permission([row('one', 'allow', { all: [asks('approve'), isDraft] }), row('two', 'allow', { all: [asks('approve', 'get'), isDraft] }), row('three', 'deny', { all: [asks('approve'), isDraft] })]) }), EDIT)
    const never = 'Approve sets “Status” to “Approved”, and a line has to be so before and after it: this is never so.'
    expect((await choose('Three')).textContent).not.toContain(never)
    const two = await choose('Two')
    expect(two.textContent).toContain(`${never}Give Approve a line of its own.`)
    expect(within(two).queryByRole('button', { name: 'Compare it before the change' })).toBeNull()
    const one = await choose('One')
    expect(one.textContent).toContain(never)
    fireEvent.click(within(one).getByRole('button', { name: 'Compare it before the change' }))
    await waitFor(() => { expect(cells('One')['when']).toEqual(['Status before: Draft']) })
    expect(one.textContent).not.toContain(never)
    expect(rowsNow()[0]?.['when']).toEqual({ all: [asks('approve'), { field: '$old.status', eq: 'draft' }] })
  })

  it('has its key in the exact text of it alone', async () => {
    show(world({ table: permission([row('owners', 'allow', asks('get'), { title: 'Owners' }), row('line-krxcmj', 'allow', asks('list'), { title: 'Helpers' }), row('line-bcdfgh', 'allow', asks('approve')), row('small', 'allow', asks('create'), { title: 'Up to 100' })]) }), EDIT)
    const line = await choose('Up to 100')
    const names = [...document.querySelectorAll('[data-line]')].map((one) => one.textContent)
    expect(names).toEqual(['Owners', 'Helpers', 'Line 3', 'Up to 100'])
    fireEvent.click(within(line).getByRole('button', { name: 'Exactly as it is written' }))
    await waitFor(() => { expect(line.textContent).toContain('"small"') })
  })

  it('that is taken away gives the keyboard to the one that stood behind it, and Undo to it again', async () => {
    show(world({ table: permission([row('a', 'allow', asks('get')), row('b', 'allow', asks('get')), row('c', 'allow', asks('get'))]) }), EDIT)
    const at = (key: string) => waitFor(() => { expect(document.activeElement?.getAttribute('data-line')).toBe(key) })
    await choose('B')
    await press('Take this line away')
    await at('c')
    expect(screen.queryByRole('region', { name: 'C' })).toBeNull()
    // (one that was turned stands where it stood while it is open, and so does what is behind it)
    await choose('A')
    fireEvent.click(toggle('May they?', 'Refused'))
    await waitFor(() => { expect(cells('A')['may']).toEqual(['Refused']) })
    await press('Undo')
    await choose('C')
    fireEvent.click(toggle('May they?', 'Refused'))
    await waitFor(() => { expect(cells('C')['may']).toEqual(['Refused']) })
    await press('Take this line away')
    await at('a')
    fireEvent.click(within((await screen.findByText('“C” was taken away.')).closest<HTMLElement>('output') ?? document.body).getByRole('button', { name: 'Undo' }))
    await at('c')
  })

  it('is copied under a neutral key, and taken away without a question, with the way back beside it', async () => {
    show(world(), EDIT)
    await choose('Bob approves')
    await press('Copy this line')
    await screen.findByRole('region', { name: 'Line 3' }) // (and nobody has named it yet)
    const [, , copy] = rowsNow()
    expect(copy).toEqual({ ...BOBS, key: copy?.['key'] })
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
    await waitFor(() => { expect(screen.getByRole('region', { name: 'All read' }).textContent).toContain('All readRefused by Over 500') })
    expect((await choose('Bob approves')).textContent).not.toContain('opens nothing')
  })

  it('that waits for a yes says what cannot be told, where the two other rules cannot be read, and that the pages ask for a yes to steps alone', async () => {
    const votes = { name: 'votes', value: { count: { resource: 'approval', where: { all: [{ field: 'approval_request_id', eq: { ref: '$request.approval_request' } }, { field: 'verdict', eq: 'approve' }, { field: 'by_author', eq: false }, { field: 'created_kind', eq: 'person' }] } } } }
    const waits = (action: string) => ({ all: [asks(action), amount('gt', 500), { any: [{ field: '$request.approval_request', eq: null }, { field: '$input.votes', lt: 2 }] }] })
    show(world({ table: permission([row('large', 'deny', waits('approve')), row('made', 'deny', waits('create')), row('noes', 'deny', { all: [asks('approve'), { field: '$input.noes', gte: 1 }] })], [votes, { name: 'noes', value: { count: { resource: 'approval', where: { all: [{ field: 'approval_request_id', eq: { ref: '$request.approval_request' } }, { field: 'verdict', eq: 'reject' }] } } } }]) }), EDIT)
    const line = await choose('Large')
    expect(cells('Large')['may']).toEqual(['Needs a yes', '2 yeses'])
    expect(line.textContent).toContain('Any of theseThe request for approval that is cited: emptyvotes < 2votesWorks outCount')
    await waitFor(() => { expect(line.textContent).toContain('Who may ask for this yes cannot be told: that rule could not be read. Who may give it cannot be told: that rule could not be read. Is it somebody else too?') })
    expect(line.textContent).toContain('A no does not hold it back: what counts is the number of yeses.')
    expect(line.textContent).not.toContain('and to nothing else')
    expect((await choose('Made')).textContent).toContain('The page of a record can ask others for a yes to a step or a delete, and to nothing else.')
    const noes = await choose('Noes')
    expect(noes.textContent).not.toContain('others have said yes')
    expect(cells('Noes')['may']).toEqual(['Refused'])
  })

  it('of a table of values has none of this', async () => {
    const values = { hit: 'FIRST', inputs: [{ name: 'n', type: 'int' }], outputs: [{ name: 'fee', type: 'int' }], rows: [{ key: 'large', when: { field: '$input.n', gte: 10 }, then: { fee: 1 } }] }
    show(world({ rules: [rule(VALUES, OF_VALUES, { resource: undefined, name: 'fees', _controls: { patch: { method: 'PATCH', href: `/decisions/${VALUES}`, type: 'application/merge-patch+json' } } })], versions: [version(OF_VALUES, VALUES, values)] }), `/decision_versions/new?decision_id=${VALUES}`)
    const line = await choose('Large')
    expect(within(line).getByRole('button', { name: 'Change N: 10' })).toBeTruthy()
    for (const name of ['Advanced…', 'Copy this line', 'Take this line away', 'Allowed', 'Add a line']) expect(screen.queryByRole('button', { name })).toBeNull()
  })
})

describe('the box of the conditions', () => {
  const box = (name: string) => screen.findByRole('dialog', { name: `When “${name}” counts` })
  /** The box of the line that is open, at the first of its conditions. */
  async function boxAt(name: string) {
    await press('Advanced…')
    const open = await box(name)
    expect(within(open).queryByRole('button', { name: 'Take away: Something of this is still to be said.' })).toBeNull()
    return open
  }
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
    expect(open.textContent).toContain('None of these')
    expect(open.textContent).toContain('sounds_like')
    expect(within(open).getAllByText('The page has no boxes for this one. It stays as it is written, or you take it away.')).toHaveLength(2)
    fireEvent.click(within(open).getByRole('button', { name: 'Put it in the line' }))
    await waitFor(() => { expect(screen.queryByRole('dialog')).toBeNull() })
    expect(main()).toContain('Nothing changed yet')
    // what stands beside it is changed, and it stays to the letter
    fireEvent.click(within(line).getByRole('button', { name: /^Change: old/ }))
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
    await press('Advanced…')
    const open = await box('All read')
    fireEvent.click(within(open).getByRole('button', { name: /^Whether they are an owner/ }))
    await waitFor(() => { expect(open.textContent).toContain('Owner of the app: yes') })
    show(service, EDIT)
    const again = await box('All read')
    expect(again.textContent).toContain('Owner of the app: yes')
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
    await press('Advanced…')
    const open = await box('All read')
    fireEvent.change(within(open).getByRole('combobox', { name: 'What is compared' }), { target: { value: 'amount' } })
    fireEvent.change(await within(open).findByRole('textbox', { name: 'The value' }), { target: { value: 'many' } })
    fireEvent.click(within(open).getByRole('button', { name: 'Put it in the line' }))
    expect(await within(open).findByText('This condition is not finished. Finish it, or take it away.')).toBeTruthy()
    expect(isKept()).toBe(true)
    fireEvent.change(within(open).getByRole('textbox', { name: 'The value' }), { target: { value: '1,250.50' } })
    fireEvent.change(within(open).getByRole('combobox', { name: 'How it is compared' }), { target: { value: '2' } })
    expect(open.textContent).toContain('Amount ≤ 1,250.5')
    expect(open.textContent).toContain('Where “Amount” is empty, this is not so.')
    fireEvent.click(within(open).getByRole('button', { name: 'Put it in the line' }))
    await waitFor(() => { expect(cells('All read')['when']).toEqual([expect.stringMatching(/^Amount ≤ 1,?250.5$/)]) })
  })

  it('says one number for one condition: while it is open its value is in its box alone', async () => {
    show(world(), EDIT)
    await choose('Over 500')
    const open = await boxAt('Over 500')
    expect(within(open).queryByRole('button', { name: 'Change Amount: 500' })).toBeNull()
    fireEvent.change(within(open).getByRole('textbox', { name: 'The value' }), { target: { value: '700' } })
    expect(open.textContent).toContain('Amount > 700')
    fireEvent.click(within(open).getByRole('button', { name: /^Done: / }))
    expect(within(open).getByRole('button', { name: 'Change Amount: 700' })).toBeTruthy()
  })

  it('takes back its own changes one by one, a number that is typed as one, and the second press of a double one takes nothing', async () => {
    show(world(), EDIT)
    await choose('Bob approves')
    await press('Advanced…')
    const open = await box('Bob approves')
    const undo = within(open).getByRole('button', { name: 'Undo' })
    expect(undo.getAttribute('aria-disabled')).toBe('true')
    for (const value of ['2', '25', '250']) fireEvent.change(within(open).getByRole('textbox', { name: 'The value' }), { target: { value } })
    const [bin] = within(open).getAllByRole('button', { name: /^Take away: Amount ≤/ })
    fireEvent.click(bin ?? open, { detail: 1 })
    expect(open.textContent).not.toContain('250')
    // (what stood behind it is under the same button now)
    expect(bin?.getAttribute('aria-label')).toBe('Take away: Amount before ≤ 100')
    fireEvent.click(bin ?? open, { detail: 2 })
    expect(open.querySelectorAll('[data-piece]')).toHaveLength(2)
    fireEvent.click(undo)
    expect(open.textContent).toContain('Amount ≤ 250')
    fireEvent.click(undo)
    expect(open.textContent).toContain('Amount ≤ 100')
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
    await press('Advanced…')
    fireEvent.click(within(await box('Few')).getByRole('button', { name: 'Add a condition' }))
    expect(isKept()).toBe(false)
    fireEvent.keyDown(await box('Few'), { key: 'Escape' })
    await waitFor(() => { expect(screen.queryByRole('dialog')).toBeNull() })
    fireEvent.click(within(line).getByRole('button', { name: 'Advanced…' }))
    const open = await box('Few')
    fireEvent.click(within(open).getByRole('button', { name: 'Add a condition' }))
    fireEvent.click(within(open).getByRole('button', { name: 'Take away: Something of this is still to be said.' }))
    fireEvent.click(within(open).getByRole('button', { name: 'Put it in the line' }))
    await waitFor(() => { expect(screen.queryByRole('dialog')).toBeNull() })
    expect(main()).toContain('Nothing changed yet')
  })

  it('says which values go when one is asked for, and has them again when several are', async () => {
    show(world({ table: permission([row('some', 'allow', { all: [asks('get'), { field: 'status', in: ['draft', 'approved'] }] })]) }), EDIT)
    await choose('Some')
    const open = await boxAt('Some')
    const way = within(open).getByRole<HTMLSelectElement>('combobox', { name: 'How it is compared' })
    const to = (name: string) => { fireEvent.change(way, { target: { value: within(way).getByRole<HTMLOptionElement>('option', { name }).value } }) }
    to('is …')
    expect(open.textContent).toContain('It takes one value, so these are left out: Approved.')
    to('is none of …')
    expect(open.textContent).toContain('Status: none of Draft or Approved')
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
    await waitFor(() => { expect(open.textContent).toContain('Owner of the app: yes') })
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
    await choose('Drafts')
    const open = await boxAt('Drafts')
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
    await choose('Bob approves')
    const open = await boxAt('Bob approves')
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
  it('that somebody gave is to be looked at when the line allows what it refused, until it does not or has another', async () => {
    show(world({ table: permission([row('nobody', 'deny', asks('approve'), { title: 'Nobody approves' })]) }), EDIT)
    const line = await choose('Nobody approves')
    const may = (name: string) => { fireEvent.click(within(within(line).getByRole('group', { name: 'May they?' })).getByRole('button', { name })) }
    const SAYS = 'Look at the name: the line says something else by now.'
    expect(line.textContent).not.toContain(SAYS)
    may('Allowed')
    await waitFor(() => { expect(line.textContent).toContain(SAYS) })
    await press('Undo')
    await waitFor(() => { expect(line.textContent).not.toContain(SAYS) })
    may('Allowed')
    await waitFor(() => { expect(line.textContent).toContain(SAYS) })
    fireEvent.change(within(line).getByRole('textbox', { name: 'What this line is called' }), { target: { value: 'Everybody approves' } })
    await waitFor(() => { expect(line.textContent).not.toContain(SAYS) })
  })

  it('is written over its cells, says who reads it, and that it is to be looked at once the line says another thing; the key stays', async () => {
    const service = world()
    show(service, EDIT)
    const line = await choose('Over 500')
    const name = within(line).getByRole('textbox', { name: 'What this line is called' })
    expect(name.getAttribute('placeholder')).toBe('Over 500')
    expect(line.textContent).toContain('Whoever is refused reads this.')
    for (const typed of ['Hóa đơn ', 'Hóa đơn trên 1000 cần hai người ']) fireEvent.change(name, { target: { value: typed } })
    fireEvent.blur(name)
    expect(line.textContent).not.toContain('Look at the name')
    await press('Save as a new version')
    await waitFor(() => { expect(service.posts()).toHaveLength(1) })
    expect(service.posts()[0]?.['table']).toMatchObject({ rows: [{ key: 'over-500', title: 'Hóa đơn trên 1000 cần hai người' }, {}, {}] })
  })

  it('stands alone wherever a line is named, without its key', async () => {
    const [was, will] = [permission([{ ...LARGE, title: 'Hóa đơn lớn' }]), permission([row('over-500', 'deny', { all: [asks('approve'), amount('gt', 900)] }, { title: 'Hóa đơn lớn' })])]
    const service = world({ versions: [version(FIRST, RULE, was), version(SECOND, RULE, will)] })
    show(service, `/decision_versions/${SECOND}`)
    await screen.findByRole('heading', { level: 2, name: /^What changes/ })
    expect(document.querySelector('dl dt')?.textContent).toBe('Hóa đơn lớnchanged')
    show(service, EDIT)
    const line = await choose('Hóa đơn lớn')
    expect(line.closest('tbody')?.querySelector('[data-line]')?.textContent).toBe('Hóa đơn lớn')
  })

  it('never stands without what the line does where a version is put in force, whatever it says', async () => {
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
      for (const one of said) expect(one.textContent).toContain('RefusedWhatApproveWhenAmount > 500')
    }
    expect(question.textContent).toContain('It has no name of its own.')
  })
})

describe('what was changed', () => {
  it('is there again after the page was loaded anew, with what stood in the open box; each rule has its own, and nobody else sees one', async () => {
    const mine = { name: 'mine', value: { count: { resource: 'team', where: { field: 'created_by', eq: { ref: '$actor.id' } } } } }
    const service = world({ table: permission([LARGE, BOBS, row('counts', 'allow', { all: [asks('approve'), { field: '$input.mine', gt: 3 }] })], [mine]) })
    show(service, EDIT)
    retype(await choose('Over 500'), '600')
    await choose('Counts')
    fireEvent.click(screen.getAllByRole('button', { name: /^Change Warnings: 3$|^Change Mine: 3$/ })[0] ?? document.body)
    fireEvent.change(await screen.findByRole('textbox', { name: 'Instead of 3' }), { target: { value: '17' } })
    // (the session ended: the page goes to the sign-in, and comes back to its path and query, which name no line)
    show(service, EDIT)
    expect(await screen.findByRole('region', { name: 'Counts', hidden: true })).toBeTruthy()
    expect((await screen.findByRole<HTMLInputElement>('textbox', { name: 'Instead of 3' })).value).toBe('17')
    expect(document.body.textContent).toContain('What you typed is here again')
    expect(document.body.textContent).toContain('Amount > 600')

    show(service, `/decision_versions/new?decision_id=${OTHER}`)
    await change(await within(await choose('Few')).findByRole('button', { name: /^Change .*: 7$/ }), '8')
    await waitFor(() => { expect(main()).toContain('1 line changed') })
    show(service, `${EDIT}#row-over-500`)
    await waitFor(() => { expect(document.body.textContent).toContain('Amount > 600') })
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
    retype(await choose('Over 500'), '600')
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
    retype(await choose('Over 500'), '600')
    await press('Save as a new version')
    await screen.findByText('Your session has ended')
    signedIn = true
    show(service, EDIT)
    await waitFor(() => { expect(document.body.textContent).toContain('Amount > 600') })
    await press('Save as a new version')
    await waitFor(() => { expect(window.location.pathname).toBe(`/app/decision_versions/${SAVED}`) })
  })

  it('is asked about before the page is left, and is kept', async () => {
    show(world(), EDIT)
    retype(await choose('Over 500'), '600')
    await waitFor(() => { expect(main()).toContain('1 line changed') })
    fireEvent.click(screen.getAllByRole('link', { name: 'Invoices' })[0] ?? document.body)
    expect((await screen.findByRole('alertdialog')).textContent).toContain('It stays in this tab until you save it')
  })

  it('is no change while a box is only open: nothing is asked and nothing is kept', async () => {
    const service = world()
    show(service, EDIT)
    await choose('Over 500')
    await press('Advanced…')
    await screen.findByRole('dialog', { name: 'When “Over 500” counts' })
    expect(isKept()).toBe(false)
    show(service, EDIT)
    await waitFor(() => { expect(main()).toContain('Nothing changed yet') })
    expect(document.body.textContent).not.toContain('What you typed is here again')
  })

  it('that the tab cannot keep is said to be lost, and nothing older comes back in its place', async () => {
    const service = world()
    show(service, EDIT)
    const line = await choose('Over 500')
    retype(line, '600')
    await waitFor(() => { expect(isKept()).toBe(true) })
    const full = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new DOMException('full', 'QuotaExceededError') })
    try {
      retype(line, '700')
      await waitFor(() => { expect(main()).toContain('Amount > 700') })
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
    retype(await choose('Over 500'), '950')
    await waitFor(() => { expect(isKept()).toBe(true) })
    show(service, `${EDIT}&from=${SECOND}`)
    await press('Start over')
    await waitFor(() => { expect(main()).toContain('From “Invoice, version 2” · Nothing changed yet') })
    expect(main()).toContain('Amount > 900')
    expect(isKept()).toBe(false)
  })

  it('goes on where the version it began with does not tell its table any more', async () => {
    const service = world({ versions: [version(FIRST, RULE, TABLE), version(SECOND, RULE, permission([row('over-500', 'deny', amount('gt', 900))]))] })
    show(service, `${EDIT}&from=${SECOND}`)
    retype(await choose('Over 500'), '950')
    await waitFor(() => { expect(isKept()).toBe(true) })
    service.kept.versions[1] = version(SECOND, RULE, undefined)
    show(service, EDIT)
    await waitFor(() => { expect(main()).toContain('Amount > 950') })
    show(service, `${EDIT}&from=${SECOND}`)
    expect(await screen.findByText('You may not read what this version says.')).toBeTruthy()
  })

  it('takes nothing while a save is on its way', async () => {
    const waiting: ((answer: Answer) => void)[] = []
    show(world({ answers: (a) => (a.init.method === 'POST' && a.path === '/decision_versions' ? new Promise<Answer>((answer) => waiting.push(answer)) : undefined) }), EDIT)
    retype(await choose('Over 500'), '600')
    await press('Save as a new version')
    await waitFor(() => { expect(waiting).toHaveLength(1) })
    await press('Undo')
    await press('Back to what is in force')
    expect(main()).toContain('Amount > 600')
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
    retype(await choose('Over 500'), '600')
    await press('Save as a new version')
    await waitFor(() => { expect(document.body.textContent).toContain('The same request is done once at most.') })
    service.kept.versions.push(version(SECOND, RULE, permission([LARGE])))
    service.kept.rules[0] = rule(RULE, SECOND, { version: 4 })
    retype(document.body, '700')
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
    retype(await choose('Over 500'), '600')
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
  retype(await choose('Over 500'), '600')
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
    retype(await choose('Over 500'), '600')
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
    await waitFor(() => { expect(told.textContent).toMatch(/Amount > 500.*Amount > 900/) })
    fireEvent.click(within(told).getByRole('button', { name: 'Go on with mine' }))
    await press('Save as a new version')
    await waitFor(() => { expect(service.posts()).toHaveLength(1) })
    expect(canonicalJson(service.posts()[0]?.['table'])).toBe(canonicalJson(TABLE).replace('"gt":500', '"gt":600'))
  })

  it('is what the change begins from again, when they want it, and nothing of the two is mixed', async () => {
    const { service, told } = await between()
    fireEvent.click(within(told).getByRole('button', { name: /^Start again from/ }))
    await waitFor(() => { expect(main()).toContain('Nothing changed yet') })
    expect(main()).toContain('Amount > 900')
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
    retype(await choose('Over 500'), '600')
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
    retype(await choose('Over 500'), '600')
    await press('Check')
    return service
  }

  it('asks the service for a dry run of the save, and says that it can be saved and not that it is right', async () => {
    const service = await checked({ body: { dry_run: true, results: [{ op: 'create', status: 201, record: { warnings: [{ code: 'row_idle', field: '/rows/2', detail: 'x', by: ['over-500'] }] } }] } })
    expect(await screen.findByText('It can be saved. Read what it changes after that.')).toBeTruthy()
    expect(document.body.textContent).toContain('All readRefused by Over 500')
    const [sent] = service.asked.filter(({ path }) => path === '/batch').map(bodyOf)
    expect(sent).toMatchObject({ dry_run: true, operations: [{ resource: 'decision_versions', op: 'create', body: { decision_id: RULE } }] })
    expect(service.posts()).toEqual([])
    // what is changed after it was not checked
    retype(document.body, '700')
    await waitFor(() => { expect(screen.queryByText(/It can be saved/)).toBeNull() })
  })

  it('that was asked before another change says nothing of what there is now', async () => {
    const waiting: ((answer: Answer) => void)[] = []
    const service = world({ answers: (a) => (a.path === '/batch' ? new Promise<Answer>((answer) => waiting.push(answer)) : undefined) })
    show(service, EDIT)
    const line = await choose('Over 500')
    retype(line, '600')
    await press('Check')
    await waitFor(() => { expect(waiting).toHaveLength(1) })
    retype(line, '700')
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
    await waitFor(() => { expect(document.activeElement).toBe(within(line).getAllByRole('textbox', { name: 'The value' })[1]) })
  })

  it.each([['no answer', { status: 503, body: { status: 503, title: 'Unavailable', code: 'timeout' } }], ['an answer that is of no dry run', { body: { results: [{ op: 'create', status: 201 }] } }]] as const)('says that nothing was checked after %s', async (_, answer) => {
    await checked(answer)
    expect(await screen.findByText('It was not checked.')).toBeTruthy()
    expect(screen.queryByText(/It can be saved/)).toBeNull()
  })
})

describe('the page of a version that takes the place of another', () => {
  const NEXT = permission([row('over-500', 'deny', { all: [asks('approve'), amount('gt', 900)] })])
  const HEADS = ['What changes: 1 line', 'Who this change could affect', 'Nobody can meet its conditions.', 'Put in force…', 'It works as it is written', 'The whole version']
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
    ['a name comes', '/users', true, undefined, 'BobHow they comeIn personNot an owner'],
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
    retype(await choose('Over 500'), '600')
    await waitFor(() => { expect(main()).toContain('1 line changed') })
    show(service, `${EDIT}&from=${SECOND}`)
    expect(await screen.findByText('You had begun already, from “Invoice, version 1”.')).toBeTruthy()
    await waitFor(() => { expect(main()).toContain('Amount > 600') })
    await press('Start again from “Invoice, version 2”')
    await waitFor(() => { expect(main()).toContain('Amount > 900') })
    await press('Undo') // (nothing was lost by that)
    await waitFor(() => { expect(main()).toContain('Amount > 600') })
  })

  it('and a version that is not in force can be gone on from, and has a form of its own without a rule', async () => {
    const service = world({ versions: [version(FIRST, RULE, TABLE), version(SECOND, RULE, permission([row('over-500', 'deny', amount('gt', 900))]))] })
    show(service, `/decision_versions/${SECOND}`)
    fireEvent.click(await screen.findByRole('link', { name: 'Go on from this one' }))
    await waitFor(() => { expect(main()).toContain('Amount > 900') })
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

  it('is listed with what it counts and the lines that read it, which are changed by one change, said before, and it is not taken away under them', async () => {
    const service = counting({ table: TWO })
    show(service, EDIT, withWarnings)
    const item = within(await list()).getByRole('listitem')
    expect(item.textContent).toContain('warningsWorks outCountListwarningsOnly thoseWhoseUser: This invoice · Maker')
    expect(item.textContent).toContain('Read by “Large” and “Few”.')
    const take = within(item).getByRole('button', { name: 'Take away: warnings' })
    expect(take.getAttribute('aria-disabled')).toBe('true')
    fireEvent.click(take)
    expect(main()).toContain('Nothing changed yet')

    fireEvent.click(within(item).getByRole('button', { name: 'Change: warnings' }))
    const box = await open()
    expect(box.textContent).toContain('2 lines read it, and change with it: “Large” and “Few”.')
    const radio = await within(box).findByRole('radio', { name: 'User: The one who asks' })
    expect(within(box).getByRole('radio', { name: 'User: This invoice · Maker' }).getAttribute('aria-checked')).toBe('true')
    fireEvent.click(radio)
    await waitFor(() => { expect(box.querySelector('[data-drawn]')?.textContent).toContain('User: The one who asks') })
    // (it is there again after the page was loaded anew)
    show(service, EDIT, withWarnings)
    const again = await open()
    await waitFor(() => { expect(again.querySelector('[data-drawn]')?.textContent).toContain('User: The one who asks') })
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
    fireEvent.click(within(line).getByRole('button', { name: 'Advanced…' }))
    fireEvent.click(await button('Count or add up…'))
    const box = await open()
    fireEvent.click(within(box).getByRole('button', { name: 'Warnings' }))
    await within(box).findByRole('radio', { name: 'User: The one who asks' })
    expect(within(box).getAllByRole('radio').map((one) => [one.getAttribute('aria-checked'), one.parentElement?.parentElement?.textContent])).toEqual([['false', 'User: The one who asks'], ['false', 'User: This invoice · Maker'], ['false', 'Maker: The one who asks'], ['false', 'All warnings, whoever they are about']])
    // (what the service refuses for each invoice is not there, and nobody is told of it: an owner can do nothing with that)
    fireEvent.click(within(box).getByRole('button', { name: 'Use this number' }))
    expect((await within(box).findByRole('alert')).textContent).toBe('Say whose they are first.')
    fireEvent.click(within(box).getByRole('radio', { name: 'User: This invoice · Maker' }))
    fireEvent.change(await within(box).findByRole('combobox', { name: 'The record' }), { target: { value: uuid(31) } })
    await waitFor(() => { expect(box.querySelector('[data-number]')?.textContent).toBe('3') }, { timeout: 5000 })
    // a sum over what may be empty is said, and put right by one press
    fireEvent.click(within(box).getByRole('button', { name: 'The sum of a number of theirs' }))
    expect(box.textContent).toContain('If “Points” is empty for one of them, there is no number, and a line that refuses will refuse everybody it is about.')
    fireEvent.click(within(box).getByRole('button', { name: 'Only those that have one' }))
    await waitFor(() => { expect(box.textContent).not.toContain('“Points” is empty') })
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
    await waitFor(() => { expect(main()).toContain('points of warnings > 9') })
    expect(cells('Over 500')['when']).toEqual(['Amount > 500', 'Advanced'])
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
    retype(line, '200')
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
