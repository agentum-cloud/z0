// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What has become of a record since the person saw it, for whoever has to decide what to do next.
import { useMemo } from 'react'
import { t } from '../i18n'
import { differences } from '../logic/actions'
import { versionOf } from '../logic/changes'
import { fieldLabel, hasMember } from '../logic/fields'
import { useRefLabels } from '../logic/refs'
import type { Trouble } from '../logic/run'
import type { Doc, FieldDoc } from '../sdk'
import { FieldValue } from './field-value'

interface DifferentProps {
  fields: readonly FieldDoc[]
  before: Doc
  now: Doc
}

/** Each field that has another value now, as it was and as it is. */
export function Different({ fields, before, now }: DifferentProps) {
  const labels = useRefLabels(fields, useMemo(() => [before, now], [before, now]))
  const changed = differences(fields, before, now)
  if (changed.length === 0) return <p>{t('trouble.different-none')}</p>
  return (
    <dl aria-label={t('trouble.different')} className="flex w-full flex-col divide-y rounded-md border text-foreground">
      {changed.map((field) => (
        <div key={field.name} className="flex min-w-0 flex-col gap-1 px-3 py-2">
          <dt className="font-medium">
            <bdi>{fieldLabel(field)}</bdi>
          </dt>
          {[before, now].map((doc, i) => (
            <dd key={i === 0 ? 'before' : 'now'} className="flex min-w-0 flex-wrap items-baseline gap-x-2">
              <span className="w-12 shrink-0 text-muted-foreground">{t(i === 0 ? 'trouble.was' : 'trouble.is')}</span>
              {hasMember(doc, field.name) ? <FieldValue field={field} doc={doc} labels={labels} /> : <span className="text-muted-foreground">{t('value.none')}</span>}
            </dd>
          ))}
        </div>
      ))}
    </dl>
  )
}

/** After an answer that was lost: the record as it is now, or that it is as it was, or not here, or could not be read (`now` undefined). */
export function AsItIsNow({ fields, before, now }: { fields: readonly FieldDoc[]; before: Doc; now: Trouble['now'] }) {
  if (now === undefined) return <p>{t('trouble.unknown-unread')}</p>
  if (now === 'gone') return <p>{t('trouble.gone')}</p>
  if (differences(fields, before, now).length === 0) return <p>{t(versionOf(now) === versionOf(before) ? 'trouble.unknown-same' : 'trouble.unknown-unseen')}</p>
  return <Different fields={fields} before={before} now={now} />
}
