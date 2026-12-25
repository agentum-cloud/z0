// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'
import { type Control, type FieldDoc, createHypermedia, createTransport } from './index.ts'

// The file is written by the root module's TestTheMembersOfFieldsAndControlsArePinned: what the server puts into a field and into a
// control of a resource that declares every member, and the two documents it wrote them in.
interface Recorded {
  readonly fieldMembers: readonly string[]
  readonly controlMembers: readonly string[]
  readonly record: unknown
  readonly collection: unknown
}
const recorded = JSON.parse(readFileSync(new URL('__fixtures__/members.json', import.meta.url), 'utf8')) as Recorded

// One key for each member of the types. A member added to or dropped from `FieldDoc` or `Control` is a type error here, and the lists must
// then equal what the server writes: a member the server adds that the SDK lacks, or the reverse, fails below.
const FIELD: Record<keyof FieldDoc, true> = {
  name: true,
  type: true,
  required: true,
  default: true,
  options: true,
  minLength: true,
  maxLength: true,
  minimum: true,
  maximum: true,
  readOnly: true,
  writeOnly: true,
  description: true,
  immutable: true,
  strict: true,
  precision: true,
  scale: true,
  accept: true,
  maxSize: true,
  label: true,
  title: true,
  list: true,
  minItems: true,
  maxItems: true,
}

const CONTROL: Record<keyof Control, true> = {
  method: true,
  href: true,
  type: true,
  headers: true,
  fields: true,
  description: true,
  high_impact: true,
  idempotent: true,
  writable: true,
  sets: true,
}

const BASE = 'http://app.test'

/** A client whose one answer is the recorded document. */
function reading(doc: unknown) {
  const fetch: typeof globalThis.fetch = () =>
    Promise.resolve(new Response(JSON.stringify(doc), { status: 200, headers: { 'Content-Type': 'application/vnd.z0+json', ETag: '"1.z0"' } }))
  return createHypermedia(createTransport({ baseUrl: BASE, fetch }))
}

interface Dossier {
  readonly name: string
  readonly status: string
}

describe('the members of a field and of a control', () => {
  it('the SDK knows exactly the members of a field the server writes', () => {
    expect(Object.keys(FIELD).sort()).toEqual(recorded.fieldMembers)
  })

  it('the SDK knows exactly the members of a control the server writes', () => {
    expect(Object.keys(CONTROL).sort()).toEqual(recorded.controlMembers)
  })

  it('a recorded record shows them through the client, typed', async () => {
    const r = await reading(recorded.record).get<Dossier>('/dossiers/x')
    if (!r.ok) throw new Error('get failed')
    const field = (name: string): FieldDoc => {
      const f = r.data._fields?.find((x) => x.name === name)
      if (f === undefined) throw new Error(`no field ${name}`)
      return f
    }
    expect(field('status')).toMatchObject({ label: 'Status', strict: true, options: ['open', 'paid', 'void'], default: 'open' })
    expect(field('name')).toMatchObject({ title: true, label: 'Name', description: 'What the dossier is called', minLength: 1, maxLength: 40 })
    expect(field('code').immutable).toBe(true)
    expect(field('qty')).toMatchObject({ minimum: 0, maximum: 100, default: 1 })
    expect(field('price')).toMatchObject({ precision: 10, scale: 2 })
    expect(field('scan')).toMatchObject({ accept: ['application/pdf'], maxSize: 1 << 20 })
    expect(field('seq').readOnly).toBe(true)
    expect(field('token').writeOnly).toBe(true)
    expect(field('owner_id')).toMatchObject({ type: 'ref', options: { href: '/dossier_owners', value: 'id' } })
    expect(field('urgent').type).toBe('bool')
    expect(field('due_at').type).toBe('time')

    const c = r.data._controls ?? {}
    expect(c.pay?.high_impact).toBe(true)
    expect(c.pay?.sets).toBe('status')
    expect(c.void?.fields?.map((f) => f.name)).toEqual(['note'])
    expect(c.void?.high_impact).toBeUndefined()
    expect(c.patch?.writable).toEqual(['qty', 'price', 'note'])
    expect(c.delete?.writable).toBeUndefined()
  })

  it('a recorded collection shows the search fields with their list members', async () => {
    const r = await reading(recorded.collection).list<Dossier>('/dossiers')
    if (!r.ok) throw new Error('list failed')
    const search = r.data.controls.search
    expect(search?.method).toBe('GET')
    expect(search?.fields?.find((f) => f.name === 'id_in')).toMatchObject({ list: true, minItems: 1 })
    expect(typeof search?.fields?.find((f) => f.name === 'id_in')?.maxItems).toBe('number')
    expect(search?.fields?.find((f) => f.name === 'status')?.options).toEqual(['open', 'paid', 'void'])
    expect(r.data.fields.map((f) => f.name)).toContain('price')
  })
})
