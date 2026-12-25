// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the screens of the runs read. Of everything beside a run there are three answers and never two: it is there, there is none, or this person may not see it. An
// answer that is none of these (no connection, a fault of the service) fails the screen, for it says nothing.
import type { Doc, Hypermedia, Result } from '../sdk'
import { isTold, textOf } from './fields'
import { startedBy, triggerOf } from './flow-words'
import { pathsOf } from './rule-read'

export type Seen<T> = { readonly state: 'is'; readonly of: T } | { readonly state: 'none' } | { readonly state: 'unseen' }
export const seen = <T>(of: Seen<T>): T | undefined => (of.state === 'is' ? of.of : undefined)

const HIDDEN: ReadonlySet<string> = new Set(['not_found', 'forbidden', 'undetermined', 'insufficient_scope'])
function seenOf<T>(read: Result<T>): Seen<T> {
  if (read.ok) return { state: 'is', of: read.data }
  if (HIDDEN.has(read.problem.code)) return { state: 'unseen' }
  throw new Error(read.problem.title)
}
/** The record that a field of a run names. */
async function look(hm: Hypermedia, list: string, run: Doc, field: string, signal: AbortSignal): Promise<Seen<Doc>> {
  const id = textOf(run, field)
  if (id === '') return { state: isTold(run, field) ? 'none' : 'unseen' }
  return seenOf(await hm.get(`${list}/${id}`, { signal }))
}

const RUNS = '/flow_runs'
/** The most rows of a run that are read, the newest first, so that the step it stopped at is among them: a run over a long list has more, and then the page says so. */
const [PAGE, PAGES] = [200, 10]

export interface RunRead {
  readonly run: Doc
  readonly flow: Seen<Doc>
  readonly version: Seen<Doc>
  readonly steps: Seen<readonly Doc[]>
  readonly waits: Seen<readonly Doc[]>
  /** There are more rows than were read. */
  readonly more: boolean
  /** The path of the list of each resource, by its name. */
  readonly paths: ReadonlyMap<string, string>
}

async function rowsOf(hm: Hypermedia, list: string, run: string, signal: AbortSignal): Promise<{ readonly rows: Seen<readonly Doc[]>; readonly more: boolean }> {
  const read = await hm.list(`${list}?${new URLSearchParams({ flow_run_id: run, sort: '-created_at', limit: String(PAGE) }).toString()}`, { pages: PAGES, signal })
  const rows = seenOf(read)
  return { rows: rows.state === 'is' ? { state: 'is', of: rows.of.items } : rows, more: rows.state === 'is' && rows.of.more !== undefined }
}

export async function readRun(hm: Hypermedia, path: string, signal: AbortSignal): Promise<Result<RunRead>> {
  const read = await hm.get(path, { signal })
  if (!read.ok) return read
  const [run, id] = [read.data, textOf(read.data, 'id')]
  const [flow, version, steps, waits, paths] = await Promise.all([look(hm, '/flows', run, 'flow_id', signal), look(hm, '/flow_versions', run, 'flow_version_id', signal), rowsOf(hm, '/flow_steps', id, signal), rowsOf(hm, '/flow_waits', id, signal), pathsOf(hm).get()])
  return { ...read, data: { run, flow, version, steps: steps.rows, waits: waits.rows, more: steps.more || waits.more, paths } }
}

/** The runs of a list: those that stopped, those that go on, and the last that are over. */
export interface RunsRead {
  readonly stopped: readonly Doc[]
  readonly live: readonly Doc[]
  readonly over: readonly Doc[]
  readonly more: { readonly stopped: boolean; readonly live: boolean; readonly over: boolean }
  /** By their ids, as far as this person may read them. */
  readonly flows: ReadonlyMap<string, Doc>
  readonly versions: ReadonlyMap<string, Doc>
  /** The rows of the steps that the stopped runs stand at. */
  readonly steps: readonly Doc[]
  /** The runs that wait for a record. */
  readonly waits: ReadonlySet<string>
  readonly paths: ReadonlyMap<string, string>
}

const [MOST, LAST] = [200, 50]
const isUnknown = (run: Doc): boolean => textOf(run, 'incident_code') === 'outcome_unknown'

/** `path` is the list, with `?flow_id=` for the runs of one flow. */
export async function readRuns(hm: Hypermedia, path: string, signal: AbortSignal): Promise<Result<RunsRead>> {
  const [list = RUNS, only = ''] = path.split('?')
  const listed = (more: Readonly<Record<string, string>>) => hm.list(`${list}?${new URLSearchParams([...new URLSearchParams(only), ...Object.entries(more)]).toString()}`, { pages: 1, signal })
  const [stopped, live, over, paths] = await Promise.all([
    listed({ status: 'incident', sort: '-updated_at', limit: String(MOST) }),
    listed({ status_in: 'running,paused,compensating', sort: '-created_at', limit: String(MOST) }),
    listed({ status_in: 'completed,compensated,terminated', sort: '-created_at', limit: String(LAST) }),
    pathsOf(hm).get(),
  ])
  if (!stopped.ok) return stopped
  if (!live.ok) return live
  if (!over.ok) return over
  const all = [...stopped.data.items, ...live.data.items, ...over.data.items]
  const beside = async (from: string, name: string, ids: readonly string[], more: Readonly<Record<string, string>> = {}): Promise<readonly Doc[]> => {
    const wanted = [...new Set(ids.filter((id) => id !== ''))]
    if (wanted.length === 0) return []
    const pages: (readonly Doc[])[] = []
    for (let i = 0; i < wanted.length; i += MOST) {
      const read = seenOf(await hm.list(`${from}?${new URLSearchParams({ [name]: wanted.slice(i, i + MOST).join(','), ...more, limit: String(MOST) }).toString()}`, { pages: PAGES, signal }))
      pages.push(seen(read)?.items ?? [])
    }
    return pages.flat()
  }
  const byId = (docs: readonly Doc[]) => new Map(docs.map((doc) => [textOf(doc, 'id'), doc]))
  const [flows, versions, steps, waits] = await Promise.all([
    beside('/flows', 'id_in', all.map((run) => textOf(run, 'flow_id'))),
    beside('/flow_versions', 'id_in', all.map((run) => textOf(run, 'flow_version_id'))),
    // (why a run stopped is said by its own code. Its rows add the line of a rule, and that somebody has said what became of a step: there all of them are asked for)
    Promise.all([
      beside('/flow_steps', 'flow_run_id_in', stopped.data.items.filter((run) => !isUnknown(run)).map((run) => textOf(run, 'id')), { status_in: 'active,failed', sort: '-created_at' }),
      beside('/flow_steps', 'flow_run_id_in', stopped.data.items.filter(isUnknown).map((run) => textOf(run, 'id')), { sort: '-created_at' }),
    ]).then((both) => both.flat()),
    beside('/flow_waits', 'flow_run_id_in', live.data.items.map((run) => textOf(run, 'id')), { status: 'waiting' }),
  ])
  return {
    ...stopped,
    data: {
      stopped: stopped.data.items,
      live: live.data.items,
      over: over.data.items,
      more: { stopped: stopped.data.more !== undefined, live: live.data.more !== undefined, over: over.data.more !== undefined },
      flows: byId(flows),
      versions: byId(versions),
      steps,
      waits: new Set(waits.map((wait) => textOf(wait, 'flow_run_id'))),
      paths,
    },
  }
}

/** The resource of the record that a run is about, by the version it follows; empty when this person cannot know. */
export const startOf = (version: Doc | undefined): string => (version === undefined ? '' : startedBy(textOf(version, 'trigger_type') || triggerOf(Reflect.get(version, 'definition'))))
