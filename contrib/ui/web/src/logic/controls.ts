// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The actions of a record: the controls its document offers that the UI can also run. A control the API grants but the UI has no executor
// for is not an action and is not drawn: a button or a link must do what its label says on the running app, never lead to a placeholder.
import { t } from '../i18n'
import type { Controls } from '../sdk'
import { words } from './fields'

/** How the UI runs a control: `form` opens the form of a record, `confirm` asks the person first and then runs the control. */
export type Executor = 'form' | 'confirm'

/**
 * The executors the UI has, by the name of the control. It is empty today: the form (`update`, `patch`) and the confirmation of a delete
 * are built in the next stories, and each adds its names here with its screen. A Map, so a name such as `constructor` is never found.
 */
const EXECUTORS: ReadonlyMap<string, Executor> = new Map()

/** The executor of a control, or undefined when the UI has none (then the control is not drawn). */
export function executorOf(name: string): Executor | undefined {
  return EXECUTORS.get(name)
}

export interface Action {
  /** The name of the control in the document (`patch`, `delete`, a move such as `approve`). */
  readonly name: string
  readonly label: string
  readonly executor: Executor
}

const KNOWN: ReadonlySet<string> = new Set(['update', 'patch', 'delete', 'restore'])

/**
 * One action for each control of a record that the document offers AND the UI can run, in the order the document lists them. `update` and
 * `patch` both say "Edit": one action stands for them. A control the viewer lacks is not in `_controls`, so it is not here: the screen never
 * decides it from a role.
 */
export function actionsOf(controls: Controls | undefined): readonly Action[] {
  const seen = new Set<string>()
  const out: Action[] = []
  for (const name of Object.keys(controls ?? {})) {
    const executor = executorOf(name)
    if (executor === undefined) continue
    const label = KNOWN.has(name) ? t(`control.${name}`) : words(name)
    if (seen.has(label)) continue
    seen.add(label)
    out.push({ name, label, executor })
  }
  return out
}
