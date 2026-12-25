// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What a person has typed and no form takes any more: somebody else has changed the record, or what may be done with it. It stays in sight, to be copied.
import { TriangleAlert } from 'lucide-react'
import { t } from '../i18n'
import { fieldLabel, fieldOf } from '../logic/fields'
import { type Values, slotOf } from '../logic/form'
import { UUID } from '../logic/refs'
import type { FieldDoc } from '../sdk'
import { CopyButton } from './copy-button'
import { Shown } from './form-field'
import { Alert, AlertDescription, AlertTitle } from './ui/alert'

/** The kinds of field that hold a text a person has typed; the others hold a choice. */
const TYPED: ReadonlySet<string> = new Set(['text', 'long', 'json', 'int', 'decimal'])

/** Nothing when there is nothing. `fields` give the labels and the types, as far as the documents still have them. */
export function LostText({ fields, lost }: { fields: readonly FieldDoc[]; lost: Values }) {
  const all = Object.entries(lost)
  if (all.length === 0) return null
  return (
    <Alert role="note">
      <TriangleAlert aria-hidden="true" />
      <AlertTitle className="line-clamp-none">{t('form.lost')}</AlertTitle>
      <AlertDescription className="text-foreground">
        <dl className="mt-1 flex w-full min-w-0 flex-col gap-3">
          {all.map(([name, held]) => {
            const known = fields.some((field) => field.name === name)
            const slot = slotOf(fieldOf(fields, name))
            const id = !known && typeof held === 'string' && UUID.test(held) // a record that was chosen, with nothing left to say its name
            return (
              <div key={name} className="min-w-0">
                <dt className="text-muted-foreground">
                  <bdi>{fieldLabel(slot.field)}</bdi>
                </dt>
                <dd className="flex min-w-0 items-start justify-between gap-2">
                  <bdi className="max-h-40 min-w-0 overflow-y-auto wrap-anywhere whitespace-pre-wrap">{slot.field.writeOnly === true ? t('form.hidden') : id ? t('ref.unavailable') : <Shown slot={slot} held={held} />}</bdi>
                  {TYPED.has(slot.kind) && typeof held === 'string' && held !== '' && !id && <CopyButton text={held} size="sm" />}
                </dd>
              </div>
            )
          })}
        </dl>
      </AlertDescription>
    </Alert>
  )
}
