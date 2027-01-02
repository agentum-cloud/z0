// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
// The page on which a flow is built, in the whole app, against a service whose catalogue and whose rule a test may take away. The way of an owner through a real app, and through
// the driver, is e2e/build.spec.ts.
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { readFileSync, readdirSync } from 'node:fs'
import { join } from 'node:path'
import { toast } from 'sonner'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import golden from '../../testdata/config.golden.json'
import { standInForABrowser, typeIn } from './__fixtures__/browser'
import { type Answer, type Asked, collectionOf, problemOf, serve } from './__fixtures__/service'
import { App } from './app'
import type { UIConfig } from './config'
import { dropDraftOfOthers, ruleDraftOf } from './logic/drafts'
import { words } from './logic/fields'
import { canonicalJson, parseJson } from './sdk'

type Json = Readonly<Record<string, unknown>>
const uuid = (n: number) => `${String(n).padStart(8, '0')}-0000-4000-8000-000000000000`
const [ME, FLOW, RULE, ACTIVE, FIRST, SECOND, SAVED] = [uuid(1), uuid(2), uuid(3), uuid(4), uuid(5), uuid(6), uuid(7)]
const link = (path: string, label: string, one: string) => ({ path, label, one })
const config: UIConfig = { ...golden, user: { ...golden.user, id: ME }, menus: [{ group: '', icon: '', system: false, links: [link('/parcels', 'Parcels', 'parcel'), link('/vans', 'Vans', 'van')] }, { group: '', icon: '', system: true, links: [link('/flows', 'Flows', 'flow'), link('/decisions', 'Rules', 'rule')] }], lists: [link('/flow_versions', 'Versions of the flows', 'version of a flow')] }

beforeEach(() => {
  standInForABrowser()
  window.innerWidth = 1280
  dropDraftOfOthers('nobody') // (of the test before)
})
afterEach(() => {
  toast.dismiss()
  cleanup()
})

const STATE = { name: 'place', type: 'string', label: 'Where it is', options: ['shop', 'road', 'home', 'lost'], default: 'shop', strict: true }
const PARCEL = [{ name: 'name', type: 'string', title: true, required: true }, { name: 'weight', type: 'int' }, { name: 'note', type: 'text' }, { name: 'van_id', type: 'ref', options: { href: '/vans', value: 'id' } }, { name: 'due', type: 'time' }, STATE]
const move = (name: string, to: string, from: readonly string[], more: object = {}) => ({ id: `${name}_parcel`, name, resource: 'parcel', path: `/parcels/{id}/${name}`, op: 'patch', effect: 'write', sets: 'place', to, from, flow: ['start', 'step'], ...more })
const loose = (fields: readonly { name: string }[]) => fields.map((one) => ({ ...one, required: undefined }))
const OPERATIONS = [
  { id: 'list_parcels', name: 'list', resource: 'parcel', path: '/parcels', flow: ['step'] },
  { id: 'get_parcel', name: 'get', resource: 'parcel', path: '/parcels/{id}', flow: ['step'] },
  { id: 'create_parcel', name: 'create', resource: 'parcel', path: '/parcels', fields: PARCEL, flow: ['start', 'step'] },
  { id: 'patch_parcel', name: 'patch', resource: 'parcel', path: '/parcels/{id}', fields: loose(PARCEL), flow: ['start', 'step'] },
  { id: 'delete_parcel', name: 'delete', resource: 'parcel', path: '/parcels/{id}', op: 'delete', flow: ['start', 'step'] },
  move('send', 'road', ['shop']),
  move('deliver', 'home', ['road']),
  move('give_up', 'lost', ['shop', 'road'], { input: ['note'], fields: [{ name: 'note', type: 'text' }] }),
  move('write_off', 'lost', ['shop'], { input: ['note'], fields: [{ name: 'note', type: 'text', required: true }] }),
  { id: 'list_vans', name: 'list', resource: 'van', path: '/vans', flow: ['step'] },
  { id: 'get_van', name: 'get', resource: 'van', path: '/vans/{id}', flow: ['step'] },
  { id: 'pack_van', name: 'pack', resource: 'van', path: '/vans/{id}/pack', fields: [{ name: 'plan', type: 'json', required: true }], flow: ['step'] },
  { id: 'create_van', name: 'create', resource: 'van', path: '/vans', fields: [{ name: 'plate', type: 'string', title: true, required: true }, { name: 'key', type: 'string', writeOnly: true, required: true }, { name: 'seats', type: 'int' }], flow: ['start', 'step'] },
  // (the engine's own, which no flow starts from and none calls)
  { id: 'list_errands', name: 'list', resource: 'errand', path: '/errands' },
  { ...move('stop', 'lost', ['shop']), id: 'stop_errand', resource: 'errand', flow: undefined },
  { id: 'evaluate_decision', name: 'evaluate', resource: 'decision', path: '/decisions/{id}/evaluate', flow: ['step'] },
]
const equal = ['eq', 'ne', 'in', 'not_in']
const ordered = ['eq', 'ne', 'gt', 'gte', 'lt', 'lte']
const readable = (name: string, kind: string, cmps: readonly string[], more: object = {}) => ({ name, kind, cmps, empty: false, places: ['bare', 'old', 'new'], ...more })
const STAMPS = [readable('id', 'ref', equal), readable('created_at', 'time', ordered)]
const NAMES: Readonly<Record<string, readonly object[]>> = {
  parcel: [...STAMPS, readable('name', 'string', equal), readable('weight', 'int', ordered, { empty: true }), readable('note', 'text', ['eq', 'ne'], { empty: true }), readable('van_id', 'ref', equal, { empty: true }), readable('due', 'time', ordered, { empty: true }), readable('place', 'string', equal, { enum: ['shop', 'road', 'home', 'lost'] })],
  van: [...STAMPS, readable('plate', 'string', equal), readable('seats', 'int', ordered, { empty: true })],
}
const row = (key: string, effect: string, when?: unknown, more: object = {}) => ({ key, ...(when === undefined ? {} : { when }), then: { effect }, ...more })
const TABLE = { hit: 'PRIORITY', outputs: [{ name: 'effect', values: ['deny', 'allow'] }], default: { effect: 'deny' }, rows: [row('lost-stays', 'deny', { field: 'place', eq: 'lost' }), row('dear', 'deny', { field: 'weight', gt: 9 }, { title: 'Nothing heavy' }), row('people', 'allow', { field: '$request.kind', eq: 'person' }), row('flow', 'allow', { all: [{ field: '$actor.id', eq: FLOW }, { field: '$request.action', in: ['get', 'give_up'] }] })] }

const version = (id: string, definition: unknown, day: string) => ({ id, version: 1, flow_id: FLOW, definition, created_at: `2026-12-${day}T10:00:00Z`, created_by: ME, created_kind: 'person' })
interface World {
  readonly definition?: unknown
  readonly versions?: Json[]
  readonly active?: string
  readonly answers?: (asked: Asked) => Answer | Promise<Answer> | undefined
}
/** A service whose records a test may change while the page is open. */
function world({ definition, versions, active, answers = () => undefined }: World = {}) {
  const kept = { versions: versions ?? (definition === undefined ? [] : [version(FIRST, definition, '01')]), active: active ?? (definition === undefined ? undefined : FIRST) }
  const { transport, asked } = serve((a) => {
    const given = answers(a)
    if (given !== undefined) return given
    const doc = (body: object) => ({ body: { _links: { self: { href: a.path } }, _fields: [], _controls: {}, ...body } })
    const body = () => parseJson(typeof a.init.body === 'string' ? a.init.body : '{}') as Json
    const one = kept.versions.find(({ id }) => a.path === `/flow_versions/${String(id)}`)
    if (one !== undefined) return doc(one)
    switch (a.path) {
      case '/':
        return doc({ _links: { item: [] }, _controls: { batch: { method: 'POST', href: '/batch', type: 'application/json' } } })
      case '/batch':
        return { body: { dry_run: true, results: [{ op: 'create', status: 201, record: { warnings: [] } }] } }
      case '/catalogue.json':
        if (a.query.get('view') === 'rule') return { body: { names: NAMES[a.query.get('resource') ?? ''] ?? [] } }
        return { body: { resources: ['parcel', 'van', 'errand'].map((name) => ({ name })), operations: OPERATIONS.filter(({ resource }) => [null, resource].includes(a.query.get('resource'))).map((each) => (a.query.get('resource') === null ? { ...each, fields: undefined, sets: undefined, op: undefined } : each)) } }
      case `/flows/${FLOW}`:
        return doc({ id: FLOW, version: 2, name: 'late', title: 'Late parcels', updated_by: ME, updated_at: '2026-12-09T10:00:00Z', ...(kept.active === undefined ? {} : { active_version_id: kept.active }), _controls: { patch: { method: 'PATCH', href: a.path } } })
      case '/flow_versions': {
        if (a.init.method === 'POST') {
          kept.versions.push(version(SAVED, body()['definition'], '10'))
          return { ...doc(kept.versions.at(-1) ?? {}), status: 201 }
        }
        return collectionOf('/flow_versions', [{ name: 'flow_id', type: 'ref', options: { href: '/flows', value: 'id' } }, { name: 'definition', type: 'json', required: true }], kept.versions.toReversed(), undefined, { create: { method: 'POST', href: '/flow_versions', type: 'application/json' } })
      }
      case '/vans':
        return collectionOf('/vans', [{ name: 'plate', type: 'string', title: true }], [{ id: uuid(40), plate: 'AB 12' }])
      case '/decisions':
        return collectionOf('/decisions', [], a.query.get('resource') === 'parcel' ? [{ id: RULE, resource: 'parcel', active_version_id: ACTIVE }] : [])
      case `/decisions/${RULE}`:
        return doc({ id: RULE, resource: 'parcel', active_version_id: ACTIVE })
      case '/decision_versions':
        return collectionOf('/decision_versions', [], [{ id: ACTIVE, decision_id: RULE, table: TABLE, created_at: '2026-12-02T10:00:00Z' }])
      default:
        return problemOf(404, 'Not Found', 'no such record', 'not_found')
    }
  })
  return { kept, asked, transport, posts: () => asked.filter(({ path, init }) => path === '/flow_versions' && init.method === 'POST').map(({ init }) => parseJson(typeof init.body === 'string' ? init.body : '{}') as Json) }
}
async function open(of = world(), path = `/flow_versions/new?flow_id=${FLOW}`) {
  cleanup()
  window.history.replaceState(null, '', `/app${path}`)
  render(<App config={config} transport={of.transport} />)
  await screen.findByRole('list', { name: 'The steps of the flow' })
  return of
}
const steps = () => screen.getByRole('list', { name: 'The steps of the flow' })
const form = () => document.querySelector<HTMLElement>('[data-form]') ?? document.body
const press = (name: string | RegExp, of: HTMLElement = form()) => { fireEvent.click(within(of).getByRole('button', { name })) }
const choose = (name: string, value: string, of: HTMLElement = form()) => { const select = within(of).getByRole<HTMLSelectElement>('combobox', { name }); fireEvent.change(select, { target: { value: [...select.options].find(({ text }) => text === value)?.value ?? expect.fail(`no “${value}” in “${name}”: ${[...select.options].map(({ text }) => text).join(', ')}`) } }) }
const optionsOf = (name: string, of: HTMLElement = form()) => [...within(of).getByRole<HTMLSelectElement>('combobox', { name }).options].map(({ text }) => text)
/** A step from the menu of a plus. */
async function add(after: string, kind: string) {
  fireEvent.keyDown(within(steps()).getByRole('button', { name: after }), { key: 'Enter' })
  fireEvent.click(await screen.findByRole('menuitem', { name: new RegExp(`^${kind}`) }))
  await waitFor(() => { expect(document.activeElement === form() || screen.queryByRole('dialog') !== null).toBe(true) })
}
/** The button that does something takes no press until the question can have been read. */
async function sayYes(question: HTMLElement, name: string) {
  const yes = within(question).getByRole('button', { name })
  await waitFor(() => { expect(yes.getAttribute('aria-disabled')).toBe('false') })
  fireEvent.click(yes)
  await waitFor(() => { expect(screen.queryByRole('alertdialog')).toBeNull() })
}
const go = (name: string | RegExp) => { press(name, steps()) }
/** The definition as it is, by the text of the whole. */
function now(): Json {
  const whole = screen.queryByRole<HTMLTextAreaElement>('textbox', { name: 'The whole flow, as it is written' })
  if (whole === null) fireEvent.click(screen.getAllByRole('button', { name: 'Exactly as it is written' }).at(-1) ?? document.body)
  return parseJson(screen.getByRole<HTMLTextAreaElement>('textbox', { name: 'The whole flow, as it is written' }).value) as Json
}
const save = () => screen.getByRole('button', { name: 'Save as a new version' })
const about = () => document.getElementById(save().getAttribute('aria-describedby') ?? '')?.textContent ?? ''

const LATE = { trigger: { type: 'parcel.create' }, steps: [
  { stepId: 'wait_for_the_parcel', wait: { record: { resource: 'parcel', id: '$input.id' }, until: { field: 'place', in: ['home', 'lost'] }, timeout: '72h' }, expect: ['wait_timeout'] },
  { stepId: 'give_up_parcel', when: { field: '$steps.wait_for_the_parcel.code', ne: null }, operationId: 'give_up_parcel', parameters: { id: '$input.id' }, expect: [{ row: 'dear' }] },
] }

describe('a flow of several steps', () => {
  it('is built from nothing by the screens alone, and saved as what they show', async () => {
    const of = await open()
    // (nobody did anything yet, so nothing is missed before it is asked for)
    expect(about()).toBe('The first version · Nothing changed yet')
    fireEvent.click(save())
    expect(about()).toContain('1 thing is still to be said')
    expect(screen.getByText('It cannot be saved as it is.')).toBeTruthy()
    choose('Started by', 'Parcel')
    expect(optionsOf('What happens to it')).toEqual(['It is made', 'It is changed', 'It is deleted', 'After “Send”', 'After “Deliver”', 'After “Give up”', 'After “Write off”'])
    press('Wait for a state', steps())
    await waitFor(() => { expect(document.activeElement).toBe(form()) })
    expect(within(form()).getByRole('heading', { level: 2 }).textContent).toBe('Wait for the parcel')
    expect(optionsOf('Which record')).toEqual(['Parcel', 'Parcel · Van'])
    // (a new parcel is in the shop: a wait for that would be over at once)
    expect(within(within(form()).getByRole('group', { name: 'Until' })).getAllByRole('button').map((one) => one.textContent)).toEqual(['Road', 'Home', 'Lost'])
    press('Home')
    await add('Add a step after “Wait for the parcel”', 'Call an action')
    const offered = optionsOf('What it does')
    expect(offered).toEqual(['Choose…', 'Send parcel', 'Deliver parcel', 'Give up parcel', 'Write off parcel', 'Look at parcel', 'Change parcel', 'Delete parcel', 'Pack van', 'Look at van', 'Create van'])
    choose('What it does', 'Give up parcel')
    await waitFor(() => { expect(within(form()).getByRole('heading', { level: 2 }).textContent).toBe('Give up parcel') })
    press('The time of “Wait for the parcel” ran out')
    expect(within(form()).getAllByRole('note')[0]?.textContent).toContain('“Give up” does not start from Lost.')
    press('End the wait at Lost too')
    press('Nothing heavy')
    expect(canonicalJson(now())).toBe(canonicalJson(LATE))
    await waitFor(() => { expect(save().getAttribute('aria-disabled')).toBe('false') })
    fireEvent.click(save())
    await waitFor(() => { expect(of.posts()).toHaveLength(1) })
    expect(canonicalJson(of.posts()[0]?.['definition'])).toBe(canonicalJson(LATE))
    await waitFor(() => { expect(window.location.pathname).toBe(`/app/flow_versions/${SAVED}`) })
    expect(ruleDraftOf(config.user.mark, FLOW)).toBeUndefined()
  })

  // (an app that has none of these actions: nothing of what it does not know is lost, whatever is looked at)
  it('of the repository is opened, looked at card by card and left as it was written', async () => {
    const found: { steps: unknown[] }[] = []
    const collect = (value: unknown): void => {
      if (Array.isArray(value)) value.forEach(collect)
      else if (typeof value === 'object' && value !== null) {
        if ('steps' in value && Array.isArray(value.steps) && !('stepId' in value)) found.push(value as { steps: unknown[] })
        Object.values(value).forEach(collect)
      }
    }
    const rules = join(import.meta.dirname, '../../../../examples/erp/internal/erptest/rules')
    for (const file of readdirSync(rules)) if (file.endsWith('.json')) collect(JSON.parse(readFileSync(join(rules, file), 'utf8')))
    expect(found.length).toBeGreaterThan(5)
    for (const definition of found) {
      const of = await open(world({ definition }))
      const cards = [...steps().querySelectorAll<HTMLButtonElement>('button[aria-current], [data-card] > button')]
      expect(cards.length).toBeGreaterThan(definition.steps.length)
      for (const { id } of steps().querySelectorAll('[data-card]')) fireEvent.click(document.getElementById(id)?.querySelector('button') ?? expect.fail(id))
      expect(canonicalJson(now())).toBe(canonicalJson(definition))
      expect(about()).toContain('Nothing changed yet')
      expect(save().getAttribute('aria-disabled')).toBe('true')
      expect(of.posts()).toEqual([])
    }
  }, 60_000)

  const heavy = { field: '$input.weight', gt: 9 }
  const note = (stepId: string, more: object = {}) => ({ stepId, operationId: 'patch_parcel', ...more, parameters: { id: '$input.id' }, requestBody: { note: stepId } })
  const WAYS = { trigger: { type: 'parcel.create' }, steps: [
    { stepId: 'ask', operationId: 'get_van', parameters: { id: '$input.van_id' }, outputs: { plate: '$response.body#/plate' } },
    note('dear', { when: heavy }),
    note('other', { when: { not: heavy } }),
    { stepId: 'last', operationId: 'create_van', requestBody: { plate: '$steps.ask.plate', key: { literal: 'x' } } },
  ] }
  const ids = () => (now()['steps'] as Json[]).map((step) => step['stepId'])

  it('has its ways moved, added to and taken away with their steps, and each of it taken back', async () => {
    await open(world({ definition: WAYS }))
    const ifs = () => within(steps()).getByRole('group', { name: 'If, else' })
    press('Add an “else if”', ifs())
    const box = await screen.findByRole('dialog')
    expect(within(box).getByRole('button', { name: 'Add an “else if”' }).getAttribute('aria-disabled') ?? 'true').toBe('true')
    fireEvent.keyDown(box, { key: 'Escape' })
    await waitFor(() => { expect(screen.queryByRole('dialog')).toBeNull() })
    expect(canonicalJson(now())).toBe(canonicalJson(WAYS))

    go('Take away: Else')
    const question = await screen.findByRole('alertdialog')
    expect(question.textContent).toContain('Its step goes with it: “Other”.')
    await sayYes(question, 'Take away')
    expect(ids()).toEqual(['ask', 'dear', 'last'])
    // (a way without an else is a step with a condition)
    expect(within(steps()).queryByRole('group', { name: 'If, else' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Undo' }))
    expect(canonicalJson(now())).toBe(canonicalJson(WAYS))

    // after something is taken back the next change goes where the form says
    go(/^3 · Other/)
    fireEvent.change(within(form()).getByRole('textbox', { name: 'Note' }), { target: { value: 'light' } })
    go(/^2 · Dear/)
    fireEvent.change(within(form()).getByRole('textbox', { name: 'Note' }), { target: { value: 'heavy' } })
    fireEvent.click(screen.getByRole('button', { name: 'Undo' }))
    expect(within(form()).getByRole('heading', { level: 2 }).textContent).toBe('Dear')
    expect(within(form()).getByRole<HTMLTextAreaElement>('textbox', { name: 'Note' }).value).toBe('dear')
    fireEvent.change(within(form()).getByRole('textbox', { name: 'Note' }), { target: { value: 'again' } })
    expect((now()['steps'] as Json[]).map((step) => (step['requestBody'] as Json | undefined)?.['note'])).toEqual([undefined, 'again', 'light', undefined])
  })

  it('has no “if” within an “if”, and says so where it would be added', async () => {
    await open(world({ definition: WAYS }))
    fireEvent.keyDown(within(steps()).getByRole('button', { name: 'Add a step after “Dear”' }), { key: 'Enter' })
    const item = await screen.findByRole('menuitem', { name: /^If, else/ })
    expect(item.getAttribute('aria-disabled')).toBe('true')
    expect(item.textContent).toContain('Not inside an “if”.')
    fireEvent.click(item)
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('renames a step in every place that reads it, and says who reads one that is taken away', async () => {
    await open(world({ definition: WAYS }))
    go(/^1 · Ask/)
    const name = within(form()).getByRole('textbox', { name: 'What the step is called' })
    fireEvent.change(name, { target: { value: 'Last' } })
    expect(form().textContent).toContain('Another step is called so.')
    fireEvent.change(name, { target: { value: 'Chờ duyệt' } })
    expect(form().textContent).toContain('Kept as cho_duyet.')
    fireEvent.blur(name)
    await waitFor(() => { expect(ids()).toEqual(['cho_duyet', 'dear', 'other', 'last']) })
    expect(JSON.stringify(now())).toBe(JSON.stringify(WAYS).replace('"ask"', '"cho_duyet"').replace('$steps.ask.', '$steps.cho_duyet.'))
    press('Take the step away')
    const question = await screen.findByRole('alertdialog')
    expect(question.textContent).toContain('What goes is read by “Last”.')
    await sayYes(question, 'Take away')
    expect(ids()).toEqual(['dear', 'other', 'last'])
    expect(within(steps()).getByText('This reads the step “Cho duyet”, which is not there.')).toBeTruthy()
    expect(save().getAttribute('aria-disabled')).toBe('true')
  })

  it('offers to a field what is there by then and fits it, and a step keeps what is read of it', async () => {
    const definition = { trigger: { type: 'parcel.create' }, steps: [WAYS.steps[0], note('dear', { when: heavy }), { stepId: 'elsewhere', when: { not: heavy }, operationId: 'get_van', parameters: { id: '$input.van_id' } }, { stepId: 'later', operationId: 'get_van', parameters: { id: '$input.van_id' } }] }
    await open(world({ definition }))
    go(/^2 · Dear/)
    choose('Add a field…', 'Weight')
    press('Take it from…: Weight')
    const values = await screen.findByRole('dialog', { name: 'Take it from…: Weight' })
    const groups = [...values.querySelectorAll('[cmdk-group-heading]')].map((one) => one.textContent)
    expect(groups).toEqual(['The parcel that started it, as it was then', '“Ask” gave'])
    expect(within(values).getAllByRole('option').map((one) => one.textContent)).toEqual(['Weightwhole number', 'Seatswhole number'])
    fireEvent.click(within(values).getByRole('option', { name: /^Seats/ }))
    await waitFor(() => { expect(now()).toMatchObject({ steps: [{ outputs: { plate: '$response.body#/plate', seats: '$response.body#/seats' } }, { requestBody: { weight: '$steps.ask.seats' } }, {}, {}] }) })
  })

  it('is changed around a step that the page does not know, and takes no text with a member twice', async () => {
    const odd = { stepId: 'odd', operationId: 'get_van', parameters: { id: '$input.van_id' }, sing: { la: [1, 2] } }
    await open(world({ definition: { trigger: { type: 'parcel.create' }, steps: [odd, note('dear')] } }))
    go(/^1 · Odd/)
    expect(form().textContent).toContain('The page has no form for this step.')
    expect(within(form()).queryByRole('combobox')).toBeNull()
    go(/^2 · Dear/)
    fireEvent.change(within(form()).getByRole('textbox', { name: 'Note' }), { target: { value: 'changed' } })
    expect(now()['steps']).toEqual([odd, { ...note('dear'), requestBody: { note: 'changed' } }])
    press('Exactly as it is written')
    const text = within(form()).getByRole('textbox', { name: '“Dear”, as it is written' })
    fireEvent.change(text, { target: { value: '{"stepId":"dear","stepId":"odd"}' } })
    press('Change')
    expect(text.getAttribute('aria-invalid')).toBe('true')
    expect(ids()).toEqual(['odd', 'dear'])
  })

  it('has what was typed again after the page was left, its open box too, and tells of a newer version in force', async () => {
    const of = await open(world({ definition: WAYS }))
    go(/^4 · Last/)
    press('Add a condition')
    const box = await screen.findByRole('dialog')
    expect(box.textContent).toContain('Nothing is saved from here.')
    fireEvent.keyDown(box, { key: 'Escape' })
    await waitFor(() => { expect(screen.queryByRole('dialog')).toBeNull() })
    go(/^2 · Dear/)
    fireEvent.change(within(form()).getByRole('textbox', { name: 'Note' }), { target: { value: 'kept' } })
    await waitFor(() => { expect(ruleDraftOf(config.user.mark, FLOW)).toBeDefined() })
    of.kept.versions.push(version(SECOND, LATE, '05'))
    of.kept.active = SECOND
    await open(of)
    expect(screen.getByText(/What you typed is here again/)).toBeTruthy()
    expect(now()).toMatchObject({ steps: [{}, { requestBody: { note: 'kept' } }, {}, {}] })
    expect(await screen.findByText(/The flow was last changed by/)).toBeTruthy()
  })

  it('starts by the clock on the days and at the hour that are pressed, and has no record then', async () => {
    await open()
    choose('Started by', 'The clock')
    press('Monday')
    press('Thursday')
    fireEvent.change(within(form()).getByLabelText('At'), { target: { value: '08:30' } })
    const zone = within(form()).getByRole('combobox', { name: 'Clock of' })
    fireEvent.change(zone, { target: { value: 'Europe/Paris' } })
    expect(now()['trigger']).toEqual({ schedule: { cron: '30 8 * * 1,4', tz: 'Europe/Paris' } })
    await add('Add a step at the beginning', 'Wait for a state')
    expect(form().textContent).toContain('There is no record here to wait for.')
  })

  it('says of an action what starts the flow again, holds a secret, or is refused to it, before anything is saved', async () => {
    await open(world({ definition: { trigger: { type: 'parcel.send' }, steps: [note('dear'), { stepId: 'again', operationId: 'send_parcel', parameters: { id: '$input.id' } }, { stepId: 'van', operationId: 'create_van', requestBody: { plate: 'x' } }] } }))
    expect(within(steps()).getByText('“Send” is what starts this flow, which would start itself for ever.')).toBeTruthy()
    expect(within(steps()).getByText('“Create” needs something that a flow never holds: Key.')).toBeTruthy()
    go(/^1 · Dear/)
    expect((await within(form()).findByRole('alert')).textContent).toContain('As the rule of Parcel is now, the flow may not do this to any record: Change.')
    choose('What it does', 'Give up parcel')
    await waitFor(() => { expect(form().textContent).toContain('No line of the rule in force refuses it every time.') })
    expect(optionsOf('What it does')).not.toContain('Send parcel')
  })

  const noteBox = (name: string) => within(form()).getByRole<HTMLTextAreaElement>('textbox', { name })
  /** Each box of the form that is open holds what the definition has there, and nothing where it has nothing. */
  function boxesAreTheFlow(said: string) {
    const definition = now()
    const at = (place: string): unknown => place.split('/').slice(1).reduce<unknown>((one, key) => (one as Json | undefined)?.[key], definition)
    const boxes = form().querySelectorAll<HTMLElement>('fieldset[data-field*="/requestBody/"]')
    expect(boxes.length, said).toBeGreaterThan(0)
    for (const one of boxes) {
      const value = at(one.dataset['field'] ?? '')
      expect(one.querySelector<HTMLTextAreaElement>('textarea, input')?.value, `${said}: ${one.dataset['field'] ?? ''}`).toBe(typeof value === 'string' || typeof value === 'number' ? String(value) : '')
    }
    const id = at(`${/^\/steps\/\d+/.exec(boxes[0]?.dataset['field'] ?? '')?.[0] ?? ''}/stepId`)
    expect(within(form()).getByRole<HTMLInputElement>('textbox', { name: 'What the step is called' }).value, said).toBe(words(String(id)))
  }

  it('has in each box what the flow holds, through every sequence of four changes and each of them taken back', async () => {
    const start = { trigger: { type: 'parcel.send' }, steps: [note('first'), { ...note('mine'), requestBody: { name: 'old', weight: 3, note: 'n' } }] }
    await open(world({ definition: start }))
    go(/^2 · Mine/)
    now() // (the whole text stays open)
    press('Exactly as it is written')
    const whole = () => screen.getByRole<HTMLTextAreaElement>('textbox', { name: 'The whole flow, as it is written' })
    const write = (box: HTMLTextAreaElement, text: string) => {
      fireEvent.change(box, { target: { value: text } })
      fireEvent.click(within(box.closest<HTMLElement>('[data-slot="collapsible"]') ?? expect.fail('no box')).getByRole('button', { name: 'Change' }))
    }
    let tried = 0
    const mine = () => (now()['steps'] as Json[])[1] ?? {}
    const moves: readonly (readonly [string, (n: string) => void])[] = [
      ['typed', (n) => { fireEvent.change(noteBox('Name'), { target: { value: `typed ${n}` } }) }],
      ['another action', () => { choose('What it does', mine()['operationId'] === 'patch_parcel' ? 'Create parcel' : 'Change parcel'); if (mine()['operationId'] === 'patch_parcel') choose('Add a field…', 'Name') }],
      ['the text of the step', (n) => { write(within(form()).getByRole<HTMLTextAreaElement>('textbox', { name: /as it is written$/ }), JSON.stringify({ ...mine(), requestBody: { name: `step ${n}`, weight: tried } })) }],
      ['the whole text', (n) => { const { trigger, steps: all } = now() as { trigger: unknown; steps: Json[] }; write(whole(), JSON.stringify({ trigger, steps: [all[0], { ...all[1], requestBody: { name: `whole ${n}`, weight: tried } }] })) }],
      ['another name', (n) => { const box = within(form()).getByRole('textbox', { name: 'What the step is called' }); fireEvent.change(box, { target: { value: `named ${n}` } }); fireEvent.blur(box) }],
    ]
    const walk = (way: readonly string[]) => {
      const before = whole().value
      for (const [name, run] of moves) {
        if (name === 'typed' && way.at(-1) === name) continue // (what is typed on in a box is one change)
        const said = [...way, name].join(', then ')
        run(`${String(way.length)} ${String(tried++)}`)
        boxesAreTheFlow(said)
        if (way.length < 3) walk([...way, name])
        for (let n = 0; n < 2 && whole().value !== before; n++) fireEvent.click(screen.getByRole('button', { name: 'Undo' }))
        expect(whole().value, `${said}, and back`).toBe(before)
        boxesAreTheFlow(`${said}, and back`)
      }
    }
    walk([])
    expect(tried).toBe(5 + 24 + 116 + 560)
  }, 120_000)

  it('drops pending JSON when another edit or Undo replaces its box', async () => {
    await open(world({ definition: { trigger: { type: 'parcel.create' }, steps: [{ stepId: 'rest', delay: '24h' }, note('dear')] } }))
    go(/^1 · Rest/)
    press('Exactly as it is written')
    const type = () => { fireEvent.change(within(form()).getByRole('textbox', { name: /as it is written$/ }), { target: { value: '{' } }) }
    type()
    expect(save().getAttribute('aria-disabled')).toBe('true')
    fireEvent.change(within(form()).getByRole('textbox', { name: 'Days' }), { target: { value: '3' } })
    expect(screen.queryByText('Discard all pending JSON edits')).toBeNull()
    expect(save().getAttribute('aria-disabled'), about()).toBe('false')
    type()
    fireEvent.click(screen.getByRole('button', { name: 'Undo' }))
    expect(screen.queryByText('Discard all pending JSON edits')).toBeNull()
    expect(screen.getByRole('button', { name: 'Check' }).getAttribute('aria-disabled')).toBe('false')
  })

  it('keeps the box in which somebody types, and a length of time that is changed as text is shown', async () => {
    await open(world({ definition: { trigger: { type: 'parcel.create' }, steps: [{ stepId: 'rest', delay: '24h' }, note('dear')] } }))
    go(/^1 · Rest/)
    const days = () => within(form()).getByRole<HTMLInputElement>('textbox', { name: 'Days' })
    const box = days()
    box.focus()
    for (const value of ['', '3', '30']) fireEvent.change(box, { target: { value } })
    expect([document.activeElement, days().value]).toEqual([box, '30'])
    const whole = (now(), screen.getByRole<HTMLTextAreaElement>('textbox', { name: 'The whole flow, as it is written' }))
    fireEvent.change(whole, { target: { value: whole.value.replace('720h', '48h') } })
    fireEvent.click(screen.getByRole('button', { name: 'Change' }))
    expect(days().value).toBe('2')
    // the name follows while the keyboard is in the next box already
    const name = within(form()).getByRole('textbox', { name: 'What the step is called' })
    name.focus()
    fireEvent.change(name, { target: { value: 'Pause' } })
    days().focus()
    await waitFor(() => { expect(ids()).toEqual(['pause', 'dear']) })
    expect(document.activeElement).toBe(days())
  })

  it.each(['call', 'calculation'])('keeps Save on for reads of a conditional %s', async source => {
    const first = source === 'call'
      ? { operationId: 'get_parcel', parameters: { id: '$input.id' }, outputs: { weight: '$response.body#/weight', id: '$response.body#/id' } }
      : { compute: { weight: '$input.weight', id: '$input.id' } }
    const weight = '$steps.a.weight'
    const plus = { '+': [{ ref: weight }, 1] }
    const definition = { trigger: { type: 'parcel.create' }, steps: [
      { stepId: 'a', when: heavy, ...first },
      { stepId: 'copy', compute: { weight, total: plus } },
      { ...note('send'), parameters: { id: '$steps.a.id' }, requestBody: { weight: plus } },
      { ...note('again'), requestBody: { weight } },
      { stepId: 'rest', delay: '24h' },
    ] }
    const of = await open(world({ definition }))
    go(/^5 · Rest/)
    fireEvent.change(within(form()).getByRole('textbox', { name: 'Days' }), { target: { value: '3' } })
    await waitFor(() => { expect(save().getAttribute('aria-disabled'), about()).toBe('false') })
    fireEvent.click(save())
    await waitFor(() => { expect(of.posts()[0]?.['definition']).toMatchObject({ steps: [...definition.steps.slice(0, 4), { stepId: 'rest' }] }) })
  })

  const refusable = { stepId: 'made', operationId: 'create_parcel', requestBody: { name: 'x' }, outputs: { weight: '$response.body#/weight' }, expect: [{ row: 'dear' }, 'action_refused'] }
  it('offers nothing of a step that may have been refused, notes what reads it all the same, and says what is normal', async () => {
    const reads = { ...note('next'), requestBody: { weight: '$steps.made.weight' } }
    await open(world({ definition: { trigger: { type: 'parcel.send' }, steps: [refusable, reads] } }))
    expect(within(steps()).getAllByText(/Goes on|refused/).length).toBeGreaterThan(0)
    go(/^2 · Next/)
    expect(form().textContent).toContain('“Made” may have been refused by then, as it expects.')
    fireEvent.click(within(form()).getByRole('button', { name: /^Take it from…: Weight|^Weight: / }))
    const values = await screen.findByRole('dialog')
    expect([...values.querySelectorAll('[cmdk-group-heading]')].map((one) => one.textContent)).toEqual(['The parcel that started it, as it was then'])
    fireEvent.keyDown(values, { key: 'Escape' })
    await waitFor(() => { expect(screen.queryByRole('dialog')).toBeNull() })
    press('“Made” went through')
    await waitFor(() => { expect(now()).toMatchObject({ steps: [{}, { when: { field: '$steps.made.code', eq: null } }] }) })
    expect(form().textContent).not.toContain('may have been refused')
    expect(document.activeElement?.textContent).toBe('Change the condition')
    // another action: a refusal that is normal stays so, and a line of the rule goes
    go(/^1 · Made/)
    expect(form().textContent).toContain('It cannot be done in that state any more')
    choose('What it does', 'Give up parcel')
    expect((now()['steps'] as Json[])[0]?.['expect']).toEqual(['action_refused'])
  })

  it('finds a wait for a record of another kind once something else starts the flow, and lets it be chosen again', async () => {
    await open(world({ definition: LATE }))
    go(/What starts it/)
    choose('Started by', 'Van')
    expect(await within(steps()).findByText('This is no parcel. Choose the record again.')).toBeTruthy()
    expect(save().getAttribute('aria-disabled')).toBe('true')
    go(/^1 · Wait for the parcel/)
    choose('Which record', 'Van')
    expect(now()).toMatchObject({ steps: [{ wait: { record: { resource: 'van', id: '$input.id' } } }, {}] })
    expect(form().textContent).not.toContain('This is no parcel')
  })

  it('says of a wait that it keeps no end any more, and that the flow may not see the record', async () => {
    await open(world({ definition: LATE, answers: (a) => (a.path === '/decisions' ? collectionOf('/decisions', [], []) : undefined) }))
    go(/^1 · Wait for the parcel/)
    expect((await within(form()).findByRole('alert')).textContent).toContain('the flow may not do this to any record: See')
    press('Stop, for somebody to look')
    expect(within(steps()).getByText('This asks how “Wait for the parcel” ended, which no longer goes on when its time is over.')).toBeTruthy()
    expect(steps().textContent).not.toContain('$steps.')
  })

  it('takes a field of any JSON as it is written, and sends it as a literal', async () => {
    await open(world({ definition: { trigger: { type: 'parcel.create' }, steps: [{ stepId: 'pack', operationId: 'pack_van', parameters: { id: '$input.van_id' }, requestBody: { plan: 'x' } }] } }))
    go(/^1 · Pack/)
    expect(form().textContent).toContain('“Plan” takes what is written for it')
    choose('What it does', 'Look at van')
    choose('What it does', 'Pack van')
    expect(within(form()).queryByRole('button', { name: 'Take it from…: Plan' })).toBeNull()
    const field = within(form()).getByRole('group', { name: 'Plan' })
    fireEvent.change(within(field).getByRole('textbox', { name: 'Plan' }), { target: { value: '{"ref": ["$5", 1.50]}' } })
    press('Change', field)
    expect(now()).toMatchObject({ steps: [{ requestBody: { plan: { literal: { ref: ['$5', 1.5] } } } }] })
    expect(save().getAttribute('aria-disabled')).toBe('false')
  })

  it('has the keyboard go on where something was taken away, added or moved', async () => {
    const light = { field: '$input.weight', lt: 2 }
    await open(world({ definition: { ...WAYS, steps: [note('a', { when: heavy }), note('b', { when: { all: [{ not: heavy }, light] } }), note('c', { when: { all: [{ not: heavy }, { not: light }] } })] } }))
    const focused = () => document.activeElement?.getAttribute('aria-label') ?? document.activeElement?.textContent
    go('Move down: If')
    expect(focused()).toBe('Move up: Else if')
    go('Move up: Else if')
    expect(focused()).toBe('Move down: If')
  })
  it('chooses the step that is still to be said of an “else”, and the next box after a field or a condition went', async () => {
    await open(world({ definition: { ...WAYS, steps: [WAYS.steps[0], note('dear', { when: { all: [heavy] } }), note('b', { when: { all: [{ not: { all: [heavy] } }, { field: '$input.name', eq: 'x' }] } })] } }))
    press('Add an “else”', within(steps()).getByRole('group', { name: 'If, else' }))
    expect(document.activeElement).toBe(form())
    expect(within(form()).getByRole('heading', { level: 2 }).textContent).toBe('Step')
  })
  it('keeps the keyboard in the form after a field is left out and a condition is taken away', async () => {
    await open(world({ definition: { trigger: { type: 'parcel.create' }, steps: [{ ...note('dear', { when: heavy }), requestBody: { note: 'x', weight: 1 } }] } }))
    go(/^1 · Dear/)
    press('Leave out Weight')
    expect(document.activeElement).toBe(within(form()).getByRole('combobox', { name: 'Add a field…' }))
    press('Take it away')
    expect(document.activeElement?.textContent).toBe('Add a condition')
  })

  const unread = problemOf(500, 'Internal Server Error', 'down', 'internal')
  it.each([
    ['is gone', undefined, 'The rule in force has no such line any more.'],
    ['may not be read', problemOf(403, 'Forbidden', 'a policy refused the request', 'forbidden'), 'You may not read the rule of these records'],
    ['could not be read', unread, 'The rule of these records could not be read.'],
  ])('tells what became of a refusal that is expected: the rule %s', async (_, answer, says) => {
    const [wait, call] = LATE.steps
    const definition = { ...LATE, steps: [wait, { ...call, expect: [{ row: 'vanished' }] }] }
    await open(world({ definition, answers: (a) => (a.path === '/decisions' ? answer : undefined) }))
    go(/^2 · Give up parcel/)
    await waitFor(() => { expect(form().textContent).toContain(says) })
    expect(canonicalJson(now())).toBe(canonicalJson(definition))
  })

  it('says that what an action takes could not be read, and saves nothing before it is', async () => {
    let down = true
    await open(world({ definition: LATE, answers: (a) => (down && a.path === '/catalogue.json' && a.query.get('resource') === 'van' ? unread : undefined) }))
    go(/^2 · Give up parcel/)
    choose('What it does', 'Look at van')
    expect(await screen.findByText('What the app offers could not be read.')).toBeTruthy()
    expect(within(steps()).getByText(/^What “.*” takes is not read yet\.$/)).toBeTruthy()
    expect(save().getAttribute('aria-disabled')).toBe('true')
    down = false
    fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
    await waitFor(() => { expect(within(form()).getByRole('group', { name: 'Which record' })).toBeTruthy() })
    expect(screen.queryByText('What the app offers could not be read.')).toBeNull()
  })

  it('asks which flow where the address names none, and goes to its page', async () => {
    const of = world({ answers: (a) => (a.path === '/flows' ? collectionOf('/flows', [], [{ id: FLOW, name: 'late', title: 'Late parcels' }]) : undefined) })
    window.history.replaceState(null, '', '/app/flow_versions/new')
    render(<App config={config} transport={of.transport} />)
    fireEvent.click(await screen.findByRole('link', { name: /Late parcels/ }))
    expect(await screen.findByRole('list', { name: 'The steps of the flow' })).toBeTruthy()
    expect(window.location.search).toBe(`?flow_id=${FLOW}`)
  })

  it('waits for what the app offers, says that it could not be read, and reads it again by a press', async () => {
    let answer: Answer | Promise<Answer> | undefined = new Promise<Answer>(() => undefined)
    const of = world({ definition: LATE, answers: (a) => (a.path === '/catalogue.json' ? answer : undefined) })
    window.history.replaceState(null, '', `/app/flow_versions/new?flow_id=${FLOW}`)
    render(<App config={config} transport={of.transport} />)
    await waitFor(() => { expect(document.body.textContent).toContain('Loading') })
    cleanup()
    answer = unread
    render(<App config={config} transport={of.transport} />)
    expect(await screen.findByText('What the app offers could not be read.')).toBeTruthy()
    answer = undefined
    fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
    expect(await screen.findByRole('list', { name: 'The steps of the flow' })).toBeTruthy()
  })
})

it('works out named cells, follows each edit in the box and sends the exact scalars', async () => {
  const of = await open()
  press('Work out a value', steps())
  const cells = () => ((now()['steps'] as Json[])[0]?.['compute'] as Json)
  const values = ['null', '0', 'false', '""', '9007199254740993', 'round(abs(-2.355), 2)']
  for (const [i, text] of values.entries()) {
    if (i > 0) press('Add a cell')
    const name = within(form()).getAllByRole('textbox', { name: 'Cell name' }).at(-1) ?? expect.fail()
    fireEvent.change(name, { target: { value: 'n' + String(i) } })
    fireEvent.blur(name)
    const key = 'n' + String(i)
    press('Edit formula for ' + key)
    const dialog = await screen.findByRole('dialog')
    const field = within(dialog).getByRole('textbox', { name: 'Formula' })
    fireEvent.change(field, { target: { value: text } })
    const apply = within(dialog).getByRole<HTMLButtonElement>('button', { name: 'Apply to draft' })
    await waitFor(() => { expect(apply.disabled).toBe(false) })
    fireEvent.click(apply)
    await waitFor(() => { expect(screen.queryByRole('dialog')).toBeNull() })
    expect(JSON.stringify(cells()[key])).toBe(i === 5 ? '{"round":[{"abs":[-2.355]},2]}' : text)
    expect(within(form()).getByLabelText('Sample result for ' + key).textContent).toBe(i === 5 ? '2.36' : text)
  }
  press('Remove n5')
  expect(Object.keys(cells())).toHaveLength(5)
  fireEvent.click(screen.getByRole('button', { name: 'Undo' }))
  expect(within(form()).getByLabelText('Sample result for n5').textContent).toBe('2.36')
  const expected = canonicalJson(now())
  fireEvent.click(save())
  await waitFor(() => { expect(canonicalJson(of.posts()[0]?.['definition'])).toBe(expected) })
}, 20_000)

it('shows the current names, formula and samples in cells and sent values after rename and undo', async () => {
  const definition = { steps: [
    { stepId: 'fee', compute: { memo: 'due', other: { future: 1 } } },
    { stepId: 'send', operationId: 'create_parcel', requestBody: { name: { concat: [{ ref: '$steps.fee.memo' }, '!'] } } },
  ] }
  await open(world({ definition }))
  go(/^1 · Fee/)
  expect(form().textContent).toContain('future')
  expect(within(form()).queryByText(/Later steps read/)).toBeNull()
  press('Remove memo')
  expect(within(form()).getByText(/Later steps read “memo”/)).toBeTruthy()
  expect(now()).toEqual(definition)
  press('Edit formula for memo')
  const dialog = () => screen.getByRole('dialog')
  expect(within(dialog()).queryByRole('button', { name: /other/i })).toBeNull()
  const field = () => within(dialog()).getByRole<HTMLTextAreaElement>('textbox', { name: 'Formula' })
  expect(field().value).toBe('"due"')
  press('Cancel', dialog())
  await waitFor(() => { expect(screen.queryByRole('dialog')).toBeNull() })
  const cell = within(form()).getAllByRole('textbox', { name: 'Cell name' })[0] ?? expect.fail()
  fireEvent.change(cell, { target: { value: 'total' } })
  fireEvent.keyDown(cell, { key: 'Enter' })
  expect(document.activeElement).toBe(within(form()).getAllByRole('textbox', { name: 'Cell name' })[0])
  expect(now()).toMatchObject({ steps: [{ compute: { total: 'due', other: { future: 1 } } }, { requestBody: { name: { concat: [{ ref: '$steps.fee.total' }, '!'] } } }] })
  go(/^2 · Send/)
  press('Edit formula for Name')
  expect(field().value).toContain('Total')
  expect(within(dialog()).getByRole('status').textContent).toBe('Not known yet')
  fireEvent.change(within(dialog()).getByRole('textbox', { name: /Total/ }), { target: { value: '"due"' } })
  expect(within(dialog()).getByRole('status').textContent).toBe('"due!"')
  fireEvent.change(field(), { target: { value: '"$steps.fee.total"' } })
  const apply = within(dialog()).getByRole<HTMLButtonElement>('button', { name: 'Apply to draft' })
  await waitFor(() => { expect(apply.disabled).toBe(false) })
  fireEvent.click(apply)
  await waitFor(() => { expect(screen.queryByRole('dialog')).toBeNull() })
  expect(now()['steps']).toMatchObject([{}, { requestBody: { name: { literal: '$steps.fee.total' } } }])
  expect(within(form()).getByRole<HTMLInputElement>('textbox', { name: 'Name' }).value).toBe('$steps.fee.total')
  fireEvent.click(screen.getByRole('button', { name: 'Undo' }))
  expect(within(form()).getByLabelText('Sample result for Name').textContent).toBe('"due!"')
  fireEvent.click(screen.getByRole('button', { name: 'Undo' }))
  expect(now()).toEqual(definition)
})

it('keeps the open editor, undo and samples across both widths, with names grouped by source', async () => {
  const observers = new Set<() => void>()
  vi.stubGlobal('ResizeObserver', class {
    constructor(readonly resize: () => void) {}
    observe() { observers.add(this.resize) }
    disconnect() { observers.delete(this.resize) }
    unobserve() { this.disconnect() }
  })
  const resize = (width: number) => { act(() => { window.innerWidth = width; for (const measure of observers) measure() }) }
  const definition = { trigger: { type: 'parcel.create' }, steps: [
    { stepId: 'work_out', compute: { name: 'x', price: { round: [5, 0] } } },
    { stepId: 'bill', compute: { total: { '*': [{ ref: '$input.weight' }, { ref: '$steps.work_out.price' }] } } },
  ] }
  await open(world({ definition }))
  go(/^2 · Bill/)
  expect(within(form()).queryByLabelText('Sample result for total')).toBeNull()
  press('Exactly as it is written')
  const json = within(form()).getByRole('textbox', { name: /as it is written$/ })
  press('Edit formula for total')
  const box = screen.getByLabelText<HTMLTextAreaElement>('Formula')
  expect(box.value).toBe('[Weight] × [Price]')
  const dialog = within(screen.getByRole('dialog'))
  expect(dialog.getByRole('heading', { name: 'The parcel that started it, as it was then' })).toBeTruthy()
  expect(dialog.getByRole('heading', { name: 'Work out' })).toBeTruthy()
  const weight = dialog.getByRole('button', { name: 'Weight whole number' })
  expect(weight).toBeTruthy()
  expect(weight.textContent).toBe('Weight whole number')
  expect(weight.hasAttribute('aria-label')).toBe(false)
  typeIn(box, ' + 1', true)
  typeIn(dialog.getByLabelText<HTMLInputElement>('Weight · whole number'), '12')
  typeIn(dialog.getByLabelText<HTMLInputElement>('Price · number'), '5')
  for (const width of [390, 1280]) {
    resize(width)
    expect(screen.getByLabelText('Formula')).toBe(box)
    expect(dialog.getByRole('status').textContent).toBe('61')
  }
  press('Undo', screen.getByRole('dialog'))
  expect(box.value).toBe('[Weight] × [Price] + ')
  press('Cancel', screen.getByRole('dialog'))
  await waitFor(() => { expect(screen.queryByRole('dialog')).toBeNull() })
  expect(within(form()).getByRole('textbox', { name: /as it is written$/ })).toBe(json)
})

it('puts matching names first and qualifies only repeated labels', async () => {
  await open(world({ definition: { trigger: { type: 'parcel.create' }, steps: [
    { stepId: 'fee', compute: { weight: 1, price: 2 } },
    { stepId: 'send', operationId: 'create_parcel', requestBody: { name: 'x', weight: { '+': [{ ref: '$steps.fee.weight' }, { ref: '$steps.fee.price' }] } } },
  ] } }))
  go(/^2 · Send/)
  press('Edit formula for Weight')
  const dialog = within(screen.getByRole('dialog'))
  expect(dialog.getByLabelText<HTMLTextAreaElement>('Formula').value).toBe('[Weight · Fee] + [Price]')
  expect(dialog.getAllByRole('button', { name: /whole number|record|text/ })[0]?.textContent).toContain('Weight')
})

it.each([
  { name: { '+': [1, 2] } }, { name: { future: [1, 2] } }, { weight: { concat: ['a', 'b'] } },
  { weight: { '+': [{ ref: '$steps.fee.total' }, 1] } },
])('flags the formula at its destination in a call body %j', async requestBody => {
  await open(world({ definition: { steps: [{ stepId: 'fee', compute: { total: 'text' } }, { stepId: 'send', operationId: 'create_parcel', requestBody: { name: 'x', ...requestBody } }] } }))
  go(/^2 · Send/)
  const field = form().querySelector('[data-field="/steps/1/requestBody/' + (Object.keys(requestBody)[0] ?? expect.fail()) + '"]')
  expect(field?.textContent).toMatch(/another kind|Check/)
})

it('asks for a cell when a sent formula is null', async () => {
  await open(world({ definition: { steps: [{ stepId: 'send', operationId: 'create_parcel', requestBody: { name: 'x', weight: null } }] } }))
  go(/^1 · Send/)
  expect(form().textContent).toContain('Put null in a cell')
  press('Edit formula for Weight')
  const dialog = within(screen.getByRole('dialog'))
  const box = dialog.getByLabelText<HTMLTextAreaElement>('Formula')
  const apply = dialog.getByRole<HTMLButtonElement>('button', { name: 'Apply to draft' })
  fireEvent.change(box, { target: { value: '1' } })
  await waitFor(() => { expect(apply.disabled).toBe(false) })
  fireEvent.change(box, { target: { value: 'null' } })
  expect(apply.disabled).toBe(true)
  expect(dialog.getByRole('status').textContent).toContain('Put null in a cell')
})

it.each([['rounded', { round: [1.5, 0] }], ['empty', null]])('offers a computed %s value to an optional integer in the formula box', async (name, value) => {
  await open(world({ definition: { steps: [
    { stepId: 'fee', compute: { [name]: value } },
    { stepId: 'send', operationId: 'create_parcel', requestBody: { name: 'x', weight: { ref: '$steps.fee.' + name } } },
  ] } }))
  go(/^2 · Send/)
  press('Edit formula for Weight')
  const dialog = within(screen.getByRole('dialog'))
  expect(dialog.getByLabelText<HTMLTextAreaElement>('Formula').value).toBe('[' + words(name) + ']')
  await waitFor(() => { expect(dialog.getByRole<HTMLButtonElement>('button', { name: 'Apply to draft' }).disabled).toBe(false) })
})
