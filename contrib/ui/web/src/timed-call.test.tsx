// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
// The box that builds a wait and its action, on the form of a new version of a flow, against a service whose catalogue and whose rule a test may take away. The way of an owner
// through a real app is e2e/timed.spec.ts.
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, it } from 'vitest'
import golden from '../../testdata/config.golden.json'
import { standInForABrowser } from './__fixtures__/browser'
import { type Answer, type Asked, collectionOf, problemOf, serve } from './__fixtures__/service'
import { App } from './app'
import type { UIConfig } from './config'
import { timedCallDefinition } from './sdk'

const uuid = (n: number) => `${String(n).padStart(8, '0')}-0000-4000-8000-000000000000`
const [ME, FLOW, RULE, ACTIVE] = [uuid(1), uuid(2), uuid(3), uuid(4)]
const link = (path: string, label: string, one: string) => ({ path, label, one })
const config: UIConfig = { ...golden, user: { ...golden.user, id: ME }, menus: [{ group: '', icon: '', system: true, links: [link('/flows', 'Flows', 'flow'), link('/decisions', 'Rules', 'rule'), link('/parcels', 'Parcels', 'parcel')] }] }

beforeEach(() => {
  standInForABrowser()
  window.innerWidth = 1280
})
afterEach(cleanup)

const STATE = { name: 'place', type: 'string', label: 'Where it is', options: ['shop', 'road', 'home', 'lost'], default: 'shop', strict: true }
const move = (name: string, to: string, from: readonly string[], more: object = {}) => ({ id: `${name}_parcel`, name, resource: 'parcel', path: `/parcels/{id}/${name}`, op: 'patch', effect: 'write', sets: 'place', to, from, flow: ['start', 'step'], ...more })
const OPERATIONS = [
  { id: 'list_parcels', name: 'list', resource: 'parcel', path: '/parcels', flow: ['step'] },
  { id: 'create_parcel', name: 'create', resource: 'parcel', path: '/parcels', fields: [{ name: 'name', type: 'string', title: true }, STATE], flow: ['start', 'step'] },
  { id: 'delete_parcel', name: 'delete', resource: 'parcel', path: '/parcels/{id}', op: 'delete', flow: ['start', 'step'] },
  move('send', 'road', ['shop']),
  move('deliver', 'home', ['road']),
  move('fetch', 'home', ['shop']),
  move('give_up', 'lost', ['shop', 'road'], { input: ['note'], fields: [{ name: 'note', type: 'text' }] }),
  move('write_off', 'lost', ['shop'], { input: ['note'], fields: [{ name: 'note', type: 'text', required: true }] }),
  // (the engine's own, which no flow starts from and none calls)
  { id: 'list_errands', name: 'list', resource: 'errand', path: '/errands' },
  { id: 'create_errand', name: 'create', resource: 'errand', path: '/errands' },
  { ...move('stop', 'lost', ['shop']), id: 'stop_errand', resource: 'errand', flow: undefined },
]
const TABLE = { hit: 'PRIORITY', outputs: [{ name: 'effect', values: ['deny', 'allow'] }], default: { effect: 'deny' }, rows: [{ key: 'lost-stays', when: { field: 'place', eq: 'lost' }, then: { effect: 'deny' } }, { key: 'dear', title: 'Nothing dear', when: { field: 'place', eq: 'road' }, then: { effect: 'deny' } }, { key: 'all', then: { effect: 'allow' } }] }
const plan = { resource: 'parcel', field: 'place', until: ['home', 'lost'], timeout: '90m', operation: 'give_up_parcel', refusal: '', waitId: 'waiting', callId: 'on_timeout' }

function open(answers: (asked: Asked) => Answer | Promise<Answer> | undefined = () => undefined) {
  window.history.replaceState(null, '', `/app/flow_versions/new?flow_id=${FLOW}`)
  const { transport, asked } = serve((a) => {
    const given = answers(a)
    if (given !== undefined) return given
    switch (a.path) {
      case '/catalogue.json':
        return { body: { resources: [{ name: 'parcel' }, { name: 'errand' }], operations: OPERATIONS.filter(({ resource }) => [null, resource].includes(a.query.get('resource'))) } }
      case '/flow_versions':
        return collectionOf('/flow_versions', [{ name: 'flow_id', type: 'ref', label: 'Flow', required: true, options: { href: '/flows', value: 'id' } }, { name: 'definition', type: 'json', required: true }], [], undefined, { create: { method: 'POST', href: '/flow_versions', type: 'application/json' } })
      case '/flows':
        return collectionOf('/flows', [{ name: 'title', type: 'string', title: true }], [{ id: FLOW, title: 'Late parcels' }])
      case '/decisions':
        return collectionOf('/decisions', [], [{ id: RULE, resource: 'parcel', active_version_id: ACTIVE }])
      case `/decisions/${RULE}`:
        return { body: { _links: { self: { href: a.path } }, id: RULE, resource: 'parcel', active_version_id: ACTIVE } }
      case '/decision_versions':
        return collectionOf('/decision_versions', [], [{ id: ACTIVE, decision_id: RULE, table: TABLE, created_at: '2026-12-02T10:00:00Z' }])
      default:
        return problemOf(404, 'Not Found', 'no such record', 'not_found')
    }
  })
  render(<App config={config} transport={transport} />)
  return asked
}
const typed = async () => screen.findByRole<HTMLTextAreaElement>('textbox', { name: /^Definition/ })
const write = async (definition: unknown) => { fireEvent.change(await typed(), { target: { value: JSON.stringify(definition) } }) }
const edit = () => screen.findByRole('button', { name: 'Edit the wait and action' })
const box = () => screen.findByRole('dialog', { name: 'Wait for a change' })
const step = (of: HTMLElement, name: RegExp) => { fireEvent.click(within(within(of).getByRole('list')).getByRole('button', { name })) }
const optionsOf = (select: HTMLElement) => within(select).getAllByRole('option').map((one) => one.textContent)
const unread = problemOf(500, 'Internal Server Error', 'down', 'internal_error')

it('opens the form with the flow of the address, says what it is, and has the button before the box of the text', async () => {
  open()
  expect(await screen.findByRole('heading', { level: 1, name: 'New version of a flow' })).toBeTruthy()
  await waitFor(() => { expect(screen.getByRole('combobox', { name: /^Flow/ }).textContent).toBe('Late parcels') })
  const build = screen.getByRole('button', { name: 'Build a flow with a wait' })
  expect(build.compareDocumentPosition(await typed()) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
})

it('offers what a flow may do, names the state that would stop the run, and ends the wait there by a press', async () => {
  open()
  fireEvent.click(await screen.findByRole('button', { name: 'Build a flow with a wait' }))
  const of = await box()
  const first = await within(of).findByRole('combobox', { name: 'New record' })
  await waitFor(() => { expect(optionsOf(first)).toEqual(['Choose…', 'Parcel']) })
  fireEvent.change(first, { target: { value: 'parcel' } })
  step(of, /^2/)
  // (two actions lead home, and a new record is in the shop)
  const states = await within(of).findByRole('group', { name: 'Wait until' })
  expect(within(states).getAllByRole('button').map((one) => one.textContent)).toEqual(['Road', 'Home', 'Lost'])
  expect(of.textContent).toContain('Where it is')
  fireEvent.click(within(states).getByRole('button', { name: 'Home' }))
  step(of, /^3/)
  const action = within(of).getByRole('combobox', { name: 'Action on the same record' })
  expect(optionsOf(action)).toEqual(['Choose…', 'Send', 'Deliver', 'Fetch', 'Give up'])
  fireEvent.change(action, { target: { value: 'give_up_parcel' } })
  expect(within(of).getByRole('note').textContent).toContain('“Give up” does not start from Lost.')
  fireEvent.click(within(of).getByRole('button', { name: 'End the wait at Lost too' }))
  expect(within(of).queryByRole('note')).toBeNull()
  // the state of a new record is named, and no wait ends there
  fireEvent.change(action, { target: { value: 'deliver_parcel' } })
  expect(within(of).getByRole('note').textContent).toContain('“Deliver” does not start from Shop.')
  expect(within(within(of).getByRole('note')).queryByRole('button')).toBeNull()
  fireEvent.change(action, { target: { value: 'give_up_parcel' } })
  const refusal = await within(of).findByRole('combobox', { name: 'Which refusal can end the run normally?' })
  expect(optionsOf(refusal)).toEqual(['None. Report any refusal.', 'Lost stays', 'Nothing dear'])
  fireEvent.click(within(of).getByRole('button', { name: 'Use these steps' }))
  expect(JSON.parse((await typed()).value)).toEqual(timedCallDefinition({ ...plan, timeout: '72h' }))
})

it('asks before it drops what was chosen, and writes nothing where nothing was changed', async () => {
  open()
  await write(timedCallDefinition(plan))
  const before = (await typed()).value
  fireEvent.click(await edit())
  const of = await box()
  step(of, /^2/)
  expect(within(of).getByRole<HTMLInputElement>('textbox', { name: 'Minutes' }).value).toBe('30')
  fireEvent.click(within(of).getByRole('button', { name: 'Use these steps' }))
  expect((await typed()).value).toBe(before)
  fireEvent.click(await edit())
  fireEvent.keyDown(await box(), { key: 'Escape' })
  await waitFor(() => { expect(screen.queryByRole('dialog')).toBeNull() })
  fireEvent.click(await edit())
  const again = await box()
  step(again, /^2/)
  fireEvent.change(within(again).getByRole('textbox', { name: 'Hours' }), { target: { value: '5000' } })
  expect(within(again).getByText('Not more than 90 days.')).toBeTruthy()
  expect(within(again).getByRole('button', { name: 'Use these steps' }).hasAttribute('disabled')).toBe(true)
  fireEvent.keyDown(again, { key: 'Escape' })
  expect((await screen.findByRole('alertdialog')).textContent).toContain('Leave what you have changed here?')
  expect(document.querySelector('textarea')?.value).toBe(before)
})

it.each([
  ['another operation', { ...plan, operation: 'delete_parcel' }],
  ['an action that asks for something', { ...plan, operation: 'write_off_parcel' }],
  ['the state of a new record', { ...plan, until: ['shop'] }],
  ['a field that no action changes', { ...plan, field: 'name' }],
  ['a wait that is too long', { ...plan, timeout: '5000h' }],
  ['a record that starts no flow', { ...plan, resource: 'errand', operation: 'stop_errand' }],
])('has no button for a definition that it cannot show whole: %s', async (_, other) => {
  open()
  await write(timedCallDefinition(plan))
  expect(await edit()).toBeTruthy()
  await write(timedCallDefinition(other))
  await waitFor(() => { expect(screen.queryByRole('button', { name: /wait/ })).toBeNull() })
  expect(screen.queryByText('What the app offers could not be read.')).toBeNull()
})

it('says that what the app offers could not be read, and reads it again by a press, in the box too', async () => {
  let down = true
  open((a) => (down && a.path === '/catalogue.json' ? unread : undefined))
  await write(timedCallDefinition(plan))
  expect(await screen.findByText('What the app offers could not be read.')).toBeTruthy()
  expect(screen.queryByRole('button', { name: /wait/ })).toBeNull()
  down = false
  fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
  expect(await edit()).toBeTruthy()

  cleanup()
  down = true
  open((a) => (down && a.path === '/catalogue.json' && a.query.get('resource') === 'parcel' ? unread : undefined))
  fireEvent.click(await screen.findByRole('button', { name: 'Build a flow with a wait' }))
  const of = await box()
  fireEvent.change(await within(of).findByRole('combobox', { name: 'New record' }), { target: { value: 'parcel' } })
  expect((await within(of).findByRole('alert')).textContent).toBe('What the app offers could not be read.')
  down = false
  fireEvent.click(within(of).getByRole('button', { name: 'Try again' }))
  expect(of.contains(document.activeElement)).toBe(true)
  await waitFor(() => { expect(within(of).queryByRole('alert')).toBeNull() })
})

it('says that it is reading while the catalogue is on its way', async () => {
  open((a) => (a.path === '/catalogue.json' ? new Promise<Answer>(() => undefined) : undefined))
  fireEvent.click(await screen.findByRole('button', { name: 'Build a flow with a wait' }))
  expect((await box()).textContent).toContain('Loading')
})

it.each([
  ['is gone', undefined, 'The rule in force has no line “vanished” any more. A refusal by another line stops the run.'],
  ['may not be read', problemOf(403, 'Forbidden', 'a policy refused the request', 'forbidden'), 'The flow goes on to name its line “vanished”.'],
  ['could not be read', unread, 'The rule of these records could not be read.'],
])('tells what became of a refusal that was saved: the rule %s', async (_, answer, says) => {
  open((a) => (a.path === '/decisions' ? answer : undefined))
  await write(timedCallDefinition({ ...plan, refusal: 'vanished' }))
  fireEvent.click(await edit())
  const of = await box()
  step(of, /^3/)
  await waitFor(() => { expect(of.textContent).toContain(says) })
  expect(within(of).getByRole('button', { name: 'Use these steps' }).hasAttribute('disabled')).toBe(false)
})
