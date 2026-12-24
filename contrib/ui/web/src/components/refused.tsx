// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { t } from '../i18n'
import { words } from '../logic/fields'
import type { Doc, Problem } from '../sdk'
import { ProblemPanel } from './problem'
import { RelatedLinks } from './related-links'

/** Why the service refused a write, in words for the person who asked; a refusal this page has no words for is said in the service's own (the text of a Hook is one). */
export function Refused({ problem, doc }: { problem: Problem; doc?: Doc | undefined }) {
  switch (problem.code) {
    case 'referenced':
      return (
        <>
          <p>{t('trouble.referenced')}</p>
          {doc !== undefined && <RelatedLinks doc={doc} />}
        </>
      )
    case 'last_owner':
      return <p>{t('trouble.last-owner')}</p>
    case 'not_found':
      return <p>{t('trouble.gone')}</p>
    case 'forbidden':
    case 'undetermined':
    case 'insufficient_scope':
      return (
        <>
          <p>{t('trouble.forbidden')}</p>
          {/* the key of a deny row is named for what the person has to do ("needs-two-approvals", docs/policy.md), so it is said in words */}
          {problem.row !== undefined && problem.row !== '' && <p>{t('trouble.rule', { rule: words(problem.row.replaceAll('-', '_')) })}</p>}
          {problem.scope !== undefined && <p>{t('trouble.scope', { scope: problem.scope })}</p>}
        </>
      )
    default:
      return <ProblemPanel problem={problem} />
  }
}
