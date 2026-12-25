// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What a run and its steps are called: by the flow and the record they are of. A record this person may not see is said to be one, and never by its id.
import { use, useMemo } from 'react'
import { t } from '../i18n'
import type { Doc } from '../sdk'
import { MeContext } from './actors'
import { calledAction, thingOf } from './approvals'
import { SHORT, spaced, textOf } from './fields'
import type { Call } from './flow-run'
import { type FlowTerms, callWords } from './flow-words'
import { type Wanted, labelOf, useLabels } from './refs'
import { anyOf, plain } from './words'

/** A record, by its resource and its id. */
export interface Ref {
  readonly resource: string
  readonly id: string
  /** It may have been deleted, by the very step that is asked about: then it is looked for among those too. */
  readonly deleted?: true
}
export interface NamedRecord {
  readonly state: 'pending' | 'known' | 'unseen'
  /** "quote “Two tables”", or "a quote you may not see". */
  readonly text: string
  /** Its page, when it can be opened. */
  readonly to?: string
}
export type RecordNames = (of: Ref) => NamedRecord

const DELETED = '?include_deleted=true'
/** The names of these records, all of a list asked for together, from the lists that this person may open. */
export function useRecordNames(refs: readonly Ref[], paths: ReadonlyMap<string, string>): RecordNames {
  const { lists } = use(MeContext)
  const wanted = useMemo((): Wanted => {
    const ids = new Map<string, Set<string>>()
    for (const { resource, id, deleted } of refs) {
      const path = paths.get(resource)
      const from = deleted === true ? `${path ?? ''}${DELETED}` : (path ?? '')
      if (path !== undefined && lists.has(path) && id !== '') ids.set(from, (ids.get(from) ?? new Set<string>()).add(id))
    }
    return ids
  }, [refs, paths, lists])
  const labels = useLabels(wanted)
  return useMemo(() => {
    return ({ resource, id, deleted }) => {
      const unseen = { state: 'unseen', text: resource === '' ? t('run.record-unseen') : t('run.one-unseen', { one: plain(anyOf(spaced(resource))) }) } as const
      const path = paths.get(resource)
      if (path === undefined || !lists.has(path) || id === '') return unseen
      const label = labelOf(labels, deleted === true ? `${path}${DELETED}` : path, id)
      if (label.state === 'pending') return { state: 'pending', text: spaced(resource) }
      if (label.state === 'unavailable') return unseen
      const short = id.slice(0, SHORT)
      // (one with no name is called by its resource already)
      const text = label.text.endsWith(` ${short}`) ? thingOf(resource, { text: '', short }) : thingOf(resource, { text: label.text })
      return { state: 'known', text, to: `${path}/${id}` }
    }
  }, [labels, lists, paths])
}

/** What a step does, on what: "“Approve” on quote “Two tables”", "“Create payout”". */
export function callText(call: Call | undefined, node: string, terms: Pick<FlowTerms, 'operationOf' | 'many'> & FlowTerms, names: RecordNames): string {
  if (call === undefined) return `“${node}”`
  const { name, resource, operation } = call
  const [record, of] = [call.record, refOfCall(call) ?? { resource, id: '' }]
  if (name === 'wait') return typeof record === 'object' ? t('run.wait-on', { record: names(of).text }) : t('run.wait')
  if (resource === '' || record === 'made') return `“${plain(callWords(operation, terms))}”`
  const action = name === 'get' ? t('flow.do-get') : calledAction(name)
  return t('run.on', { action, record: names(of).text })
}

/** The records that these calls are about. */
export const refsOf = (calls: readonly (Call | undefined)[]): readonly Ref[] => calls.flatMap((call) => refOfCall(call) ?? [])
export const refOfCall = (call: Call | undefined): Ref | undefined => (call === undefined || typeof call.record !== 'object' || call.resource === '' ? undefined : { resource: call.resource, id: call.record.id, ...(call.name === 'delete' ? { deleted: true } : {}) })

/** The record that a run is about; undefined for one of no record: a run of a schedule, or one that was started by hand of nothing. */
export function recordOf(run: Doc, resource: string): Ref | undefined {
  const id = textOf(run, 'record_id')
  return id === '' ? undefined : { resource, id }
}
