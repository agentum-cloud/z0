// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The pictures of the flows, their runs and the settings, for a person to look at: `sh scripts/pictures.sh <folder> flows`.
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
