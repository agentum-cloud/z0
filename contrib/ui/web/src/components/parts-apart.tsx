// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What a rule cannot keep: the parts of a record, the lines of an order, are records of their own with a rule of their own. "Once approved, nobody changes it" is said
// of the order alone, so its page says of each kind of part whether the rule in force of it keeps it then, and leads to it.
import { Layers2 } from 'lucide-react'
import { use, useMemo } from 'react'
import { t } from '../i18n'
import { namingOthers, useCatalogue, useResource, useResources } from '../logic/catalogue'
import { FactsContext, allOf, choiceOfRule, oneOf, titleOf } from '../logic/facts'
import { member, spaced, words } from '../logic/fields'
import { useLoad } from '../logic/load'
import { partsOf } from '../logic/people'
import { readInForce } from '../logic/rule-read'
import { type Step, type Whole, staysOpen, useTemplates } from '../logic/templates'
import { joined, plain } from '../logic/words'
import { useComing } from './coming'
import { Link } from './link'
import { Alert, AlertDescription } from './ui/alert'

/** The states in which a whole is decided, for a sentence: "approved or void". */
export const decidedText = ({ states }: Whole): string => plain(joined(states.map((value) => [spaced(value).toLocaleLowerCase()]), 'or'))

/** What can still be done with a record that nobody may change any more, and what is written with it: "It is still possible to send (with “Sent on”)." */
export const openText = (steps: readonly Step[]): string | undefined => {
  const items = steps.map(({ name, takes = [] }) => [takes.length === 0 ? spaced(name) : t('choice.step-with', { step: spaced(name), fields: plain(joined(takes.map((field) => [`“${field.label ?? words(field.name)}”`]), 'and')) })])
  return items.length === 0 ? undefined : t('choice.still', { steps: plain(joined(items, 'or')) })
}

export function PartsApart({ resource }: { resource: string }) {
  const facts = use(FactsContext)
  const page = useResource(resource)
  const isDecided = page !== undefined && page !== 'failed' && page.ruled.steps.length > 0
  const catalogue = useCatalogue(isDecided)
  useComing(page === undefined || (isDecided && catalogue === undefined))
  const names = useMemo(() => {
    const others = catalogue === undefined || catalogue === 'failed' ? undefined : namingOthers(catalogue)
    return others === undefined ? [] : allOf(facts).flatMap((one) => (one.resource !== resource && others.has(one.resource) ? [one.resource] : []))
  }, [catalogue, facts, resource])
  return names.length === 0 ? null : <Parts names={names} resource={resource} />
}

function Parts({ names, resource }: { names: readonly string[]; resource: string }) {
  const pages = useResources(names)
  const rules = useLoad('/decisions#in-force', readInForce)
  useComing(pages === undefined || rules.state === 'loading')
  if (pages === undefined || rules.state === 'loading') return null
  return [...pages].filter(([, { ruled }]) => ruled.parts.includes(resource)).map(([name]) => (
    <Part key={name} resource={resource} name={name} known={rules.state === 'ready'} active={rules.state === 'ready' && rules.data.has(name)} version={rules.state === 'ready' ? rules.data.get(name) : undefined} />
  ))
}

function Part({ name, resource, known, active, version }: { name: string; resource: string; known: boolean; active: boolean; version: object | undefined }) {
  const facts = use(FactsContext)
  const view = useTemplates(name)
  useComing(view.state === 'loading')
  if (view.state !== 'ready') return null
  return view.data.parts.filter((one) => one.whole === resource && one.changes_after !== undefined).map((whole) => {
    const state = !known ? 'unsure' : active ? partsOf(whole, member(version ?? {}, 'table'), member(version ?? {}, 'template')) : 'closed'
    return (
      <Alert key={`${name} ${whole.edge}`} role="note">
        <Layers2 aria-hidden="true" />
        <AlertDescription className="text-foreground wrap-anywhere">
          <p>
            <bdi>{[t(`parts.${state}`, { parts: titleOf(facts, name), one: oneOf(facts, resource), state: decidedText(whole) }), ...(state === 'kept' ? [openText(staysOpen(view.data, whole.changes_after))] : [])].join(' ').trim()}</bdi>{' '}
            <Link to={choiceOfRule(name)} className="inline-block py-0.5 underline underline-offset-4 hover:text-primary">
              {t('parts.choose')}
            </Link>
          </p>
        </AlertDescription>
      </Alert>
    )
  })
}
