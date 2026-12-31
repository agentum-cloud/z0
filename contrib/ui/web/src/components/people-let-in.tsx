// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What a version of a rule does not say of itself, and whoever puts it in force has to know: it lets in the people of a list, so whoever may write that list lets
// people in; and other rules let in the people of the very list it is the rule of. Both are read from the rules in force now, as the page is opened.
import { CircleAlert, UsersRound } from 'lucide-react'
import { use, useMemo } from 'react'
import { t } from '../i18n'
import { manyOf, useCatalogue, useResources } from '../logic/catalogue'
import { FactsContext } from '../logic/facts'
import { member } from '../logic/fields'
import { useLoad } from '../logic/load'
import { type Writers, listsOf, writersOf } from '../logic/people'
import { readInForce } from '../logic/rule-read'
import { joined, plain } from '../logic/words'
import { useComing } from './coming'
import { Alert, AlertDescription } from './ui/alert'
import { Skeleton } from './ui/skeleton'

const NONE: readonly string[] = []

export function PeopleLetIn({ table, resource }: { table: unknown; resource: string }) {
  const facts = use(FactsContext)
  const loaded = useLoad('/decisions#in-force', readInForce)
  const inForce = loaded.state === 'ready' ? loaded.data : undefined
  const lists = useMemo(() => listsOf(table), [table])
  /** The other resources whose rule lets in the people of this one. */
  const leaning = useMemo(() => (inForce === undefined ? NONE : [...inForce].filter(([other, its]) => other !== resource && listsOf(member(its ?? {}, 'table')).includes(resource)).map(([other]) => other)), [inForce, resource])
  const names = useMemo(() => [...new Set([...lists, ...(leaning.length === 0 ? [] : [resource])])], [lists, leaning, resource])
  const pages = useResources(names)
  const catalogue = useCatalogue(names.length > 0)
  useComing(loaded.state === 'loading' || pages === undefined || (names.length > 0 && catalogue === undefined))
  if (lists.length > 0 && (loaded.state === 'loading' || pages === undefined)) return <Skeleton className="h-16 w-full rounded-xl" />

  const called = (name: string): string => facts.called.get(name)?.label ?? manyOf(catalogue, name)
  const writersIn = (name: string): Writers => {
    const page = pages?.get(name)
    if (page === undefined || inForce === undefined) return 'unsure'
    // (a rule that lets in the people of its own list is itself what says who may write it)
    return name === resource ? writersOf(page.ruled, table) : inForce.has(name) ? writersOf(page.ruled, member(inForce.get(name) ?? {}, 'table')) : 'closed'
  }
  const page = pages?.get(resource)
  const leans = leaning.length === 0 || page === undefined ? 'owners' : writersOf(page.ruled, table)
  const said = [
    ...lists.map((name) => ({ key: name, writers: writersIn(name), text: t(`people.${writersIn(name)}`, { list: called(name) }) })),
    ...(leans === 'others' || leans === 'unsure' ? [{ key: '', writers: leans, text: t(`people.counted-${leans}`, { rules: plain(joined(leaning.map((name) => [`“${called(name)}”`]), 'and')) }) }] : []),
  ]
  return said.map(({ key, writers, text }) => (
    <Alert key={key} role="note">
      {writers === 'others' || writers === 'unsure' ? <CircleAlert aria-hidden="true" className="text-warning" /> : <UsersRound aria-hidden="true" />}
      <AlertDescription className="text-foreground wrap-anywhere">
        <bdi>{text}</bdi>
      </AlertDescription>
    </Alert>
  ))
}
