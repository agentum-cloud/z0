// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The pictures of the flows, their runs and the settings, for a person to look at: `sh scripts/pictures.sh <folder> flows`.
import { randomUUID } from 'node:crypto'
import { ask, call, open } from './erp'
import { FLOW_SCREENS, giveAddress, largerCompanies, loseTheAnswer, runOn, stoppedOrder, stoppedQuote } from './flows'
import { type Screen, expect } from './page'
import { takeAll } from './take'

const screen = (name: string): Screen['show'] => {
  const found = FLOW_SCREENS.find((one) => one.name === name)
  if (found === undefined) throw new Error(`no screen is called ${name}`)
  return found.show
}
const happened: Screen['show'] = async (page) => {
  await expect(page.getByRole('list', { name: 'What happened' })).toBeVisible()
}

takeAll({
  flows: screen('the flows'),
  flow: screen('a flow'),
  'flow-order-whole': async (page) => {
    const { items } = await call(page, 'owner', 'GET', '/flows?name=ops-order')
    await open(page, 'owner', `/flows/${String((items as readonly { id: string }[])[0]?.id)}`)
    await expect(page.getByRole('list', { name: 'Steps', exact: true })).toBeVisible()
  },
  'flow-version': screen('a version of a flow'),
  'approval-flow': async (page) => {
    const { flow, id } = await largerCompanies(page)
    await open(page, 'bob', await ask(page, 'owner', 'activate_flow', flow.replace(/^.*\//, ''), { active_version_id: id }))
    await expect(page.getByRole('button', { name: 'Approve' })).toBeVisible()
  },
  'approval-setting': async (page) => {
    const asked = await call(page, 'owner', 'POST', '/approval_requests', { operation: 'create_setting', input: { key: 'z0.flow.wait_timeout', value: '1209600000' }, expires_at: new Date(Date.now() + 86_400_000).toISOString() })
    await open(page, 'bob', `/approval_requests/${String(asked['id'])}`)
    await expect(page.getByRole('button', { name: 'Approve' })).toBeVisible()
  },
  runs: async (page, watch) => {
    await stoppedOrder(page)
    const { run } = await stoppedQuote(page, { subject: 'Curtains for the ballroom' })
    await loseTheAnswer(page, run)
    await screen('the runs')(page, watch)
  },
  'run-rule': screen('a run that a rule stopped'),
  'run-unknown': screen('a run of which nobody knows whether a step was done'),
  'run-unknown-now': async (page, watch) => {
    const { run } = await stoppedQuote(page)
    await loseTheAnswer(page, run, true)
    await open(page, 'owner', run)
    await happened(page, watch)
  },
  'run-done-ask': screen('the question whether a step was done, open'),
  'run-undo-ask': screen('the question before a run is undone, open'),
  'run-waits': async (page, watch) => {
    const { run, quote } = await stoppedQuote(page)
    const [id, record] = [run, quote].map((path) => path.replace(/^.*\//, ''))
    const now = new Date().toISOString()
    const wait = { _links: { self: { href: '/flow_waits/1' } }, id: randomUUID(), flow_run_id: id, node: 'approved', status: 'waiting', resource: 'quote', record_id: record, deadline: new Date(Date.now() + 604_800_000).toISOString(), created_at: now, updated_at: now }
    // (the run as it would stand at a step that waits for a week, which no flow of a quote has)
    const said = async (address: string, change: (doc: Record<string, unknown>) => object) =>
      page.route(address, async (route) => {
        const response = await route.fetch({ headers: { ...route.request().headers(), 'sec-fetch-site': 'same-origin' } })
        await route.fulfill({ response, json: { ...((await response.json()) as object), ...change((await response.json()) as Record<string, unknown>) } })
      })
    await said(`**/app/api${run}`, () => ({ status: 'running', _controls: {} }))
    await said('**/app/api/flow_versions/*', ({ definition }) => ({ definition: { ...(definition as object), steps: [{ stepId: 'approved', wait: { record: { resource: 'quote', id: '$input.id' }, until: { field: 'status', eq: 'accepted' }, timeout: '168h' } }] } }))
    await said('**/app/api/flow_steps?*', () => ({ _items: [] }))
    await said('**/app/api/flow_waits?*', () => ({ _items: [wait] }))
    await open(page, 'owner', run)
    await happened(page, watch)
  },
  'run-order-whole': screen('a run over a list'),
  'run-done': async (page, watch) => {
    const { run, quote, customer } = await stoppedQuote(page)
    await giveAddress(page, customer)
    await open(page, 'owner', run)
    await page.getByRole('button', { name: 'Try again' }).click()
    await runOn(page, quote.replace(/^.*\//, ''), 'completed')
    await page.reload()
    await happened(page, watch)
  },
  settings: screen('the settings'),
  'settings-whole': screen('the settings'),
  'setting-form': screen('the form of a setting, open'),
})
