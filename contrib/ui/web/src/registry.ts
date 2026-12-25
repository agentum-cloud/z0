// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The one place that says which resource has a screen of its own; every other is drawn by the general ones (views/List.tsx, views/Record.tsx). It is by the
// name of the list in the address, which is core's own for these and the same in every app.
import type { ComponentType } from 'react'
import { ApprovalView, ApprovalsView } from './views/approval'
import { RuleVersionView, RuleView, RulesView } from './views/rule'

interface Views {
  readonly list?: ComponentType<{ plural: string; title: string }>
  readonly record?: ComponentType<{ plural: string; id: string; title: string }>
  /** The list a person comes to its records from, when it is not its own: the versions of a rule stand on the page of the rule. */
  readonly under?: string
  /** Its list and the form of a new one are that other list: a vote is given on the page of the request, which shows what it is about, and by no form of its own. */
  readonly only?: true
}

const VIEWS: Readonly<Record<string, Views>> = {
  approval_requests: { list: ApprovalsView, record: ApprovalView },
  approvals: { under: 'approval_requests', only: true },
  decisions: { list: RulesView, record: RuleView },
  decision_versions: { record: RuleVersionView, under: 'decisions' },
}

const NONE: Views = {}

export const viewsOf = (plural: string): Views => (Object.hasOwn(VIEWS, plural) ? (VIEWS[plural] ?? NONE) : NONE)
