// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Who did what to a record, and when: for whoever may read the trail. Anybody else's page asks for nothing and says nothing of it.
import { use, useMemo, useState } from 'react'
import { t } from '../i18n'
import { MeContext, makersOf } from '../logic/actors'
import { versionOf } from '../logic/changes'
import { clip, textOf } from '../logic/fields'
import { useLoad } from '../logic/load'
import { TRAIL } from '../logic/rule-read'
import { type TrailRead, didOf, readTrail, stepsOf } from '../logic/trail'
import type { Doc, FieldDoc } from '../sdk'
import { Actors, Maker } from './actor'
import { Link } from './link'
import { Card, CardContent, CardHeader, CardTitle } from './ui/card'
import { timeText } from './waits'

interface TrailProps {
  /** The path of the page of the record. */
  path: string
  doc: Doc
  fields: readonly FieldDoc[]
}

const madeAt = (entry: Doc): string => textOf(entry, 'created_at')
const When = ({ at }: { at: string }) => <time dateTime={at}>{timeText(at)}</time>

export function Trail(props: TrailProps) {
  return use(MeContext).lists.has(TRAIL) ? <Entries {...props} /> : null
}

function Entries({ path, doc, fields }: TrailProps) {
  const loaded = useLoad(`${path}#${String(versionOf(doc))}`, readTrail)
  /** What was read before stays while the entry of what was just done is on its way. */
  const [known, setKnown] = useState<TrailRead>()
  if (loaded.state === 'ready' && loaded.data !== known) setKnown(loaded.data)
  const entries = known?.entries
  const ids = useMemo(() => makersOf(entries ?? []), [entries])
  if (entries === undefined || entries.length === 0) return null
  return (
    <Actors ids={ids}>
      <Card>
        <CardHeader>
          <CardTitle>
            <h2>{t('trail.title')}</h2>
          </CardTitle>
        </CardHeader>
        <CardContent className="flex flex-col gap-4 text-sm">
          <ol aria-label={t('trail.title')} className="flex flex-col divide-y">
            {entries.map((entry) => (
              <li key={textOf(entry, 'id')} className="flex min-w-0 flex-col gap-1 py-3 first:pt-0 last:pb-0">
                <p className="wrap-anywhere">
                  <bdi className="font-medium">{didOf(entry)}</bdi>
                  <span className="text-muted-foreground">
                    {' · '}
                    <Maker of={entry} start />
                    {textOf(entry, 'created_by') !== '' && textOf(entry, 'handler') !== '' && <>, {t('trail.application')}</>}
                    {', '}
                    <When at={madeAt(entry)} />
                  </span>
                </p>
                {stepsOf(entry, fields, doc).map(({ label, from, to }) => (
                  <p key={label} className="wrap-anywhere text-muted-foreground">
                    <bdi>{from === undefined || to === undefined ? label : t('trail.step', { field: label, from: clip(from, 80), to: clip(to, 80) })}</bdi>
                  </p>
                ))}
              </li>
            ))}
          </ol>
          {known?.rest !== undefined && (
            <Link to={known.rest} className="self-start py-0.5 underline underline-offset-4 hover:text-primary">
              {t('trail.rest')}
            </Link>
          )}
        </CardContent>
      </Card>
    </Actors>
  )
}
