// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The ways to the page on which a rule is tried (views/trial.tsx): from the rule, one of its versions, the change of it, and a record.
import { FlaskConical } from 'lucide-react'
import { t } from '../i18n'
import { isTold, textOf } from '../logic/fields'
import { useLoad } from '../logic/load'
import { RULES, RULE_VERSIONS, pathsOf } from '../logic/rule-read'
import { type Doc, type Hypermedia, isWrite } from '../sdk'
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

/** The rule of the records of a list, none where this person may not read the version in force. The path is that of the rules, with that of the list behind a `#`. */
async function readRuleOf(hm: Hypermedia, address: string, signal: AbortSignal) {
  const [path = '', list = ''] = address.split('#')
  const resource = [...(await pathsOf(hm).get())].find(([, one]) => one === list)?.[0]
  const read = await hm.list(`${path}?${new URLSearchParams({ resource: resource ?? '', limit: '1' }).toString()}`, { pages: 1, signal })
  const [rule] = read.ok ? read.data.items : []
  if (!read.ok || rule === undefined || !mayTry(rule)) return read
  const version = await hm.get(`${RULE_VERSIONS}/${encodeURIComponent(textOf(rule, 'active_version_id'))}`, { signal })
  return version.ok && isTold(version.data, 'table') ? read : { ...read, data: { ...read.data, items: [] } }
}

/** The way from a record, for whoever may try the rule of it. */
export function TryOnRecord({ list, id }: { list: string; id: string }) {
  const loaded = useLoad(`${RULES}#${list}`, readRuleOf)
  const [rule] = loaded.state === 'ready' ? loaded.data.items : []
  return rule === undefined || textOf(rule, 'resource') === '' || !mayTry(rule) ? null : <TryIt to={trialOfRule(textOf(rule, 'id'), { record: id })} label={t('try.record-button')} />
}
