// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// "What it counts", on the page on which a rule is changed: each number that the rule works out before it looks at its lines, with what reads it. One is changed
// in its box (count-box.tsx), or its numbers by a press where it has none; one that nothing reads is taken away.
import { Pencil, Trash2 } from 'lucide-react'
import { useMemo } from 'react'
import { Actors } from '../components/actor'
import { Draw } from '../components/drawn'
import { Button } from '../components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '../components/ui/card'
import { Skeleton } from '../components/ui/skeleton'
import { listText, t } from '../i18n'
import type { Counting } from '../logic/count'
import { drawnInput, listedIn, readersOf, takeInput } from '../logic/count'
import { spaced } from '../logic/fields'
import { idsIn } from '../logic/rule'
import { useCountables } from './count-box'
import { Small } from './rule-parts'

interface CountsProps {
  resource: string
  table: unknown
  /** What a line is called, by its key. */
  nameOf: (key: string) => string
  onTable: (table: unknown) => void
  onOpen: (counting: Counting) => void
}

/** Nothing at all of a rule that counts nothing. */
export const WhatItCounts = (props: CountsProps) => (listedIn(props.table).length === 0 ? null : <Counts {...props} />)
const NONE: readonly string[] = []

function Counts({ resource, table, nameOf, onTable, onOpen }: CountsProps) {
  const all = useCountables(resource, table, NONE)
  const listed = useMemo(() => (all === undefined ? undefined : listedIn(table).map((name) => ({ name, ...drawnInput(all.place, name, all.lists), ...readersOf(table, name) }))), [all, table])
  const ids = useMemo(() => idsIn(...(listed ?? []).map(({ drawn }) => drawn)), [listed])
  return (
    <Actors ids={ids}>
      <Card className="min-w-0">
        <section data-counts tabIndex={-1} aria-label={t('count.part')} className="outline-none">
          <CardHeader>
            <CardTitle><h2>{t('count.part')}</h2></CardTitle>
          </CardHeader>
          <CardContent className="flex min-w-0 flex-col gap-3 pt-3 text-sm">
            <Small>{t('count.part-about')}</Small>
            {listed === undefined ? <Skeleton className="h-16 w-full" /> : (
              <ul aria-label={t('count.part')} className="flex flex-col divide-y rounded-lg border">
                {listed.map(({ name, drawn, opened, lines, inputs }) => {
                  const said = spaced(name)
                  const readers = [...lines.map(nameOf), ...inputs.map(spaced)]
                  const isRead = readers.length > 0
                  return (
                    <li key={name} className="flex min-w-0 flex-wrap items-start justify-between gap-2 px-3 py-2">
                      <div className="flex min-w-40 flex-1 flex-col gap-1 wrap-anywhere">
                        <span className="font-medium"><bdi>{said}</bdi></span>
                        <div><Draw of={drawn} /></div>
                        <Small id={`count-${name}`}>{isRead ? `${t('count.read-by', { names: listText(readers.map((one) => `“${one}”`)) })} ${t('count.keeps')}` : t('count.read-by-none')}</Small>
                        {opened === undefined && <Small>{t('count.no-box')}</Small>}
                      </div>
                      <div className="flex gap-1">
                        {opened !== undefined && (
                          <Button type="button" variant="ghost" size="sm" aria-label={`${t('line.change')}: ${said}`} onClick={() => { onOpen(opened) }}>
                            <Pencil aria-hidden="true" />
                            {t('line.change')}
                          </Button>
                        )}
                        <Button type="button" variant="ghost" size="icon" className="size-8 aria-disabled:cursor-default aria-disabled:opacity-50" aria-label={`${t('count.take')}: ${said}`} aria-disabled={isRead} aria-describedby={`count-${name}`} onClick={(event) => { if (!isRead && event.detail < 2) onTable(takeInput(table, name)) }}>
                          <Trash2 aria-hidden="true" />
                        </Button>
                      </div>
                    </li>
                  )
                })}
              </ul>
            )}
          </CardContent>
        </section>
      </Card>
    </Actors>
  )
}
