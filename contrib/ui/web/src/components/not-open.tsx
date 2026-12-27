// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// A list that nobody may use yet, for it has no rule in force. Whoever may write one is led to the page that chooses it; anybody else is told whom to wait for.
import { Lock } from 'lucide-react'
import { use } from 'react'
import { t } from '../i18n'
import { FactsContext, choiceOfRule, closedAt } from '../logic/facts'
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

/** Whether a refusal says that there is no rule: that of a rule names the rule, and the line of it. */
export const isNotOpen = ({ status, code, decision }: Problem): boolean => status === 403 && code === 'forbidden' && decision === undefined

export function NotOpen({ list: { path, title }, level = 1 }: { list: ListOf; level?: 1 | 2 }) {
  const facts = use(FactsContext)
  const mine = closedAt(facts, path)
  return (
    <Notice
      icon={Lock}
      title={t('closed.title', { title: clip(title, 80) })}
      level={level}
      action={
        mine === undefined ? undefined : (
          <Button asChild>
            <Link to={choiceOfRule(mine.resource)}>{t('closed.choose')}</Link>
          </Button>
        )
      }
    >
      {mine === undefined ? t('closed.others', { app: facts.name }) : t('closed.owner')}
    </Notice>
  )
}
