// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { flowValue, inspectCondition, type ReadSite } from './condition.ts'
import { canonicalJson, isRecord, keepsNumbers, parseJson, pointer } from './json.ts'

const stepName = (id: string) => id !== 'undo' && /^[a-z][a-z0-9_]{0,39}$/.test(id)
const stepKeys = ['stepId', 'operationId', 'parameters', 'requestBody', 'when', 'delay', 'outputs']
const stepOf = (name: string) => name.startsWith('$steps.') ? name.split('.')[1] : undefined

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

/** Review a local, flat Flow draft. Unknown shapes disable the whole rename.
 * The server still validates references, types and permissions at save. */
export function inspectFlowDraft(text: string) {
  if (!keepsNumbers || text.length > 65536) return
  try {
    const doc = parseJson(text)
    if (!isRecord(doc) || !Array.isArray(doc.steps) || !doc.steps.length ||
      Object.keys(doc).some(key => key !== 'steps' && key !== 'trigger')) return
    if (doc.trigger !== undefined && (!isRecord(doc.trigger) || typeof doc.trigger.type !== 'string' ||
      Object.keys(doc.trigger).some(key => key !== 'type'))) return
    const strings = locations(text)
    const ids = new Map<string, string>()
    const outputs = new Set<string>()
    const reads: ReadSite[] = []
    const visit = (site: ReadSite) => {
      const id = stepOf(site.name)
      if (id === undefined ? doc.trigger === undefined : !outputs.has(site.name)) throw new SyntaxError()
      reads.push(site)
    }
    for (let i = 0; i < doc.steps.length; i++) {
      const step: unknown = doc.steps[i]
      if (!isRecord(step) || Object.keys(step).some(key => !stepKeys.includes(key))) return
      const id = step.stepId
      if (typeof id !== 'string' || !stepName(id) || ids.has(id)) return
      if ((typeof step.operationId === 'string') === (typeof step.delay === 'string')) return
      if (step.outputs !== undefined && (!isRecord(step.outputs) ||
        Object.values(step.outputs).some(v => typeof v !== 'string' || !v.startsWith('$response.body#/')))) return
      const at = '/steps/' + String(i)
      if (step.when !== undefined) {
        const guard = inspectCondition(step.when)
        if (!guard) return
        for (const site of guard.reads) visit({ ...site, pointer: at + '/when' + site.pointer })
      }
      for (const key of ['parameters', 'requestBody']) {
        const body = step[key]
        if (body === undefined) continue
        if (!isRecord(body)) return
        for (const [field, value] of Object.entries(body)) {
          const path = at + pointer(key, field)
          if (key === 'requestBody' && step.operationId === 'evaluate_decision' && field === 'inputs') {
            if (!isRecord(value)) return
            for (const [column, arg] of Object.entries(value)) flowValue(arg, path + pointer(column), visit)
          } else flowValue(value, path, visit)
        }
      }
      if (isRecord(step.outputs)) {
        for (const name of Object.keys(step.outputs)) outputs.add('$steps.' + id + '.' + name)
      }
      ids.set(id, at + '/stepId')
    }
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
