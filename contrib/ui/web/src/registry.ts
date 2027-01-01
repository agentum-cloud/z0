// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The one place that says which resource has a screen of its own; every other is drawn by the general ones (views/List.tsx, views/Record.tsx). It is by the
// name of the list in the address, which is core's own for these and the same in every app.
import type { ComponentType } from 'react'
import { Invited } from './components/invited'
import { ApprovalView, ApprovalsView } from './views/approval'
import { FlowView, FlowsView, NewFlow, NewFlowVersion } from './views/flow'
import { RuleEdit } from './views/rule-edit'
import { KeyHelp } from './views/record-form'
import { RuleChoice } from './views/rule-choice'
import { RunView, RunsView } from './views/flow-run'
import { RuleVersionView, RuleView, RulesView } from './views/rule'
import { SettingsView } from './views/settings'
import { TrialView } from './views/trial'

interface Views {
  readonly list?: ComponentType<{ plural: string; title: string }>
  readonly record?: ComponentType<{ plural: string; id: string; title: string }>
  /** The page of a new one, in place of the form. */
  readonly fresh?: ComponentType<{ plural: string; title: string; one: string }>
  /** The page on which one of them is tried, with nothing written. */
  readonly trial?: ComponentType<{ id?: string }>
  /** The list a person comes to its records from, when it is not its own: the versions of a rule stand on the page of the rule. */
  readonly under?: string
  /**
   * There is no form of it: its records are made and changed on a page of their own, that of `under` when there is one, whose list is then its list too. A vote is
   * given on the page of the request, which shows what it is about.
   */
  readonly only?: true
}

const VIEWS: Readonly<Record<string, Views>> = {
  approval_requests: { list: ApprovalsView, record: ApprovalView },
  approvals: { under: 'approval_requests', only: true },
  decisions: { list: RulesView, record: RuleView, fresh: RuleChoice, trial: TrialView },
  decision_versions: { record: RuleVersionView, fresh: RuleEdit, under: 'decisions' },
  flows: { list: FlowsView, record: FlowView, fresh: NewFlow },
  flow_versions: { record: RuleVersionView, fresh: NewFlowVersion, under: 'flows' },
  flow_runs: { list: RunsView, record: RunView, only: true },
  flow_steps: { under: 'flow_runs' },
  flow_waits: { under: 'flow_runs' },
  settings: { list: SettingsView, record: SettingsView, only: true },
  // (a session is made by signing in, and by nothing a person could fill in, though the rules let them, for that is what a sign-in asks)
  sessions: { only: true },
}

/** What stands over a list of a module, also where the application has given the list a place among its own. */
export const OVER: Readonly<Record<string, ComponentType>> = { users: Invited, api_keys: KeyHelp }

const NONE: Views = {}

/** A list of the application's own (`own` has their paths) is drawn by the general screens, also when it is called as one of these is: an app without the module of the settings may have its own. */
export const viewsOf = (plural: string, own: ReadonlySet<string>): Views => (Object.hasOwn(VIEWS, plural) && !own.has(`/${plural}`) ? (VIEWS[plural] ?? NONE) : NONE)
