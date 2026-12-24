// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What became of the records this person changed, or found changed, since the lists and records on screen were read. Every screen draws a record through
// `latest`, so the list one goes back to shows at once what was done to the record, and the read behind it changes nothing more.
import { type Doc, link } from '../sdk'
import { member } from './fields'
import { type Store, createStore, perClient } from './store'

interface Became {
  readonly version: number
  /** The record at that version; absent when it is not there any more. */
  readonly doc?: Doc
}

/** By the `self` link of the record. */
export type Changes = ReadonlyMap<string, Became>

export const changesOf = perClient((): Store<Changes> => createStore<Changes>(new Map()))

export function versionOf(doc: Doc): number {
  const version = member(doc, 'version')
  return typeof version === 'number' ? version : 0
}

/** Notes what a record is now, or, with no `now`, that `doc` is there no more. */
export function note(changes: Store<Changes>, doc: Doc, now: Doc | undefined): void {
  const self = link(doc, 'self')
  if (self !== undefined) changes.set(new Map(changes.get()).set(self, now === undefined ? { version: versionOf(doc) + 1 } : { version: versionOf(now), doc: now }))
}

/** The record as far as it is known: `doc`, or what became of it since; undefined when it is not there any more. */
export function latest(changes: Changes, doc: Doc): Doc | undefined {
  const became = changes.get(link(doc, 'self') ?? '')
  return became === undefined || became.version <= versionOf(doc) ? doc : became.doc
}
