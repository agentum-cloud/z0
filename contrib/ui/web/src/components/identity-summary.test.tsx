// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// @vitest-environment jsdom
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, expect, it } from 'vitest'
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
