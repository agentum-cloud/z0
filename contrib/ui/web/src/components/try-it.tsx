// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The ways to the page on which a rule is tried (views/trial.tsx): from the rule, one of its versions, the change of it, and a record.
import { FlaskConical } from 'lucide-react'
import { use } from 'react'
import { t } from '../i18n'
import { MeContext } from '../logic/actors'
import { FactsContext, resourceAt } from '../logic/facts'
import { RULES } from '../logic/rule-read'
import { type Doc, isWrite } from '../sdk'
import { Link } from './link'
import { Button } from './ui/button'

/** The page on which a rule is tried. `from` is the version that is tried, `draft` the change of it that is kept in this tab, and with neither it is the rule in force; `record`: on this one. */
export const trialOfRule = (rule: string, of: { readonly from?: string; readonly draft?: '1'; readonly record?: string } = {}): string => {
  const query = new URLSearchParams(of).toString()
  return `${RULES}/${rule}/try${query === '' ? '' : `?${query}`}`
}

/** Whether this person may try a rule: the service offers it to them. */
export const mayTry = (rule: Doc): boolean => {
  const control = rule._controls?.['evaluate']
  return control !== undefined && isWrite(control)
}

export const TryIt = ({ to, onLeave, label = t('try.button') }: { to: string; /** Before this page goes. */ onLeave?: () => void; label?: string }) => (
  <Button asChild variant="outline">
    <Link
      to={to}
      onClick={({ metaKey, ctrlKey, shiftKey, altKey }) => {
        if (!metaKey && !ctrlKey && !shiftKey && !altKey) onLeave?.()
      }}
    >
      <FlaskConical aria-hidden="true" />
      {label}
    </Link>
  </Button>
)

/** The page on which the rule of a resource is tried on one of its records: which rule that is, and whether there is one to try, is found there. */
const trialOnRecord = (resource: string, record: string): string => `${RULES}/try?${new URLSearchParams({ resource, record }).toString()}`

/** The way from a record of the list at `list`, for whoever has the list of the rules. It asks the service nothing. */
export function TryOnRecord({ list, id }: { list: string; id: string }) {
  const facts = use(FactsContext)
  const { lists } = use(MeContext)
  const resource = resourceAt(facts, list)
  return resource === undefined || !lists.has(RULES) ? null : <TryIt to={trialOnRecord(resource, id)} label={t('try.record-button')} />
}
