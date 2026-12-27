// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The tables of the ready-made rules, and who may write a list that one of them leans on. That a real application saves each of them, and lets in whom it says, is
// templates_test.go and choice_test.go of contrib/ui.
import { describe, expect, it } from 'vitest'
import { choiceOf, handlersOf, listsOf, nameOfTable, partsOf, writersOf } from './people'
import { type Choice, TEMPLATES, asksStays, joined, mayBeEmpty, ruledOf, staysOpen, tableOf } from './templates'

const op = (name: string, more: object = {}) => ({ name, op: name, effect: ['list', 'get'].includes(name) ? 'read' : 'write', ...more })
const step = (name: string, more: object = {}) => op(name, { op: 'patch', ...more })
const USUAL = ['list', 'create', 'get', 'update', 'patch', 'delete', 'restore', 'erase']
const STATUS = { name: 'status', type: 'string', default: 'new', options: ['new', 'approved'], strict: true }
const page = (operations: readonly object[], fields: readonly object[] = []) => ({ operations, resources: [{ name: 'x', fields }] })
const usual = USUAL.map((name) => op(name, name === 'create' ? { fields: [STATUS] } : {}))
const APPROVE = step('approve', { sets: 'status', to: 'approved' })

const invoice = ruledOf(page([...usual, APPROVE], [{ name: 'writers', kind: '[]string' }]))
const plain = ruledOf(page(usual))
const MANAGERS = { resource: 'member', edge: 'account_id', only: { field: 'position', value: 'manager' } }
const keys = (choice: Choice, of = invoice) => tableOf(of, choice).rows.map(({ key }) => key)
const row = (choice: Choice, key: string, of = invoice) => tableOf(of, choice).rows.find((one) => one.key === key)?.when

describe('ruledOf', () => {
  it('reads the steps of a resource, and what is none: a read of its own, the bytes of a file, a step back to the first state', () => {
    const { has, steps, writers } = ruledOf(page([...usual, APPROVE, step('reopen', { sets: 'status', to: 'new' }), step('note', {}), step('evaluate', { effect: 'read' }), op('upload_photo', { op: '' }), op('open_photo', { op: 'get', effect: 'read' })], [{ name: 'writers', kind: 'string' }]))
    expect([...has].toSorted()).toEqual(USUAL.toSorted())
    expect(steps.map(({ name, to, back }) => [name, to, back])).toEqual([['approve', 'approved', false], ['reopen', 'new', true], ['note', undefined, false]])
    expect(writers).toBe(false) // (a field that the application calls so)
    expect(invoice.writers).toBe(true)
    expect(ruledOf('nothing')).toEqual({ has: new Set(), steps: [], writers: false, wholes: [] })
  })
})

describe('tableOf', () => {
  it('has the lines of the choice, a refusal first, and names the operations in every one but that of the owners', () => {
    expect(TEMPLATES.map((template) => keys({ template }))).toEqual([
      ['approved-stays', 'only-an-owner', 'a-person-decides', 'owners'],
      ['approved-stays', 'only-an-owner', 'a-person-decides', 'owners', 'your-own'],
      ['approved-stays', 'only-an-owner', 'a-person-decides', 'owners', 'everybody-reads', 'your-own'],
      ['approved-stays', 'only-an-owner', 'a-person-decides', 'owners', 'everybody-reads'],
      ['approved-stays', 'only-an-owner', 'a-person-decides', 'owners', 'everybody'],
    ])
    for (const template of TEMPLATES) {
      for (const owners of [undefined, MANAGERS]) {
        for (const byOthers of [false, true]) {
          for (const { key, when } of tableOf(invoice, { template, ...(owners === undefined ? {} : { owners }), everybody: MANAGERS, answers: { approve: { byOthers } } }).rows) {
            expect(JSON.stringify(when).includes('"$request.action"'), `${template} ${key}`).toBe(key !== 'owners')
          }
        }
      }
    }
  })

  it('asks for nothing that the resource has not', () => {
    const fixed = ruledOf(page(['list', 'create', 'get', 'delete'].map((name) => op(name)))) // (records that never change)
    for (const template of TEMPLATES) expect(JSON.stringify(tableOf(fixed, { template })), template).not.toMatch(/update|patch|restore/)
    expect(keys({ template: 'own' }, plain)).toEqual(['owners', 'your-own'])
    expect(keys({ template: 'own' }, ruledOf(page([op('list'), op('get'), APPROVE])))).toEqual(['only-an-owner', 'a-person-decides', 'owners', 'your-own']) // (nothing to keep as it is)
    expect(keys({ template: 'own' }, ruledOf(page([...usual, step('reopen', { sets: 'status', to: 'new' })])))).not.toContain('new-stays') // (no new record could be changed)
  })

  it('lets somebody who did not write a record decide only where that is known', () => {
    const answers = { approve: { byOthers: true } }
    expect(keys({ template: 'together', answers })).toEqual(['approved-stays', 'approved-by-the-step-alone', 'not-your-own', 'a-person-decides', 'owners', 'everybody', 'somebody-else-decides'])
    expect(keys({ template: 'own', answers })).toContain('only-an-owner')
    expect(keys({ template: 'together', answers }, { ...invoice, writers: false })).toContain('only-an-owner')
  })

  it('keeps an edit out of the step that somebody who did not write the record takes, where its field is a strict one too', () => {
    const answers = { approve: { byOthers: true } }
    expect(row({ template: 'together', answers }, 'approved-by-the-step-alone')).toEqual({ all: [{ field: '$request.action', in: ['create', 'update', 'patch'] }, { field: '$new.status', eq: 'approved' }, { any: [{ field: '$old.status', eq: null }, { field: '$old.status', ne: 'approved' }] }] })
    // one that chooses its state has none that a line could name, so an owner takes it
    const chooses = ruledOf(page([...usual, step('decide', { sets: 'status' })], [{ name: 'writers', kind: '[]string' }]))
    expect(keys({ template: 'together', answers: { decide: { byOthers: true } } }, chooses)).toEqual(['only-an-owner', 'a-person-decides', 'owners', 'everybody'])
  })

  it('keeps the state of a step from a new record and from an edit, where the field is no strict one', () => {
    const loosely = (more: object, ...steps: object[]) => ruledOf(page([...USUAL.map((name) => op(name, ['create', 'patch'].includes(name) ? { fields: [{ ...STATUS, strict: false, ...more }] } : {})), ...steps]))
    const by = (of: ReturnType<typeof ruledOf>) => row({ template: 'own' }, 'approved-by-the-step-alone', of)
    const to = { field: '$request.action', in: ['create', 'update', 'patch'] }
    const not = { any: [{ field: '$old.status', eq: null }, { field: '$old.status', ne: 'approved' }] }
    expect(by(loosely({ required: true }, APPROVE))).toEqual({ all: [to, { field: '$new.status', eq: 'approved' }, not] })
    expect(by(loosely({}, APPROVE))).toEqual({ all: [to, { field: '$new.status', ne: null }, { field: '$new.status', eq: 'approved' }, not] })
    expect(by(invoice)).toBeUndefined() // (a strict one is changed by its steps alone)
    expect(keys({ template: 'own' }, loosely({}, step('reopen', { sets: 'status', to: 'new' })))).toEqual(['new-by-a-person', 'only-an-owner', 'a-person-decides', 'owners', 'your-own'])
    // under every rule: an AI of an owner may edit under them all
    for (const template of TEMPLATES) expect(keys({ template }, loosely({}, APPROVE)), template).toContain('approved-by-the-step-alone')
  })

  it('lets a state be left by a step alone, where the rest may still be changed after it', () => {
    const FORMS = USUAL.map((name) => op(name, ['create', 'patch'].includes(name) ? { fields: [{ ...STATUS, strict: false, required: true }] } : {}))
    const of = ruledOf(page([...FORMS, APPROVE]))
    const open = { template: 'own', answers: { approve: { open: true } } } as const
    expect(keys(open, of)).toEqual(['approved-is-left-by-a-step', 'approved-by-the-step-alone', 'only-an-owner', 'a-person-decides', 'owners', 'your-own'])
    expect(row(open, 'approved-is-left-by-a-step', of)).toEqual({ all: [{ field: '$request.action', in: ['update', 'patch'] }, { field: '$old.status', eq: 'approved' }, { any: [{ field: '$new.status', eq: null }, { field: '$new.status', ne: 'approved' }] }] })
    expect(choiceOf(of, tableOf(of, open))).toMatchObject({ template: 'own', answers: { approve: { open: true } } })
    expect(keys(open)).toEqual(['only-an-owner', 'a-person-decides', 'owners', 'your-own']) // (a strict one is left by a step in any case)
  })

  it('tells a step that no line can keep: one that chooses its state, or fills in a field as any', () => {
    const FORMS = USUAL.map((name) => op(name, ['create', 'patch'].includes(name) ? { fields: [STATUS, { name: 'priority', type: 'string', options: ['a', 'b'] }, { name: 'credit', type: 'int', strict: true }, { name: 'note', type: 'text' }] } : {}))
    const isLoose = (more: object) => ruledOf(page([...FORMS, step('act', more)])).steps.map(({ loose }) => loose)[0]
    expect(isLoose({ sets: 'priority' })).toBe(true)
    expect(isLoose({ fields: [{ name: 'note', type: 'text' }] })).toBe(true)
    for (const more of [{ sets: 'status' }, { sets: 'priority', to: 'a' }, { sets: 'elsewhere' }, { fields: [{ name: 'credit', type: 'int', strict: true }] }, { fields: [{ name: 'code', type: 'string' }] }, {}]) expect(isLoose(more), JSON.stringify(more)).toBe(false)
  })

  it('keeps two steps that end in one state in one line, and those of two fields apart', () => {
    const two = ruledOf(page([...usual, APPROVE, step('wave_through', { sets: 'status', to: 'approved' }), step('sign', { sets: 'paper', to: 'approved' })]))
    expect(keys({ template: 'owners' }, two)).toEqual(['approved-stays', 'approved-stays-2', 'only-an-owner', 'a-person-decides', 'owners'])
    expect(keys({ template: 'owners', answers: { approve: { open: true }, sign: { open: true } } }, two)).toEqual(['approved-stays', 'only-an-owner', 'a-person-decides', 'owners'])
  })

  it('counts the people of a list, and asks for the filled records where one may be empty', () => {
    expect(tableOf(plain, { template: 'own', everybody: MANAGERS }).inputs).toEqual([{ name: 'people', value: { count: { resource: 'member', where: { all: [{ field: 'account_id', eq: { ref: '$actor.id' } }, { field: 'position', eq: 'manager' }] } } } }])
    expect(tableOf(plain, { template: 'own', everybody: { resource: 'shift', edge: 'account_id', optional: true } }).inputs).toEqual([{ name: 'people', value: { count: { resource: 'shift', where: { all: [{ field: 'account_id', ne: null }, { field: 'account_id', eq: { ref: '$actor.id' } }] } } } }])
    expect(tableOf(plain, { template: 'owners', everybody: MANAGERS }).inputs).toBeUndefined() // (it speaks of nobody else)
    expect(row({ template: 'read', owners: MANAGERS }, 'only-an-owner-or-somebody-on-the-list')).toEqual({ all: [{ field: '$request.action', in: ['approve'] }, { field: '$actor.owner', eq: false }, { field: '$input.deciders', lt: 1 }] })
  })
})

describe('the key of a line', () => {
  const VALID = /^[a-z][a-z0-9_-]{0,63}$/
  it('is one that the service takes, whatever letters a state is written in and however long it is, and no two are the same', () => {
    const states = ['Approved', 'approved', 'APPROVED', '2nd look', 'đã duyệt', 'Đã Duyệt', '已批准', '已拒绝', '—', 'x'.repeat(200), `${'x'.repeat(200)}y`, 'wait-', 'ü']
    const of = ruledOf(page([...usual.filter(({ name }) => name !== 'create'), op('create', { fields: [{ ...STATUS, strict: false }] }), ...states.map((to, i) => step(`s${String(i)}`, { sets: 'status', to }))], [{ name: 'writers', kind: '[]string' }]))
    for (const answers of [{}, Object.fromEntries(states.map((_, i) => [`s${String(i)}`, { open: true, byOthers: true }]))]) {
      const all = keys({ template: 'together', answers }, of)
      expect(all.filter((key) => !VALID.test(key))).toEqual([])
      expect(new Set(all).size).toBe(all.length)
      expect(choiceOf(of, tableOf(of, { template: 'together', answers }))?.template).toBe('together')
    }
    expect(keys({ template: 'owners' }, of).slice(0, 8)).toEqual(['approved-stays', 'approved-stays-2', 'approved-stays-3', 'state-2nd-look-stays', 'da-duyet-stays', 'da-duyet-stays-2', 'state-stays', 'state-stays-2'])
  })
})

describe('the parts of a record', () => {
  const deed = ruledOf(page([...usual, APPROVE, step('void', { sets: 'status', to: 'void' }), step('reopen', { sets: 'status', to: 'new' }), step('decide', { sets: 'other' }), step('seal', { sets: 'seal', to: 'wax' })]))
  const ofDeed = (required: boolean) => ({ operations: USUAL.map((name) => op(name, name === 'create' ? { fields: [{ name: 'deed_id', type: 'ref', ...(required ? { required } : {}) }] } : {})), resources: [{ name: 'line', fields: [{ name: 'deed_id', kind: 'ref', part: 'deed' }, { name: 'after_id', kind: 'ref' }] }] })
  const line = joined(ruledOf(ofDeed(true)), (name) => (name === 'deed' ? deed : undefined))
  const [whole] = line.wholes
  const WRITES = { field: '$request.action', in: ['create', 'update', 'patch', 'delete', 'restore'] }

  it('are kept by a line of their own rule in every state that a step of the whole leads to, under each rule', () => {
    for (const template of TEMPLATES) {
      const table = tableOf(line, { template })
      expect(table.inputs).toEqual([{ name: 'decided_deed', value: { count: { resource: 'deed', where: { all: [{ field: 'id', eq: { ref: '$record.deed_id' } }, { any: [{ field: 'status', in: ['approved', 'void'] }, { all: [{ field: 'seal', ne: null }, { field: 'seal', in: ['wax'] }] }] }] } } } }])
      expect(table.rows[0]).toEqual({ key: 'the-deed-is-decided', then: { effect: 'deny' }, when: { all: [WRITES, { field: '$input.decided_deed', gte: 1 }] } })
      expect(choiceOf(line, table)).toMatchObject({ template, openParts: [] })
      const open = tableOf(line, { template, openParts: ['deed_id'] })
      expect(open.inputs).toBeUndefined()
      expect(choiceOf(line, open)).toMatchObject({ template, openParts: ['deed_id'] })
    }
    const maybe = joined(ruledOf(ofDeed(false)), () => deed)
    expect(row({ template: 'own' }, 'the-deed-is-decided', maybe)).toEqual({ all: [WRITES, { field: 'deed_id', ne: null }, { field: '$input.decided_deed', gte: 1 }] })
    expect(keys({ template: 'own' }, joined(ruledOf(ofDeed(true)), () => plain))).toEqual(['owners', 'your-own']) // (a whole about which nothing is decided)
  })

  it('are said to be kept, or not, or in a way nobody can tell here', () => {
    if (whole === undefined) throw new Error('no whole')
    const kept = tableOf(line, { template: 'own' })
    expect(partsOf(line, whole, kept)).toBe('kept')
    expect(partsOf(line, whole, { ...kept, rows: [...kept.rows, { key: 'x', then: { effect: 'allow' }, when: { field: '$actor.id', eq: 'bob' } }] })).toBe('kept') // (a refusal wins)
    expect(partsOf(line, whole, tableOf(line, { template: 'own', openParts: ['deed_id'] }))).toBe('open')
    expect(partsOf(line, whole, { ...kept, inputs: [] })).toBe('unsure')
    expect(partsOf(line, whole, { ...kept, rows: kept.rows.map((one) => ({ ...one, then: { effect: 'allow' } })) })).toBe('unsure')
    expect(partsOf(line, whole, undefined)).toBe('unsure')
  })
})

describe('a step that sets no state', () => {
  const SENT = step('send', { sets: 'status', to: 'sent', from: ['new'], fields: [{ name: 'sent_on', type: 'date' }] })
  const GRANT = step('grant', { fields: [{ name: 'credit', type: 'int', strict: true }] })
  const of = ruledOf(page([...usual, SENT, step('deliver', { sets: 'status', to: 'delivered', from: ['sent'] }), step('reopen', { sets: 'status', to: 'new', from: ['delivered'] }), step('seal', { sets: 'seal', to: 'wax', from: ['ink'] }), step('move', { sets: 'status' }), GRANT, step('touch')]))

  it('is an edit by another name: it is refused with the edits of a record that stays as it is, and of a part', () => {
    expect(row({ template: 'owners' }, 'sent-stays', of)).toEqual({ all: [{ field: '$request.action', in: ['update', 'patch', 'delete', 'grant', 'touch'] }, { field: '$old.status', eq: 'sent' }] })
    const deed = ruledOf(page([...usual, APPROVE]))
    const part = joined({ ...of, wholes: [{ edge: 'deed_id', resource: 'deed', optional: false, decided: [], within: [] }] }, () => deed)
    expect(row({ template: 'owners' }, 'the-deed-is-decided', part)).toEqual({ all: [{ field: '$request.action', in: ['create', 'update', 'patch', 'delete', 'restore', 'grant', 'touch'] }, { field: '$input.decided_deed', gte: 1 }] })
    const [whole] = part.wholes
    if (whole === undefined) throw new Error('no whole')
    // a rule from before the part had such a step does not keep it
    expect(partsOf(part, whole, tableOf({ ...part, steps: part.steps.filter(({ name }) => name !== 'grant') }, { template: 'owners' }))).toBe('unsure')
    expect(partsOf(part, whole, tableOf(part, { template: 'owners' }))).toBe('kept')
    // and it is asked about where nothing else changes a record
    expect(ruledOf(page([op('list'), op('get'), APPROVE, GRANT])).steps.map((one, _, steps) => asksStays({ has: new Set(), steps, writers: false, wholes: [] }, one))).toEqual([true, false])
  })

  it('leaves open the steps that set one, those that begin where a step ends, or in any state of another field', () => {
    const after = (name: string) => staysOpen(of, of.steps.find((one) => one.name === name)).map((one) => one.name)
    expect(after('send')).toEqual(['deliver', 'seal', 'move'])
    expect(after('deliver')).toEqual(['reopen', 'seal', 'move'])
    expect(staysOpen(of).map((one) => one.name)).toEqual(['send', 'deliver', 'reopen', 'seal', 'move'])
    expect(staysOpen(ruledOf(page([...usual, GRANT])))).toEqual([])
  })
})

describe('handlersOf', () => {
  it('names the parts of the program that a rule has a line for', () => {
    const when = (condition: object) => ({ rows: [{ key: 'a', when: condition, then: { effect: 'allow' } }] })
    expect(handlersOf(when({ all: [{ field: '$request.handler', eq: 'till' }, { field: '$request.action', in: ['create'] }] }))).toEqual(['till'])
    expect(handlersOf(when({ any: [{ field: '$request.handler', in: ['till', 'mail'] }, { field: '$request.handler', eq: '' }] }))).toEqual(['till', 'mail'])
    expect(handlersOf(when({ field: 'name', eq: '$request.handler' }))).toEqual([])
    expect(handlersOf(undefined)).toEqual([])
  })
})

describe('mayBeEmpty', () => {
  it('trusts what a record has to have, and a first value that only a step can change', () => {
    expect([{ required: true }, { strict: true, default: 'new' }].map(mayBeEmpty)).toEqual([false, false])
    expect([undefined, {}, { default: 'new' }, { strict: true }].map(mayBeEmpty)).toEqual([true, true, true, true])
  })
})

describe('choiceOf', () => {
  it('finds the choice that a table was made by, and none in a table that differs from it in anything', () => {
    for (const of of [invoice, plain]) {
      for (const template of TEMPLATES) {
        for (const people of [{}, { everybody: MANAGERS }, { owners: MANAGERS }, { everybody: { resource: 'shift', edge: 'account_id', optional: true }, owners: MANAGERS }]) {
          for (const approve of [{}, { open: true }, { byOthers: true }]) {
            const table = tableOf(of, { template, ...people, answers: { approve } })
            const again = JSON.parse(JSON.stringify(table)) as typeof table
            const found = choiceOf(of, again)
            expect(found?.template).toBe(template)
            expect(found === undefined ? undefined : tableOf(of, found)).toEqual(table)
            const [first, ...others] = again.rows
            // (without its last line, or its first, it may be another choice, and then it is that one to the letter)
            for (const less of [{ ...again, rows: others }, { ...again, rows: again.rows.slice(0, -1) }]) {
              const other = choiceOf(of, less)
              if (other !== undefined) expect(tableOf(of, other)).toEqual(less)
            }
            expect(choiceOf(of, { ...again, rows: [...again.rows, { key: 'bob-too', then: { effect: 'allow' }, when: { field: '$actor.id', eq: 'bob' } }] })).toBeUndefined()
            expect(choiceOf(of, { ...again, rows: [{ ...first, then: { effect: 'allow', fields: ['a'] } }, ...others] })).toBeUndefined()
          }
        }
      }
    }
  })

  it('gives a rule no name for what somebody has called it, nor when the resource has gained a step', () => {
    const table = tableOf(plain, { template: 'own' })
    expect(nameOfTable(plain, table)).toBe('Each their own')
    expect(nameOfTable(invoice, table)).toBeUndefined()
    for (const no of [undefined, null, 3, {}, { rows: 'no' }, { ...table, inputs: [{ name: 'people', value: { count: { resource: 'x', where: { any: [] } } } }] }]) expect(nameOfTable(plain, no)).toBeUndefined()
    expect(nameOfTable(undefined, table)).toBeUndefined()
    // nor one that is not offered for the resource, whose sentence would not hold there
    const loose = ruledOf(page([...usual, step('decide', { sets: 'priority' })].map((one) => (one.name === 'patch' ? { ...one, fields: [{ name: 'priority', type: 'string' }] } : one))))
    expect(TEMPLATES.map((template) => nameOfTable(loose, tableOf(loose, { template })))).toEqual(['Owners only', undefined, undefined, 'Everybody reads, owners write', undefined])
  })
})

describe('writersOf', () => {
  const allow = (key: string, when?: object) => ({ key, then: { effect: 'allow' }, ...(when === undefined ? {} : { when }) })
  const deny = (key: string, when?: object) => ({ key, then: { effect: 'deny' }, ...(when === undefined ? {} : { when }) })
  const owner = { field: '$actor.owner', eq: true }
  const to = (...names: string[]) => ({ field: '$request.action', in: names })
  const table = (...rows: object[]) => ({ hit: 'PRIORITY', outputs: [{ name: 'effect', values: ['deny', 'allow'] }], default: { effect: 'deny' }, rows })
  const is = (...rows: object[]) => writersOf(invoice, table(...rows))

  it('says of the ready-made rules who may write what they rule', () => {
    expect(TEMPLATES.map((template) => writersOf(plain, tableOf(plain, { template })))).toEqual(['owners', 'others', 'others', 'owners', 'others'])
    expect(TEMPLATES.map((template) => writersOf(plain, tableOf(plain, { template, everybody: MANAGERS })))).toEqual(['owners', 'unsure', 'unsure', 'owners', 'unsure'])
    expect(writersOf(plain, tableOf(plain, { template: 'read', owners: MANAGERS }))).toBe('unsure') // (a manager writes it, and could make another)
    expect(writersOf(invoice, tableOf(invoice, { template: 'together', answers: { approve: { byOthers: true } } }))).not.toBe('owners')
  })

  it('takes a list for the owners’ only when no line could let in anybody else', () => {
    const owners = allow('owners', owner)
    expect(is(owners)).toBe('owners')
    expect(is(owners, allow('read', to('get', 'list', 'read')))).toBe('owners')
    expect(is(owners, allow('leave', to('delete')))).toBe('owners') // (it lets nobody in)
    expect(is(allow('owners', { all: [{ all: [owner] }, to('create')] }), allow('all', to('list')))).toBe('owners')
    // a line that anybody meets, whatever it is called
    for (const name of ['create', 'update', 'patch', 'restore', 'approve']) expect(is(owners, allow('owners-too', to(name))), name).toBe('others')
    expect(is(allow('everybody'))).toBe('others')
    expect(is(allow('people', { all: [{ field: '$request.kind', in: ['person', 'agent'] }, { field: 'created_by', eq: { ref: '$actor.id' } }] }))).toBe('others')
    // a line of which nobody can say here whom it means: a person by name, a flow or a module, another count, a condition that is one of two, an action by exclusion
    for (const when of [
      { all: [to('create'), { field: '$actor.id', in: ['bob'] }] },
      { all: [to('create'), { field: '$request.handler', eq: 'people' }] },
      { all: [to('patch'), { field: '$input.staff', gte: 1 }] },
      { any: [owner, { field: '$actor.id', eq: 'bob' }] },
      { not: owner },
      { field: '$request.action', not_in: ['get', 'list'] },
      { ...owner, ne: false },
      // an operation that is worked out when somebody asks may be any
      { field: '$request.action', eq: { ref: '$input.a' } },
      { field: '$request.action', eq: { concat: ['cre', 'ate'] } },
      { field: '$request.action', in: [{ ref: '$input.a' }] },
      { field: '$request.action', in: [{ concat: ['cre', 'ate'] }, 'get'] },
      { field: '$actor.owner', in: [true] },
      'nonsense',
    ]) expect(is(owners, allow('some', when as object)), JSON.stringify(when)).toBe('unsure')
    expect(is(owners, allow('open', to('create')), allow('some', { any: [] }))).toBe('others') // (the worst of them is said)
  })

  it('believes a refusal that no owner can be out of, and no other', () => {
    const open = allow('everybody', to('create', 'update', 'patch', 'restore', 'approve', 'get'))
    const noOwner = { field: '$actor.owner', eq: false }
    expect(is(open, deny('only-an-owner', noOwner))).toBe('owners')
    expect(is(open, deny('only-an-owner', { all: [noOwner, to('create', 'update', 'patch', 'restore', 'approve')] }))).toBe('owners')
    expect(is(open, deny('only-an-owner', { all: [noOwner, to('create')] }))).toBe('others')
    expect(is(open, deny('only-an-owner', { all: [noOwner, { field: '$input.deciders', lt: 1 }] }))).toBe('unsure')
    expect(is(open, deny('no-bob', { field: '$actor.id', eq: 'bob' }))).toBe('unsure')
  })

  it('can say nothing of a rule it cannot read, or that is judged in another way', () => {
    expect(writersOf(invoice, undefined)).toBe('unsure')
    expect(writersOf(invoice, { ...table(allow('owners', owner)), default: { effect: 'allow' } })).toBe('unsure')
    expect(writersOf(invoice, { ...table(allow('owners', owner)), outputs: [{ name: 'effect', values: ['allow', 'deny'] }] })).toBe('unsure')
    expect(writersOf(invoice, { ...table(allow('owners', owner)), outputs: [{ name: 'effect', values: ['deny', 'allow'] }, { name: 'fields', type: 'list' }] })).toBe('owners')
  })
})

describe('listsOf', () => {
  it('finds the lists of people of any rule, and not a count of what somebody made', () => {
    const count = (resource: string, where: object) => ({ name: resource, value: { count: { resource, where } } })
    const me = { ref: '$actor.id' }
    const inputs = [
      count('member', { field: 'account_id', eq: me }),
      count('seat', { all: [{ any: [{ field: 'actor', in: [me] }] }, { field: 'org_id', eq: { ref: '$record.org_id' } }] }),
      count('claim', { all: [{ field: 'created_by', eq: me }, { field: 'status', eq: 'open' }] }),
      count('line', { field: 'invoice_id', eq: { ref: '$record.id' } }),
      { name: 'folders', value: { values: { resource: 'grant', field: 'folder_id', where: { field: 'user', eq: me } } } },
    ]
    expect(listsOf({ inputs, rows: [] })).toEqual(['member', 'seat', 'grant'])
    expect(listsOf(tableOf(plain, { template: 'own', everybody: MANAGERS }))).toEqual(['member'])
    for (const no of [undefined, 3, {}, { inputs: 'no' }]) expect(listsOf(no)).toEqual([])
  })

  it('finds a list that is read by its ids, wherever who asks is compared with them', () => {
    const me = { ref: '$actor.id' }
    const ids = { name: 'approvers', value: { values: { resource: 'member', field: 'account_id', where: { field: 'position', eq: 'manager' } } } }
    const line = (when: object) => ({ key: 'x', when, then: { effect: 'allow' } })
    expect(listsOf({ inputs: [ids], rows: [line({ all: [{ field: '$request.action', in: ['approve'] }, { any: [{ field: '$actor.id', in: { ref: '$input.approvers' } }] }] })] })).toEqual(['member'])
    expect(listsOf({ inputs: [ids], rows: [line({ not: { field: '$actor.via', intersects: { ref: '$input.approvers' } } })] })).toEqual(['member'])
    expect(listsOf({ inputs: [ids], rows: [line({ field: 'created_by', in: { ref: '$input.approvers' } })] })).toEqual([]) // (it says whose record, and not who asks)
    // through another read: the folders of who asks, and what is under them; and a tree that begins at who asks
    const mine = { name: 'mine', value: { values: { resource: 'grant', field: 'folder_id', where: { field: 'user_id', eq: me } } } }
    const down = { name: 'down', value: { path: { resource: 'folder', edge: 'parent_id', down: true, from: { ref: '$input.mine' } } } }
    expect(listsOf({ inputs: [mine, down], rows: [line({ field: 'folder_id', in: { ref: '$input.down' } })] })).toEqual(['grant', 'folder'])
    expect(listsOf({ inputs: [{ name: 'team', value: { path: { resource: 'seat', edge: 'manager_id', from: me } } }], rows: [] })).toEqual(['seat'])
    const some = { name: 'some', value: { count: { resource: 'team', where: { field: 'lead_id', in: { ref: '$input.approvers' } } } } }
    expect(listsOf({ inputs: [ids, some], rows: [line({ field: '$input.some', gte: 1 })] })).toEqual([])
    // what somebody made themselves is no list, by a sum either
    expect(listsOf({ inputs: [{ name: 'spent', value: { sum: { resource: 'claim', field: 'amount', where: { field: 'created_by', eq: me } } } }], rows: [] })).toEqual([])
  })
})
