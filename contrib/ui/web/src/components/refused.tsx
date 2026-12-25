// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { useEffect, useState } from 'react'
import { t } from '../i18n'
import { useHypermedia } from '../logic/client'
import { words } from '../logic/fields'
import { pathOfRule } from '../logic/rule-read'
import type { Doc, Problem } from '../sdk'
import { Link } from './link'
import { ProblemPanel } from './problem'
import { RelatedLinks } from './related-links'
import { rowId } from './rule'

/** What a refusal calls the case that no row decided: no allow row fits (docs/policy.md). */
const NO_ROW = 'default'

/** The way to the row that refused, for whoever may read the rules; nothing for anybody else, and while that is not known. */
function ToRule({ decision, row }: { decision: string; row: string }) {
  const hm = useHypermedia()
  const [found, setFound] = useState<{ readonly decision: string; readonly path: string | undefined }>()
  useEffect(() => {
    const control = new AbortController()
    pathOfRule(hm, decision, control.signal).then(
      (path) => {
        if (!control.signal.aborted) setFound({ decision, path })
      },
      () => undefined, // the refusal is said all the same
    )
    return () => {
      control.abort()
    }
  }, [hm, decision])
  if (found?.decision !== decision || found.path === undefined) return null
  return (
    <p>
      <Link to={row === NO_ROW ? found.path : `${found.path}#${encodeURIComponent(rowId(row))}`} className="inline-block py-0.5 underline underline-offset-4 hover:text-primary">
        {t('trouble.rule-look')}
      </Link>
    </p>
  )
}

/** Why a vote was refused, by the code of the fault: another tab, or somebody else, was first. */
const ON_A_VOTE: Readonly<Record<string, string>> = { one_vote: 'trouble.one-vote', request_closed: 'trouble.request-closed' }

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
    case 'insufficient_scope': {
      const { row = '', decision = '', scope, approvable } = problem
      return (
        <>
          <p>{t('trouble.forbidden')}</p>
          {/* the key of a deny row is named for what the person has to do ("needs-two-approvals", docs/policy.md), so it is said in words */}
          {row !== '' && <p>{row === NO_ROW ? t('trouble.rule-default') : t('trouble.rule', { rule: words(row.replaceAll('-', '_')) })}</p>}
          {approvable === true && <p>{t('trouble.approvable')}</p>}
          {row !== '' && decision !== '' && <ToRule decision={decision} row={row} />}
          {scope !== undefined && <p>{t('trouble.scope', { scope })}</p>}
        </>
      )
    }
    default: {
      const said = problem.errors?.map(({ code }) => ON_A_VOTE[code]).find((key) => key !== undefined)
      return said === undefined ? <ProblemPanel problem={problem} /> : <p>{t(said)}</p>
    }
  }
}
