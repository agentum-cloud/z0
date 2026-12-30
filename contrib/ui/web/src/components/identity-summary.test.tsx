// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, it } from 'vitest'
import { problemOf, serve } from '../__fixtures__/service'
import { HypermediaContext } from '../logic/client'
import { createHypermedia } from '../sdk'
import { callbackFor } from '../logic/client-setup'
import { EMPTY_FACTS, FactsContext } from '../logic/facts'
import type { Setting } from '../logic/settings'
import { IdentitySummary } from './identity-summary'
import { MCPSettings } from './mcp-settings'

afterEach(cleanup)

const provider = 'https://example.org/login'
const server = { resource: 'https://example.org/service', issuers: [provider], provider, mounted: true, scopes: ['openid'] }
const facts = { ...EMPTY_FACTS, server }

it('keeps callbacks, paths and ports and does not repair invalid JSON silently', () => {
  const address = '["http://localhost:8765/callback"]'
  expect(callbackFor(address, 'localhost')).toEqual({ text: address, present: true, other: false })
  expect(callbackFor(address, '127.0.0.1')?.text).toBe('["http://localhost:8765/callback","http://127.0.0.1/callback"]')
  for (const uri of ['http://localhost/other', 'http://localhost/callback?x=1', 'http://localhost:8123/another/../callback', 'https://example.com/callback']) {
    const next = callbackFor(JSON.stringify([uri]), 'localhost')
    expect(next).toEqual({ other: true, present: false, text: JSON.stringify([uri, 'http://localhost/callback']) })
  }
  for (const invalid of ['[', '{}', '[34]']) expect(callbackFor(invalid, 'localhost')).toBeUndefined()
})

it('uses the client ID for integration and keeps an absent mode distinct from an explicit empty value', () => {
  const summary = (data: object) => <FactsContext value={facts}><IdentitySummary doc={{ _links: {}, ...data }} path="/oauth_clients/private-row" /></FactsContext>
  const { rerender } = render(summary({ client_id: 'public-id' }))
  expect(screen.getByText('public-id')).toBeDefined()
  expect(screen.queryByText('private-row')).toBeNull()
  expect(screen.getByText(/An empty saved mode/)).toBeDefined()
  expect(screen.getByText('https://example.org/login/.well-known/openid-configuration')).toBeDefined()
  rerender(summary({ signup_mode: '' }))
  expect(screen.getByText(/Nobody new/)).toBeDefined()
  expect(screen.queryByText('public-id')).toBeNull()
})

it('reports the shorter public lifetime and leaves incomplete or external settings unknown', () => {
  const limit = (key: string, value: number): Setting => ({
    key, value, state: 'changed', record: undefined,
    declared: { type: 'duration', key, default: value, pinned: false, sealed: false, about: '', each: false, live: true },
  })
  const settings = [limit('identity.token.access_ttl', 60_000), limit('identity.token.public_access_ttl', 120_000), limit('identity.token.idle_ttl', 180_000), limit('identity.token.public_idle_ttl', 120_000)]
  const panel = (incomplete: boolean, issuer = provider) => (
    <FactsContext value={{ ...facts, server: { ...server, mounted: false, issuers: [issuer] } }}>
      <MCPSettings settings={settings} incomplete={incomplete} />
    </FactsContext>
  )
  const { rerender } = render(panel(false))
  expect(screen.getByText('https://example.org/service/mcp')).toBeDefined()
  expect(screen.getByText(/HTTP route disabled/)).toBeDefined()
  expect(screen.queryByRole('button')).toBeNull()
  expect(screen.getByText('1 minute')).toBeDefined()
  expect(screen.getByText('2 minutes')).toBeDefined()
  rerender(panel(true))
  expect(screen.queryByText('1 minute')).toBeNull()
  rerender(panel(false, 'https://elsewhere.example'))
  expect(screen.getByText(/Check the advertised/)).toBeDefined()
  expect(screen.queryByText('2 minutes')).toBeNull()
})

it('filters MCP activity without rendering private input and clears it on a refused next page', async () => {
  const { transport, asked } = serve(({ query }) => query.has('before') ? problemOf(403, 'Denied', 'private refusal') : {
    body: { logging: true, enabled: false, instance: 'replica', next: 17, events: [
      { sequence: 17, at: '2026-12-30T09:00:00Z', tool: 'open', request: 'rq-1', result: 'ok', operation: 'GET notes', actor: 'lan', input: 'private data' },
      { sequence: 18, at: '2026-12-30T09:01:00Z', tool: 'http', request: 'rq-2', result: 'denied', status: 403 },
    ] },
  })
  render(<HypermediaContext value={createHypermedia(transport)}><FactsContext value={facts}>
    <MCPSettings settings={[]} incomplete={false} />
  </FactsContext></HypermediaContext>)
  fireEvent.click(screen.getByText('Check this instance'))
  expect(await screen.findByText('GET notes')).toBeDefined()
  expect(screen.getByText('Actor lan · Client Unknown')).toBeDefined()
  expect(screen.getByText(/HTTP request · Denied 403/)).toBeDefined()
  expect(screen.queryByText(/private/)).toBeNull()
  fireEvent.change(screen.getByRole('searchbox'), { target: { value: 'lan' } })
  expect(screen.queryByText(/HTTP request · Denied/)).toBeNull()
  fireEvent.click(screen.getByText('Older calls'))
  expect(await screen.findByText(/do not have access/)).toBeDefined()
  expect(asked[1]?.query.get('before')).toBe('17')
  expect(asked[1]?.query.get('instance')).toBe('replica')
  expect(screen.queryByText(/GET notes|private/)).toBeNull()
})

it('does not promote a declaration to verified state and drops a report when logging changes', async () => {
  const { transport } = serve(() => ({ body: { logging: true, enabled: true, instance: 'replica', events: [
    { sequence: 1, at: '2026-12-30T09:00:00Z', tool: 'open', request: 'old', result: 'ok', operation: 'GET notes' },
  ] } }))
  const hm = createHypermedia(transport)
  const setting = (key: string, state: 'default' | 'changed', value: boolean): Setting => ({
    key, state, value, record: undefined,
    declared: { type: 'bool', key, default: true, pinned: false, sealed: false, about: '', each: false, live: true },
  })
  const panel = (logging: boolean) => <HypermediaContext value={hm}><FactsContext value={facts}>
    <MCPSettings settings={[setting('z0.mcp.http_enabled', 'default', true), setting('z0.mcp.log_enabled', 'changed', logging)]} incomplete={false} />
  </FactsContext></HypermediaContext>
  const { rerender } = render(panel(true))
  expect(screen.getByText('Accept HTTP requests').parentElement?.textContent).toContain('Unknown')
  fireEvent.click(screen.getByText('Check this instance'))
  expect(await screen.findByText('GET notes')).toBeDefined()
  rerender(panel(false))
  expect(screen.queryByText('GET notes')).toBeNull()
  expect(screen.queryByText(/HTTP Enabled/)).toBeNull()
})
