// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What a rule cannot keep: the parts of a record, the lines of an order, are records of their own with a rule of their own. "Once approved, nobody changes it" is said
// of the order alone, so its page says of each kind of part whether the rule in force of it keeps it then, and leads to it.
import { Layers2 } from 'lucide-react'
import { use, useMemo } from 'react'
import { t } from '../i18n'
import { namingOthers, useCatalogue, useResources } from '../logic/catalogue'
import { FactsContext, allOf, choiceOfRule } from '../logic/facts'
import { spaced } from '../logic/fields'
import { useLoad } from '../logic/load'
import { partsOf } from '../logic/people'
import { readInForce } from '../logic/rule-read'
import { type Ruled, type Whole, asksParts } from '../logic/templates'
import { joined, plain } from '../logic/words'
import { Link } from './link'
import { Alert, AlertDescription } from './ui/alert'

/** The states in which a whole is decided, for a sentence: "approved or void". */
export const decidedText = ({ decided }: Whole): string => plain(joined([...new Set(decided.flatMap(({ values }) => values))].map((value) => [spaced(value).toLocaleLowerCase()]), 'or'))

export function PartsApart({ resource, ruled }: { resource: string; ruled: Ruled | undefined }) {
  const facts = use(FactsContext)
  const isDecided = ruled?.steps.some(({ to, back }) => to !== undefined && !back) === true
  const catalogue = useCatalogue(isDecided)
  const names = useMemo(() => {
    const others = catalogue === undefined || catalogue === 'failed' ? undefined : namingOthers(catalogue)
    return others === undefined ? [] : allOf(facts).flatMap((one) => (one.resource !== resource && others.has(one.resource) ? [one.resource] : []))
  }, [catalogue, facts, resource])
  return names.length === 0 ? null : <Parts names={names} resource={resource} />
}

function Parts({ names, resource }: { names: readonly string[]; resource: string }) {
  const facts = use(FactsContext)
  const pages = useResources(names)
  const rules = useLoad('/decisions#in-force', readInForce)
  if (pages === undefined || rules.state === 'loading') return null
  const parts = [...pages].flatMap(([name, { ruled }]) => ruled.wholes.filter((whole) => whole.resource === resource && asksParts(ruled, whole)).map((whole) => ({ name, ruled, whole })))
  return parts.map(({ name, ruled, whole }) => {
    const state = rules.state === 'failed' ? 'unsure' : rules.data.has(name) ? partsOf(ruled, whole, rules.data.get(name)) : 'closed'
    return (
      <Alert key={`${name} ${whole.edge}`} role="note">
        <Layers2 aria-hidden="true" />
        <AlertDescription className="text-foreground wrap-anywhere">
          <p>
            <bdi>{t(`parts.${state}`, { parts: allOf(facts).find((one) => one.resource === name)?.label ?? spaced(name), one: spaced(resource), state: decidedText(whole) })}</bdi>{' '}
            <Link to={choiceOfRule(name)} className="inline-block py-0.5 underline underline-offset-4 hover:text-primary">
              {t('parts.choose')}
            </Link>
          </p>
        </AlertDescription>
      </Alert>
    )
  })
}
