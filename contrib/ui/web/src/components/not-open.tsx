// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// A list that nobody may use, for it has no rule in force, or one that the app cannot judge by any more, as after a release that took a field away. Whoever may write one is led to the page that chooses it; anybody else is told whom to wait for.
import { Lock } from 'lucide-react'
import { use } from 'react'
import { t } from '../i18n'
import { MeContext } from '../logic/actors'
import { FactsContext, choiceOfRule } from '../logic/facts'
import { clip } from '../logic/fields'
import type { Problem } from '../sdk'
import { Link } from './link'
import { Notice } from './notice'
import { Button } from './ui/button'

/** A list, and what the menu calls it. */
export interface ListOf {
  readonly path: string
  readonly title: string
}

/** Whether a refusal says that there is no rule, for that of a rule names the rule, and the line of it; or whether it leaves out somebody who may write another. */
export function useNotOpen({ status, code, decision }: Problem, list: ListOf | undefined): boolean {
  const { shut } = use(FactsContext)
  return status === 403 && code === 'forbidden' && (decision === undefined || shut.some(({ path }) => path === list?.path))
}

/** `byRule` says that a rule refused, and not the want of one. */
export function NotOpen({ list: { path, title }, byRule, level = 1 }: { list: ListOf; byRule: boolean; level?: 1 | 2 }) {
  const facts = use(FactsContext)
  const { lists } = use(MeContext)
  const isHere = (one: { readonly path: string }) => one.path === path
  /** It has a rule in force. Where no rule refused all the same, the app cannot judge by it. Only whoever may write rules is told that there is one. */
  const shut = facts.shut.find(isHere)
  const mine = shut ?? facts.closed.find(isHere)
  const [name, what] = shut === undefined ? ['closed.title', 'closed.owner'] as const : byRule ? ['closed.left-out', 'closed.left-out-what'] as const : ['closed.broken', 'closed.broken-what'] as const
  return (
    <Notice
      icon={Lock}
      title={t(name, { title: clip(title, 80) })}
      level={level}
      action={
        mine === undefined ? undefined : (
          <div className="flex flex-wrap gap-2">
            <Button asChild>
              <Link to={choiceOfRule(mine.resource)}>{t('closed.choose')}</Link>
            </Button>
            {lists.has('/decisions') && <Button asChild variant="outline"><Link to="/decisions">{t('review.rules')}</Link></Button>}
            {lists.has('/flows') && <Button asChild variant="outline"><Link to="/flows">{t('review.flows')}</Link></Button>}
          </div>
        )
      }
    >
      {mine === undefined ? t('closed.others', { app: facts.name }) : t(what)}
    </Notice>
  )
}
