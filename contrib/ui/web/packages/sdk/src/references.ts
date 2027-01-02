// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import type { ReadSite } from './condition.ts'
import { canonicalJson, isRecord, keepsNumbers, parseJson, pointer } from './json.ts'

const stepName = (id: string) => id !== 'undo' && /^[a-z][a-z0-9_]{0,39}$/.test(id)
const stepOf = (name: string) => name.startsWith('$steps.') ? name.split('.')[1] : undefined
const callKeys = ['operationId', 'parameters', 'requestBody', 'signature']
const bodyKeys = [...callKeys, 'stepId', 'when', 'outputs', 'expect', 'compensate']
const stepKeys = [...bodyKeys, 'end', 'delay', 'wait', 'each', 'steps']

type Visit = (site: ReadSite) => void

function read(name: string, path: string, role: ReadSite['role'], visit: Visit) {
  if (!/^\$(?:steps\.[a-z][a-z0-9_]*|input|item)\.[a-z][a-z0-9_]*$/.test(name)) throw new SyntaxError()
  visit({ pointer: path, name, role })
}

function objectOf(value: unknown, keys?: readonly string[]): Readonly<Record<string, unknown>> {
  if (!isRecord(value) || (keys && Object.keys(value).some(key => !keys.includes(key)))) throw new SyntaxError()
  return value
}

function items(value: unknown): readonly unknown[] {
  if (!Array.isArray(value)) throw new SyntaxError()
  return value
}

// Inside a term a ref alone reads a source: any other string is a text, one that looks like a reference too.
function term(node: unknown, path: string, visit: Visit) {
  if (!isRecord(node)) {
    if (Array.isArray(node)) throw new SyntaxError()
    return
  }
  const [name = '', ...more] = Object.keys(node)
  if (more.length > 0) throw new SyntaxError()
  const at = path + pointer(name)
  if (name === 'ref' && typeof node.ref === 'string') read(node.ref, at, 'ref', visit)
  else if (name === 'size') term(node.size, at, visit)
  else if (name !== 'now') items(node[name]).forEach((arg, i) => { term(arg, at + '/' + String(i), visit) })
}

/** The reads of a condition of any shape the service takes in a flow. An unknown one throws. */
export function conditionReads(node: unknown, path: string, visit: Visit) {
  const keys = Object.keys(objectOf(node))
  const { all, any, not, field } = objectOf(node)
  if (keys.length === 1 && not !== undefined) conditionReads(not, path + '/not', visit)
  else if (keys.length === 1 && (all ?? any) !== undefined) {
    items(all ?? any).forEach((child, i) => { conditionReads(child, path + pointer(keys[0] ?? '', String(i)), visit) })
  } else {
    const op = keys.find(key => key !== 'field')
    if (keys.length !== 2 || typeof field !== 'string' || op === undefined) throw new SyntaxError()
    if (field.startsWith('$')) read(field, path + '/field', 'field', visit)
    const right = objectOf(node)[op]
    if (Array.isArray(right)) right.forEach((one, i) => { term(one, path + pointer(op, String(i)), visit) })
    else term(right, path + pointer(op), visit)
  }
}

// What a step sends has a direct reference too, and a literal that reads nothing.
function valueReads(value: unknown, path: string, visit: Visit) {
  if (typeof value === 'string') {
    if (value.startsWith('$')) read(value, path, 'direct', visit)
  } else if (!isRecord(value) || Object.keys(value).length !== 1 || !Object.hasOwn(value, 'literal')) term(value, path, visit)
}

function callReads(call: Readonly<Record<string, unknown>>, at: string, visit: Visit) {
  for (const part of ['parameters', 'requestBody']) {
    if (call[part] === undefined) continue
    for (const [name, value] of Object.entries(objectOf(call[part]))) {
      const path = at + pointer(part, name)
      // (the inputs and the new of an evaluate are objects of values, whatever their names)
      if (part === 'requestBody' && call.operationId === 'evaluate_decision' && (name === 'inputs' || name === 'new')) {
        for (const [column, arg] of Object.entries(objectOf(value))) valueReads(arg, path + pointer(column), visit)
      } else valueReads(value, path, visit)
    }
  }
}

// Locate just the strings to edit in already parsed JSON. Keeping the original
// text also keeps literal scale (1.00), whitespace and escapes outside the edits.
function locations(text: string) {
  const tokens = text.matchAll(/"(?:[^"\\]|\\.)*"|[{}[\]]|[^\s,:"{}[\]]+/g)
  const next = () => {
    const token = tokens.next()
    if (token.done) throw new SyntaxError()
    return token.value
  }
  const strings = new Map<string, RegExpExecArray>()
  function scan(token: RegExpExecArray, at: string, depth: number) {
    if (depth > 48) throw new RangeError()
    if (token[0] === '{') {
      const keys = new Set<string>()
      for (let key = next(); key[0] !== '}'; key = next()) {
        const name: unknown = JSON.parse(key[0])
        if (typeof name !== 'string' || keys.has(name)) throw new SyntaxError()
        keys.add(name)
        scan(next(), at + pointer(name), depth + 1)
      }
    } else if (token[0] === '[') {
      let i = 0
      for (let item = next(); item[0] !== ']'; item = next()) {
        scan(item, at + '/' + String(i++), depth + 1)
      }
    } else if (token[0].startsWith('"')) strings.set(at, token)
  }
  scan(next(), '', 0)
  return strings
}

/** Review a local Flow draft: what each step reads of the steps before it, and a new name for one of them. Unknown shapes disable the whole rename.
 * The server still validates references, types and permissions at save. */
export function inspectFlowDraft(text: string) {
  if (!keepsNumbers || text.length > 65536) return
  try {
    const doc = objectOf(parseJson(text), ['steps', 'trigger'])
    if (doc.trigger !== undefined) objectOf(doc.trigger, ['type', 'criteria', 'fields', 'schedule', 'at'])
    const strings = locations(text)
    const ids = new Map<string, string>()
    const outputs = new Set<string>()
    const reads: ReadSite[] = []
    const walk = (steps: unknown, base: string, body: boolean) => {
      const visit = (site: ReadSite) => {
        const known = site.name.startsWith('$input.') ? doc.trigger !== undefined : site.name.startsWith('$item.') ? body : outputs.has(site.name)
        if (!known) throw new SyntaxError()
        reads.push(site)
      }
      if (items(steps).length === 0) throw new SyntaxError()
      const kept: string[] = []
      items(steps).forEach((one, i) => {
        const step = objectOf(one, body ? bodyKeys : stepKeys)
        const at = base + '/' + String(i)
        const id = step.stepId
        if (typeof id !== 'string' || !stepName(id) || ids.has(id)) throw new SyntaxError()
        ids.set(id, at + '/stepId')
        if (['operationId', 'delay', 'wait', 'each'].filter(key => step[key] !== undefined).length !== 1) throw new SyntaxError()
        if (step.when !== undefined) conditionReads(step.when, at + '/when', visit)
        callReads(step, at, visit)
        if (step.wait !== undefined) {
          const wait = objectOf(step.wait, ['record', 'until', 'timeout', 'deadline'])
          valueReads(objectOf(wait.record, ['resource', 'id']).id, at + '/wait/record/id', visit)
          conditionReads(wait.until, at + '/wait/until', visit)
          if (wait.deadline !== undefined) valueReads(wait.deadline, at + '/wait/deadline', visit)
        }
        if (step.each !== undefined) {
          callReads(objectOf(step.each, ['operationId', 'parameters']), at + '/each', visit)
          walk(step.steps, at + '/steps', true)
        }
        const names = Object.keys(objectOf(step.outputs ?? {}))
        if (step.expect !== undefined) names.push('code', 'row')
        if (step.each !== undefined) names.push('count', 'failed')
        if (step.outputs === undefined && step.operationId !== undefined) names.push('ids', 'first') // (of a list: the text does not say which call is one)
        for (const name of names) {
          kept.push('$steps.' + id + '.' + name)
          outputs.add('$steps.' + id + '.' + name)
        }
        if (step.end !== undefined) conditionReads(step.end, at + '/end', visit)
        if (step.compensate !== undefined) callReads(objectOf(step.compensate, callKeys), at + '/compensate', visit)
      })
      if (body) for (const name of kept) outputs.delete(name) // a body is read in the body alone
    }
    walk(doc.steps, '/steps', false)
    return {
      steps: [...ids.keys()], reads,
      rename(from: string, to: string) {
        const declaration = ids.get(from)
        if (!declaration || !stepName(to) || ids.has(to)) return
        const edits = [{ pointer: declaration, before: from, after: to }]
        for (const site of reads) {
          if (stepOf(site.name) !== from) continue
          edits.push({ pointer: site.pointer, before: site.name, after: '$steps.' + to + site.name.slice(('$steps.' + from).length) })
        }
        const patches = []
        for (const edit of edits) {
          const token = strings.get(edit.pointer)
          if (!token || JSON.parse(token[0]) !== edit.before) return
          patches.push({ start: token.index, end: token.index + token[0].length, value: JSON.stringify(edit.after) })
        }
        let result = ''
        let pos = 0
        for (const patch of patches.sort((a, b) => a.start - b.start)) {
          result += text.slice(pos, patch.start) + patch.value
          pos = patch.end
        }
        result += text.slice(pos)
        if (result.length > 65536) return
        return { edits, text: result }
      },
    }
  } catch {
    return
  }
}

/** A wait on the record just made, followed by one call on timeout. */
export interface TimedCall {
  readonly resource: string
  readonly field: string
  /** The states that end the wait, one or more. */
  readonly until: readonly string[]
  readonly timeout: string
  readonly operation: string
  readonly refusal: string
  readonly waitId: string
  readonly callId: string
}

/** The wait has a code only on timeout. The action still needs permission at the time of the write. */
export function timedCallDefinition({ resource, field, until, timeout, operation, refusal, waitId, callId }: TimedCall) {
  return {
    trigger: { type: resource + '.create' },
    steps: [
      { stepId: waitId, wait: { record: { resource, id: '$input.id' }, until: { field, ...(until.length === 1 ? { eq: until[0] } : { in: until }) }, timeout }, expect: ['wait_timeout'] },
      { stepId: callId, when: { field: '$steps.' + waitId + '.code', ne: null }, operationId: operation, parameters: { id: '$input.id' }, ...(refusal === '' ? {} : { expect: [{ row: refusal }] }) },
    ],
  }
}

/** Open only definitions the form can reproduce in full, including the identity of both steps. */
export function inspectTimedCall(text: string): TimedCall | undefined {
  if (text.length > 65536) return
  try {
    const doc = parseJson(text)
    if (!isRecord(doc) || !Array.isArray(doc.steps) || doc.steps.length !== 2) return
    const [first, last] = doc.steps as unknown[]
    if (!isRecord(first) || !isRecord(last) || !isRecord(first.wait)) return
    const { record, until, timeout } = first.wait
    if (!isRecord(record) || !isRecord(until) || typeof record.resource !== 'string' ||
      typeof until.field !== 'string' || typeof timeout !== 'string' ||
      typeof first.stepId !== 'string' || typeof last.stepId !== 'string' || typeof last.operationId !== 'string' ||
      !stepName(first.stepId) || !stepName(last.stepId) || first.stepId === last.stepId) return
    const states = (Array.isArray(until.in) ? until.in : [until.eq]) as readonly unknown[]
    if (!states.every((state) => typeof state === 'string')) return
    const expected: unknown = Array.isArray(last.expect) ? last.expect[0] : undefined
    const call = {
      resource: record.resource, field: until.field, until: states, timeout,
      operation: last.operationId, waitId: first.stepId, callId: last.stepId,
      refusal: isRecord(expected) && typeof expected.row === 'string' ? expected.row : '',
    }
    locations(text) // reject duplicate members before comparing the parsed objects
    return canonicalJson(timedCallDefinition(call)) === canonicalJson(doc) ? call : undefined
  } catch {
    return
  }
}
