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
import { dropDraftForGood, dropDraftOfOthers, ruleDraftOf } from './logic/drafts'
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
    { id: 'create_invoice', name: 'create', resource: 'invoice', path: '/invoices', fields: FIELDS },
    { id: 'list_decisions', name: 'list', resource: 'decision', path: '/decisions' },
    { id: 'list_users', name: 'list', resource: 'user', path: '/users' },
  ],
}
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
    expect(screen.getAllByRole('button', { name: 'Change 3, the size', hidden: true }).map((one) => one.getAttribute('aria-expanded'))).toEqual(['true', 'false'])
    fireEvent.submit(screen.getByRole('textbox', { name: 'Instead of 3' }))
    await waitFor(() => { expect(main()).toContain('1 line changed') })
    expect(main().split('is above 4')).toHaveLength(5) // (twice in the list, and twice in the line)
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
