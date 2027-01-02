// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the page offers for a flow is saved: every comparison of every name where a condition may stand, every value that fits a field of every action, and what is typed in its box.
// It is asked of a real service by a dry run of the save (TestWhatIsOfferedForAFlowIsSaved of contrib/ui starts one and names it in Z0_E2E_URL).
import { describe, expect, it } from 'vitest'
import type { Json } from '../src/__fixtures__/grammar'
import { type Catalogue, type Operation, type ResourcePage, catalogueOf, fieldsOf, manyOf, readablesOf } from '../src/logic/catalogue'
import { type Name, comparedIn } from '../src/logic/condition'
import { spaced } from '../src/logic/fields'
import { type Target, addBranch, addCase, itemsIn, setStep, setWhen, stepsIn } from '../src/logic/flow-edit'
import { bodyOf, faultsIn, isCallable, isOfOne, neverGiven, typedValue } from '../src/logic/flow-faults'
import { type FlowName, fits, idField, keeping, namesBefore } from '../src/logic/flow-names'
import type { FlowPages } from '../src/logic/flow-read'
import { type Place, isObject } from '../src/logic/words'
import { type FieldDoc, readFlow } from '../src/sdk'
import { type Build, readsAt } from '../src/views/flow-build'
import { ID, given, made } from './offer'

const url = process.env['Z0_E2E_URL'] ?? ''
const headers: Record<string, string> = { Accept: 'application/json', 'Content-Type': 'application/json', Authorization: `Bearer ${process.env['Z0_E2E_TOKEN'] ?? ''}` }
async function call(method: string, path: string, body?: unknown): Promise<{ readonly status: number; readonly body: Json }> {
  const answer = await fetch(url + path, { method, headers, ...(body === undefined ? {} : { body: JSON.stringify(body) }) })
  return { status: answer.status, body: (await answer.json()) as Json }
}
const got = async (path: string): Promise<Json> => {
  const { status, body } = await call('GET', path)
  expect(status, `${path} ${JSON.stringify(body)}`).toBe(200)
  return body
}

/** All that the page reads of the catalogue, of every resource at once. */
async function appOf(): Promise<FlowPages> {
  const catalogue: Catalogue = catalogueOf(await got('/catalogue.json?view=compact'))
  const names = [...catalogue.resources.keys()]
  const pages = new Map(await Promise.all(names.map(async (name): Promise<readonly [string, ResourcePage]> => { const page = catalogueOf(await got(`/catalogue.json?resource=${name}`)); return [name, { fields: fieldsOf(page), operations: page.operations, ruled: page.ruled }] })))
  const readables = new Map(await Promise.all(names.map(async (name) => [name, readablesOf(await got(`/catalogue.json?view=rule&resource=${name}`))] as const)))
  const listOf = (name: string) => catalogue.resources.get(name)?.path
  const terms = { one: undefined, oneOf: spaced, fieldsOf: (name: string) => pages.get(name)?.fields ?? [], many: (name: string) => manyOf(catalogue, name), listOf, at: (path: string) => [...catalogue.resources].find(([, one]) => one.path === path)?.[0], acts: (name: string) => catalogue.resources.get(name)?.actor === true, operationOf: (id: string) => catalogue.operations.get(id) }
  return { catalogue, pages, readables, terms, isShort: false }
}
const readingOf = (app: FlowPages, definition: unknown): Pick<Build, 'app' | 'definition' | 'draft' | 'items'> => ({ app, definition, draft: readFlow(JSON.stringify(definition)) ?? expect.fail('no flow'), items: itemsIn(definition) ?? [] })

let flow = ''
/** What the save says of a definition: its faults, with what stands at each. */
async function faultsOf(definition: unknown): Promise<readonly string[]> {
  if (flow === '') flow = String((await call('POST', '/flows', { name: 'offered-all' })).body['id'])
  const { status, body } = await call('POST', '/batch', { dry_run: true, operations: [{ resource: 'flow_versions', op: 'create', body: { flow_id: flow, definition } }] })
  if (status === 200) return []
  const errors = (body['errors'] as { field?: string; detail: string }[] | undefined) ?? [{ detail: JSON.stringify(body) }]
  return errors.map(({ field = '', detail }) => `${field}: ${detail} ${JSON.stringify(stepsIn(definition)[Number(field.split('/')[3])])}`)
}
const inParts = <T>(all: readonly T[], most: number): readonly (readonly T[])[] => Array.from({ length: Math.ceil(all.length / most) }, (_, i) => all.slice(i * most, (i + 1) * most))

/** A flow that a new record starts, whose steps give all that a step can: the record as it is by now, and how a step ended. */
const begun = (app: FlowPages, resource: string): unknown => ({
  trigger: { type: `${resource}.create` },
  steps: [
    { stepId: 'look', operationId: [...app.catalogue.operations.values()].find((one) => one.resource === resource && one.name === 'get')?.id, parameters: { id: '$input.id' } },
    { stepId: 'hold', wait: { record: { resource, id: '$input.id' }, until: { field: 'id', eq: ID }, timeout: '1h' }, expect: ['wait_timeout'] },
  ],
})
const withSteps = (definition: unknown, more: readonly object[]): unknown => ({ ...(definition as Json), steps: [...stepsIn(definition), ...more] })
/** Every condition that the box can make there. */
const conditions = (names: readonly Name[], place: Place): readonly unknown[] => comparedIn(names, place).flatMap((name) => made(name, { names, place }))

describe.skipIf(url === '')('for every resource of the application', async () => {
  const app = url === '' ? undefined : await appOf()
  const creates = app === undefined ? [] : [...app.catalogue.operations.values()].filter((one) => one.name === 'create' && one.flow.includes('start') && app.catalogue.resources.has(one.resource)).map(({ resource }) => resource)
  it.each(creates)('each comparison that is offered of %s is saved: of a step, an arm, a wait and the start', { timeout: 120_000 }, async (resource) => {
    if (app === undefined) return
    const first = withSteps(begun(app, resource), [{ stepId: 'here', delay: '1h' }])
    const when: Target = { to: 'when', key: 'here' }
    const { names, place } = readsAt(readingOf(app, first), when)
    const all = conditions(names, place)
    expect(all.length).toBeGreaterThan(20)
    const faults: string[] = []
    for (const some of inParts(all, 80)) faults.push(...(await faultsOf(keeping(withSteps(begun(app, resource), some.map((one, i) => ({ stepId: `s_${String(i)}`, when: one, delay: '1h' }))), names))))
    // an arm, whose condition each arm behind it asks the not of
    const arms = readsAt(readingOf(app, first), { to: 'branch', part: 2 })
    const ofArms = conditions(arms.names, arms.place)
    expect(JSON.stringify(ofArms)).not.toContain('"now"')
    for (const some of inParts(ofArms, 30)) {
      const made_ = some.reduce<unknown>((definition, one, i) => {
        const edit = i === 0 ? addBranch(definition, 2, one) : addCase(definition, 2, one)
        return 'why' in edit ? definition : edit.definition // (the same again is no arm of its own)
      }, begun(app, resource))
      const done = stepsIn(made_).reduce<unknown>((definition, step, i) => (isObject(step) && Object.keys(step).every((name) => name === 'stepId' || name === 'when') ? setStep(definition, i, { ...step, delay: '1h' }) : definition), made_)
      faults.push(...(await faultsOf(keeping(done, arms.names))))
    }
    const waits = readsAt(readingOf(app, first), { to: 'until', key: 'hold' })
    for (const some of inParts(conditions(waits.names, waits.place), 80)) faults.push(...(await faultsOf(withSteps(begun(app, resource), some.map((until, i) => ({ stepId: `s_${String(i)}`, wait: { record: { resource, id: '$input.id' }, until } }))))))
    for (const event of ['create', 'patch', 'delete'].filter((name) => [...app.catalogue.operations.values()].some((one) => one.resource === resource && one.name === name && one.flow.includes('start')))) {
      const started = { trigger: { type: `${resource}.${event}` }, steps: [{ stepId: 'here', delay: '1h' }] }
      const start = readsAt(readingOf(app, started), { to: 'criteria' })
      for (const any of inParts(conditions(start.names, start.place), 20)) faults.push(...(await faultsOf({ ...started, trigger: { ...started.trigger, criteria: { any } } })))
    }
    expect(faults).toEqual([])
  })

  it.each(creates)('each value that is offered to an action, with a %s to begin with, is saved, and each that is typed', { timeout: 120_000 }, async (resource) => {
    if (app === undefined) return
    const base = begun(app, resource)
    const draft = readFlow(JSON.stringify(withSteps(base, [{ stepId: 'here', delay: '1h' }]))) ?? expect.fail('no flow')
    const names = namesBefore(app, withSteps(base, [{ stepId: 'here', delay: '1h' }]), draft, 2, undefined)
    const typed = (field: FieldDoc): unknown => {
      const list = Array.isArray(field.options) ? (field.options as unknown[]) : undefined
      if (list !== undefined) return list.at(-1)
      if (field.type === 'bool') return true
      if (field.type === 'ref') return ID
      const name: FlowName = { field: 'x', from: 'record', kind: field.type, empty: false, cmps: [], refused: [] }
      return field.type === 'json' ? { literal: { any: ['$5', 1, null] } } : typedValue(field.type === 'string' ? '$5' : given(name, NOWHERE))
    }
    const steps: object[] = []
    const isOffered = (one: Operation) => isCallable(one) && !(one.resource === resource && one.name === 'create') && app.terms.listOf(one.resource) !== undefined
    for (const { id, resource: of } of [...app.catalogue.operations.values()].filter(isOffered)) {
      const operation = app.pages.get(of)?.operations.get(id) ?? expect.fail(id)
      if (neverGiven(operation).length > 0) continue
      const list = app.terms.listOf(of) ?? ''
      const ids = isOfOne(operation) ? [...names.filter((name) => fits(idField(list, of), name)).map(({ field }) => field), ID] : [undefined]
      const parameters = (one: unknown) => (one === undefined ? {} : { parameters: { id: one } })
      for (const one of ids) steps.push({ operationId: id, ...parameters(one) })
      for (const field of bodyOf(operation)) {
        const values = [...names.filter((name) => fits(field, name)).map((name) => name.field), typed(field)].filter((value) => value !== undefined)
        for (const value of values) steps.push({ operationId: id, ...parameters(ids.at(-1)), requestBody: { [field.name]: value } })
      }
    }
    expect(steps.length).toBeGreaterThan(200)
    const faults: string[] = []
    for (const some of inParts(steps, 90)) {
      const definition = keeping(withSteps(base, some.map((step, i) => ({ stepId: `s_${String(i)}`, ...step }))), names)
      faults.push(...(await faultsOf(definition)))
      // and the page finds nothing wrong in it either, but for what it asks besides
      const found = readingOf(app, definition)
      faults.push(...faultsIn(definition, found.draft, app, app.pages).filter(({ is }) => is === 'wrong').map(({ at, detail }) => `${at}: ${detail}`))
    }
    expect(faults).toEqual([])
  })

  it('what the page finds wrong is refused, and nothing that the save refuses for what a step reads is passed over', { timeout: 60_000 }, async () => {
    if (app === undefined) return
    const big = { field: '$input.amount', gt: 1000 }
    const product = (stepId: string, name: unknown, more: object = {}) => ({ stepId, ...more, operationId: 'create_product', requestBody: { name } })
    const keeps = { outputs: { called: '$response.body#/name' } }
    for (const [definition, at] of [
      [{ trigger: { type: 'invoice.create' }, steps: [product('a', 'x', { when: big, ...keeps }), product('b', '$steps.a.called', { when: { not: big } })] }, '/steps/1/requestBody/name'],
      [{ trigger: { type: 'invoice.create' }, steps: [product('a', '$steps.b.called'), product('b', 'x', keeps)] }, '/steps/0/requestBody/name'],
      [{ trigger: { schedule: { cron: '0 9 * * *', tz: 'UTC' } }, steps: [product('a', '$input.customer')] }, '/steps/0/requestBody/name'],
      [{ trigger: { type: 'invoice.create' }, steps: [product('a', '$input.nothing')] }, '/steps/0/requestBody/name'],
      [{ trigger: { type: 'invoice.create' }, steps: [product('a', '$input.amount')] }, '/steps/0/requestBody/name'],
      [{ trigger: { type: 'invoice.create' }, steps: [{ stepId: 'a', operationId: 'create_invoice' }] }, '/steps/0/operationId'],
      [{ trigger: { type: 'invoice.create' }, steps: [{ stepId: 'a', operationId: 'sing' }] }, '/steps/0/operationId'],
      [{ trigger: { type: 'invoice.create' }, steps: [{ stepId: 'a', when: { not: { all: [{ any: [{ not: { any: [big] } }] }] } }, delay: '1h' }] }, '/steps/0/when'],
      [{ steps: [] }, '/steps'],
      // a wait for another record than the one that starts the flow by now, and a field of any JSON with what is none
      [{ trigger: { type: 'estate.create' }, steps: [{ stepId: 'a', wait: { record: { resource: 'invoice', id: '$input.id' }, until: { field: 'status', eq: 'approved' } } }] }, '/steps/0/wait/record/id'],
      [{ trigger: { type: 'invoice.create' }, steps: [{ stepId: 'a', operationId: 'create_approval_request', requestBody: { operation: 'approve_invoice', record_id: ID, input: '{"id":1}', expires_at: { now: '24h' } } }] }, '/steps/0/requestBody/input'],
      // a step that is read and does not say any more how it ended
      [{ trigger: { type: 'invoice.create' }, steps: [{ stepId: 'a', wait: { record: { resource: 'invoice', id: '$input.id' }, until: { field: 'status', eq: 'approved' } } }, { stepId: 'b', when: { field: '$steps.a.code', ne: null }, delay: '1h' }] }, '/steps/1/when/field'],
    ] as const) {
      const { draft } = readingOf(app, definition)
      const [mine] = faultsIn(definition, draft, app, app.pages)
      expect(mine?.at, JSON.stringify(definition)).toBe(at)
      const said = await faultsOf(definition)
      expect(said.some((one) => one.startsWith(`/definition${at}`)), `${at}: ${said.join()}`).toBe(true)
    }
    // what a step gives that may be refused, as it expects, is there once it is asked that it went through: until then the save takes it, and the page has a word for it
    const made_ = product('a', 'x', { expect: ['unique_conflict'], ...keeps })
    for (const [when, isThere] of [[undefined, false], [{ field: '$steps.a.code', ne: null }, false], [{ any: [{ field: '$steps.a.code', eq: null }, big] }, false], [{ field: '$steps.a.code', eq: null }, true], [{ all: [big, { field: '$steps.a.code', eq: null }] }, true], [{ not: { field: '$steps.a.code', ne: null } }, true]] as const) {
      const definition = { trigger: { type: 'invoice.create' }, steps: [made_, product('b', '$steps.a.called', when === undefined ? {} : { when })] }
      const { draft } = readingOf(app, definition)
      expect(namesBefore(app, definition, draft, 1, when).some(({ field }) => field === '$steps.a.called'), JSON.stringify(when)).toBe(isThere)
      expect(faultsIn(definition, draft, app, app.pages).map(({ at, is }) => [at, is])).toEqual(isThere ? [] : [['/steps/1/requestBody/name', 'note']])
      expect(await faultsOf(definition)).toEqual([])
    }
    // and a condition of a step alone, as deep as the page takes it
    const edit = setWhen({ trigger: { type: 'invoice.create' }, steps: [{ stepId: 'a', delay: '1h' }] }, 0, { not: { all: [{ any: [{ not: big }] }] } })
    expect('definition' in edit && (await faultsOf(edit.definition))).toEqual([])
  })
})
const NOWHERE: Place = { terms: { one: undefined, oneOf: spaced, fieldsOf: () => [], many: spaced, listOf: () => undefined, at: () => undefined, acts: () => false }, resource: '', ruled: '', counted: false, inputs: new Map() }
