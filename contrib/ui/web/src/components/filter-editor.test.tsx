// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { FieldDoc } from '../sdk'

const amount: FieldDoc = { name: 'amount', type: 'decimal', precision: 12, scale: 3 }
const NOTHING = { filters: new Map<string, string>() }

/** The logic as it is for a person whose numbers have a comma for the point: it reads that once, when it is loaded. */
beforeEach(() => {
  vi.resetModules()
  vi.spyOn(Intl.NumberFormat.prototype, 'formatToParts').mockReturnValue([{ type: 'group', value: '.' }, { type: 'decimal', value: ',' }])
})
afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

describe('a decimal of a person who writes 12.500,5', () => {
  it('is refused where it can be read in two ways, and not where the service has written it', async () => {
    const { bodyOf, faultOf, resolverOf, slotsOf, twoWays } = await import('../logic/form')
    const said = '“12.500” can be read in two ways. Write 12500 or 12,5.'
    expect(['12.500', ' 12.500 ', '-1.250', '1.000'].map((typed) => twoWays(typed, ''))).toEqual([said, said, '“-1.250” can be read in two ways. Write -1250 or -1,25.', '“1.000” can be read in two ways. Write 1000 or 1.'])
    expect(['12500', '12,5', '12,500', '12.5', '0.125', '1250.000', '1.250.000', '12.5000', ''].map((typed) => twoWays(typed, ''))).toEqual(Array.from({ length: 9 }))
    expect([twoWays('12.500', '12.500'), twoWays('12.500', '12.400')]).toEqual([undefined, said])

    const [slot] = slotsOf('patch', [amount])
    if (slot === undefined) throw new Error('no slot')
    expect([faultOf(slot, '12.500', '1'), faultOf(slot, '12.500', '12.500'), faultOf(slot, '12,5', '1')]).toEqual([said, undefined, undefined])
    const { errors } = await resolverOf([slot], { amount: '1' })({ amount: '12.500' }, undefined, { fields: {}, shouldUseNativeValidation: false })
    expect(errors['amount']?.message).toBe(said)
    expect(bodyOf('patch', [slot], { amount: '1' }, { amount: '12500' })).toEqual({ amount: '12500' })
  })

  it('is refused in a filter too, at the input that has it', async () => {
    const { searchable, setTests } = await import('../logic/search')
    const { FilterEditor } = await import('./filter-editor')
    const { facets } = searchable([amount], { href: '/x', method: 'GET', fields: [{ ...amount, name: 'amount_gte' }, { ...amount, name: 'amount_lte' }] })
    const [facet] = facets
    if (facet === undefined) throw new Error('no facet')
    const asked: unknown[] = []
    const draw = (query = NOTHING) => render(<FilterEditor facet={facet} query={query} onChange={(tests) => asked.push(tests)} onDone={() => undefined} calendar={false} nameOf={() => ''} />)
    const type = (label: string, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } })
    const apply = () => fireEvent.click(screen.getByRole('button', { name: 'Apply' }))
    draw()
    type('From', '1')
    type('To', '12.500')
    apply()
    expect(screen.getByRole('alert').textContent).toBe('“12.500” can be read in two ways. Write 12500 or 12,5.')
    expect(['From', 'To'].map((end) => screen.getByLabelText(end).getAttribute('aria-invalid'))).toEqual([null, 'true'])
    type('To', '12,5')
    apply()
    expect(asked).toEqual([{ gte: '1', lte: '12.5' }])
    cleanup()
    draw({ filters: setTests(NOTHING, facet, { gte: '12.500' }).filters as Map<string, string> }) // (of the address, which has the form of the service)
    apply()
    expect(asked.at(-1)).toEqual({ gte: '12.500', lte: '' })
  })
})
