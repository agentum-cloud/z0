// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { Lock } from 'lucide-react'
import { type ReactNode, use, useEffect, useState } from 'react'
import { t } from '../i18n'
import { NO_ROW, keptToSay, rowText } from '../logic/actions'
import { MeContext } from '../logic/actors'
import { useHypermedia } from '../logic/client'
import { listIn, onesOf } from '../logic/names'
import { RULES, pathOfRule } from '../logic/rule-read'
import { type Doc, type Problem, link } from '../sdk'
import { Link } from './link'
import { ProblemPanel } from './problem'
import { RelatedLinks } from './related-links'
import { rowId } from './sentence'
import { Alert, AlertDescription, AlertTitle } from './ui/alert'

/** The way to a rule, and in it to the row that refused, for whoever may read the rules; nothing for anybody else, and while that is not known. */
export function ToRule({ of, row, className = 'inline-block py-0.5 underline underline-offset-4 hover:text-primary', children }: { of: { readonly name: string } | { readonly resource: string }; row: string; className?: string; children: ReactNode }) {
  const hm = useHypermedia()
  const [by, value] = 'name' in of ? (['name', of.name] as const) : (['resource', of.resource] as const)
  const [found, setFound] = useState<{ readonly value: string; readonly path: string | undefined }>()
  useEffect(() => {
    const control = new AbortController()
    pathOfRule(hm, by === 'name' ? { name: value } : { resource: value }, control.signal).then(
      (path) => {
        if (!control.signal.aborted) setFound({ value, path })
      },
      () => undefined, // the refusal is said all the same
    )
    return () => {
      control.abort()
    }
  }, [hm, by, value])
  if (found?.value !== value || found.path === undefined) return null
  return (
    <Link to={row === NO_ROW || row === '' ? found.path : `${found.path}#${encodeURIComponent(rowId(row))}`} className={className}>
      {children}
    </Link>
  )
}

/** Why a vote was refused, by the code of the fault: another tab, or somebody else, was first. */
const ON_A_VOTE: Readonly<Record<string, string>> = { one_vote: 'trouble.one-vote', request_closed: 'trouble.request-closed' }
/** The same of an act on a run. The codes are of the engine: an application may answer one of them for something of its own, in its own words. */
const ON_A_RUN: Readonly<Record<string, string>> = {
  in_flight: 'run.fault-in-flight',
  not_unknown: 'run.fault-known',
  bad_claim: 'run.fault-unread',
  outcome_unknown: 'run.fault-unknown',
  nothing_to_undo: 'run.undo-nothing',
}

function useRecordWord(doc: Doc | undefined) {
  const hm = useHypermedia()
  const href = doc === undefined ? '' : link(doc, 'collection') ?? link(doc, 'self') ?? ''
  return onesOf(hm).get(listIn(href)) ?? t('form.one')
}

/** A step that no row allows. One plain word is a verb of the sentence, and any other label is quoted as its button has it. */
const byDefault = (action: string, record: string) => (/^\p{L}\p{Ll}*$/u.test(action) ? t('kept.default', { action: action.toLowerCase(), record }) : t('kept.default-step', { action, record }))

/** Why the service refused a write, in words for the person who asked; a refusal this page has no words for is said in the service's own (the text of a Hook is one). */
export function Refused({ problem, doc, action, asked = true }: { problem: Problem; /** The label of the step that was refused. */ action?: string | undefined; doc?: Doc | undefined; /** The approval of others can be asked for on the record. */ asked?: boolean }) {
  const record = useRecordWord(doc)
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
      const { row = '', row_title: title, decision = '', scope, approvable } = problem
      return (
        <>
          {row !== NO_ROW && <p>{t('trouble.forbidden')}</p>}
          {/* the key of a deny row is named for what the person has to do ("needs-two-approvals", docs/policy.md), so it is said in words */}
          {row !== '' && <p>{row === NO_ROW ? `${action === undefined ? t('trouble.rule-default') : byDefault(action, record)} ${t('kept.ask')}` : t('trouble.rule', { rule: rowText(row, title) })}</p>}
          {approvable === true && <p>{t(asked ? 'trouble.approvable' : 'trouble.approvable-edit')}</p>}
          {row !== '' && decision !== '' && (
            <p>
              <ToRule of={{ name: decision }} row={row}>
                {t('trouble.rule-look')}
              </ToRule>
            </p>
          )}
          {scope !== undefined && <p>{t('trouble.scope', { scope })}</p>}
        </>
      )
    }
    default: {
      const byFault = doc !== undefined && link(doc, 'self')?.includes('/flow_runs/') === true ? ON_A_RUN : ON_A_VOTE
      const said = problem.errors?.map(({ code }) => (Object.hasOwn(byFault, code) ? byFault[code] : undefined)).find((key) => key !== undefined)
      return said === undefined ? <ProblemPanel problem={problem} /> : <p>{t(said)}</p>
    }
  }
}

/** The steps of a record that the rules refuse this person now, each with the line that says so, for whoever looks for a button that is not there. */
export function KeptSteps({ doc }: { doc: Doc }) {
  const mayRead = use(MeContext).lists.has(RULES) // (whoever may not is not made to ask for it)
  const record = useRecordWord(doc)
  const kept = keptToSay(doc)
  const unallowed = kept.filter(({ row }) => row === undefined).length
  if (kept.length === 0) return null
  return (
    <Alert role="note">
      <Lock aria-hidden="true" />
      <AlertTitle>{t('kept.title')}</AlertTitle>
      <AlertDescription className="wrap-anywhere">
        <ul className="flex flex-col gap-1">
          {kept.map(({ label, decision, row, rule }) => (
            <li key={label}>
              <bdi>{rule === undefined ? byDefault(label, record) : t('kept.row', { action: label, rule })}</bdi>
              {row === undefined && unallowed === 1 && ` ${t('kept.ask')}`}
              {mayRead && (
                <>
                  {' '}
                  <ToRule of={{ name: decision }} row={row ?? NO_ROW}>
                    {t('trouble.rule-look')}
                  </ToRule>
                </>
              )}
            </li>
          ))}
        </ul>
        {unallowed > 1 && <p>{t('kept.ask')}</p>}
      </AlertDescription>
    </Alert>
  )
}
