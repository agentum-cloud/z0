// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
import { act, cleanup, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { type Answer, problemOf } from './__fixtures__/service'
import { HypermediaContext, markedAs } from './logic/client'
import { PersonContext } from './logic/drafts'
import { EMPTY_FACTS, FactsContext } from './logic/facts'
import { reloadToSignIn } from './logic/reload'
import { useScopeDescriptions } from './logic/scope-descriptions'
import { createHypermedia, createTransport } from './sdk'

vi.mock('./logic/reload', () => ({ reloadToSignIn: vi.fn(() => false) }))
afterEach(cleanup)

const baseUrl = 'https://example.test/shop/app/api'
const scopes = ['people:list']
const server = { scopes, provider: 'issuer', scopeDescriptions: '/_scope_descriptions', mounted: true, resource: 'local', issuers: ['issuer'] }

function Review({ open }: { open: boolean }) {
  const describe = useScopeDescriptions(open)
  return <div>{describe('people:list')} / {describe('retired')}</div>
}

it('reads lazily under a nested base and drops a pending answer from another viewer or issuer', async () => {
  const calls: string[] = []
  const pending: ((answer: Answer) => void)[] = []
  const transport = createTransport({ baseUrl, fetch: async (input, init) => {
    calls.push((input instanceof Request ? input.url : String(input)) + ' ' + String(new Headers(init?.headers).get('Z0-Person')))
    const { body, status = 200 } = await new Promise<Answer>((resolve) => { pending.push(resolve) })
    return Response.json(body, { status, headers: { 'content-type': status === 200 ? 'application/json' : 'application/problem+json' } })
  } })
  const clients = new Map(['ann', 'bob'].map((viewer) => [viewer, createHypermedia(markedAs(viewer, transport))]))
  const page = (viewer: string, open: boolean, provider = 'issuer') => (
    <HypermediaContext value={clients.get(viewer)}><PersonContext value={viewer}>
      <FactsContext value={{ ...EMPTY_FACTS, server: { ...server, provider } }}><Review open={open} /></FactsContext>
    </PersonContext></HypermediaContext>
  )
  const { rerender } = render(page('ann', false))
  expect(calls).toHaveLength(0)
  rerender(page('ann', true))
  rerender(page('ann', true))
  rerender(page('bob', true))
  rerender(page('bob', true, 'new'))
  expect(calls).toEqual(['ann', 'bob', 'bob'].map((name) => baseUrl + '/_scope_descriptions ' + name))
  const answer = (label: string) => ({ body: { scopes: [{ code: 'people:list', label }, { code: 'retired', label: 'secret' }] } })
  const settle = async (index: number, result: Answer) => {
    await act(async () => {
      pending[index]?.(result)
      await Promise.resolve()
    })
  }
  await settle(2, answer('<b>List people</b>'))
  await settle(0, answer('secret'))
  await settle(1, answer('secret'))
  expect(screen.getByText('<b>List people</b> (people:list) / retired').querySelector('b')).toBeNull()
  rerender(page('ann', true))
  expect(screen.getByText('people:list / retired')).toBeDefined()
  await settle(3, problemOf(401, 'Unauthorized', 'Changed viewer', 'another_person'))
  await waitFor(() => { expect(reloadToSignIn).toHaveBeenCalledTimes(1) })
})
