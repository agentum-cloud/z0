// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Whether the rule in force can let a flow do something at all, read from its lines: who asks is the flow's own account, a program. It is asked where a step is chosen, before
// there is a version whose needs the service reports, and says no more than what is certain: that nothing allows it, or that a line refuses it on every record. What is allowed it
// never says.
import { isObject, rowsIn, shape } from './words'

/** A condition for this flow and this action: undefined where it hangs on the record, or on anything else. */
function holds(node: unknown, flow: string, action: string): boolean | undefined {
  const one = shape(node)
  if (one === undefined) return undefined
  if (!('slot' in one)) {
    const of = one.of.map((part) => holds(part, flow, action))
    if (one.op === 'not') return of[0] === undefined ? undefined : !of[0]
    return of.includes(one.op === 'any') ? one.op === 'any' : of.includes(undefined) ? undefined : one.op === 'all'
  }
  const is: Readonly<Record<string, unknown>> = { '$request.action': action, '$actor.id': flow, '$actor.owner': false, '$actor.present': true, '$request.kind': 'service', '$request.anonymous': false, '$request.token': 'run' }
  const [value, right] = [is[`${one.slot}.${one.name}`], one.right]
  if (value === undefined || right === null) return undefined
  const values = Array.isArray(right) ? (right as readonly unknown[]) : [right]
  if (values.some((each) => isObject(each))) return undefined
  return one.op === 'eq' || one.op === 'in' ? values.includes(value) : one.op === 'ne' || one.op === 'not_in' ? !values.includes(value) : undefined
}

/** Whether no record there may be is one on which the flow may do it, by these lines. */
export function isRefusedToFlow(table: unknown, flow: string, action: string): boolean {
  const lines = rowsIn(table).map((row) => ({ effect: isObject(row['then']) ? row['then']['effect'] : undefined, is: row['when'] === undefined ? true : holds(row['when'], flow, action) }))
  return lines.some(({ effect, is }) => effect === 'deny' && is === true) || !lines.some(({ effect, is }) => effect === 'allow' && is !== false)
}
