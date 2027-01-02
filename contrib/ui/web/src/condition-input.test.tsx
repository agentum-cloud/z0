// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
import { cleanup, render, screen, waitFor, within } from '@testing-library/react'
import { userEvent } from '@testing-library/user-event'
import { useState } from 'react'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { standInForABrowser } from './__fixtures__/browser'
import { OpenCondition } from './components/condition'
import { type Name } from './logic/condition'
import { spaced } from './logic/fields'
import { flowPlace, type FlowTerms } from './logic/flow-words'
import { placeIn } from './logic/words'

const terms: FlowTerms = { one: 'invoice', oneOf: spaced, fieldsOf: () => [], many: spaced, listOf: () => undefined, at: () => undefined, acts: () => false, operationOf: () => undefined }
beforeEach(standInForABrowser)
afterEach(cleanup)

for (const flow of [false, true]) describe(flow ? 'a flow condition' : 'a rule condition', () => {
  const place = flow ? flowPlace({ trigger: { type: 'invoice.create' } }, terms, 'invoice') : placeIn({}, 'invoice', terms)
  function open(kind: string, right: unknown, op = 'eq') {
    const field = flow ? '$input.amount' : 'amount'
    const name: Name = { field, from: flow ? 'input' : 'record', kind, cmps: [op], empty: false, refused: [] }
    let latest: unknown
    function Editing() {
      const [node, change] = useState<unknown>({ field, [op]: right })
      return <OpenCondition node={node} place={place} names={[name]} mayRead={() => true} isOfChange={false} onChange={value => { latest = value; change(value) }} />
    }
    render(<Editing />)
    return () => latest
  }

  it.each([
    ['list', 'string', ['a', 'b'], 'bobby', ['a', 'b', 'bobby']],
    ['span', 'time', { now: '-24h' }, '23', { now: '-552h' }],
    ['number', 'decimal', 5, '12.54', 12.54],
    ['text', 'string', 'x', 'bobby', 'bobby'],
  ] as const)('keeps focus and every key in a %s', async (what, kind, right, text, expected) => {
    const user = userEvent.setup()
    const op = what === 'list' ? 'in' : 'eq'
    const latest = open(kind, right, op)
    const box = screen.getByRole<HTMLInputElement>('textbox', { name: what === 'span' ? 'Days' : 'The value' })
    await user.clear(box)
    await user.type(box, text, { skipClick: true })
    expect(box).toBe(document.activeElement)
    expect(box.value).toBe(text)
    if (what === 'list') await user.click(screen.getByRole('button', { name: 'Add' }))
    expect(latest()).toMatchObject({ [op]: expected })
  })

  async function edit() {
    const user = userEvent.setup()
    if (!flow) {
      expect(screen.queryByRole('button', { name: /Edit formula/ })).toBeNull()
      await user.click(screen.getByLabelText('The value'))
    }
    await user.click(screen.getByRole('button', { name: /Edit formula/ }))
    const dialog = within(screen.getByRole('dialog'))
    expect(Boolean(dialog.queryByRole('button', { name: 'Insert date' }))).toBe(flow)
    return { user, box: dialog.getByLabelText<HTMLTextAreaElement>('Formula'), apply: dialog.getByRole<HTMLButtonElement>('button', { name: 'Apply to draft' }) }
  }
  it.each([['date', '2026-12-25', '2026-12-26'], ['time', '2026-12-25T07:00:00Z', '2026-12-26T08:30:00Z'], ['string', '$5 off', '$7 off']])('reopens and replaces a %s literal', async (kind, before, after) => {
    const latest = open(kind, before)
    const { user, box, apply } = await edit()
    expect(box.value).toBe(JSON.stringify(before))
    await waitFor(() => { expect(apply.disabled).toBe(false) })
    await user.clear(box)
    await user.type(box, JSON.stringify(after))
    await user.click(apply)
    expect(latest()).toMatchObject({ eq: after })
    if (kind === 'string') expect(screen.getByLabelText<HTMLInputElement>('The value').value).toBe(after)
  })
  it('points to the failing operation in a nested formula', async () => {
    open('decimal', { max: [{ round: [2, 13] }, 0] })
    await userEvent.click(screen.getByRole('button', { name: /Edit formula/ }))
    expect(screen.getByRole('status').textContent).toContain('round')
    expect(Boolean(screen.queryByRole('button', { name: 'Insert date' }))).toBe(flow)
  })
})
