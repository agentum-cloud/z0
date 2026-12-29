// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { use, useState } from 'react'
import { type UseFormReturn, useWatch } from 'react-hook-form'
import { t } from '../i18n'
import { useCatalogue, manyOf } from '../logic/catalogue'
import { FactsContext, manyIn } from '../logic/facts'
import { words } from '../logic/fields'
import type { Held, Slot } from '../logic/form'
import { Button } from './ui/button'

const assistant = {
  redirect_uris: '["http://localhost/callback","http://127.0.0.1/callback"]',
  token_endpoint_auth_method: 'none',
  signup_mode: 'closed',
  pkce_required: 'true',
  trusted: 'false',
  kind_ceiling: 'agent',
  allowed_scopes: '',
}

function meaning(name: string, resource: string, records: string) {
  const subject = ['decision', 'decision_version'].includes(resource) ? t('review.rules') : ['flow', 'flow_version'].includes(resource) ? t('review.flows') : ''
  const what = subject || records
  switch (name) {
    case 'get':
    case 'list': return t('assistant.read', { what })
    case 'create': return t(subject === '' ? 'assistant.create' : 'assistant.draft', { what })
    case 'update':
    case 'patch': return t('assistant.change', { what })
    case 'delete': return t('assistant.delete', { what })
    case 'restore': return t('assistant.restore', { what })
    case 'erase': return t('assistant.erase', { what })
    case 'activate': return t('assistant.activate', { what })
    case 'requirements': return t('review.title')
    default: return t('assistant.use', { action: words(name), what })
  }
}

/** A starting point in the ordinary client form. The advanced fields and these choices share one value. */
export function AssistantSetup({ form, slots }: { form: UseFormReturn<Record<string, Held>>; slots: readonly Slot[] }) {
  const [begun, begin] = useState(false)
  const catalogue = useCatalogue(begun)
  const facts = use(FactsContext)
  const value = useWatch({ control: form.control, name: 'allowed_scopes' })
  if (!Object.keys(assistant).every((key) => slots.some(({ field }) => field.name === key))) return null
  const selected = new Set(typeof value === 'string' ? value.split(/\s+/).filter(Boolean) : [])
  const choices = new Map([['offline_access', t('assistant.offline')]])
  if (catalogue !== undefined && catalogue !== 'failed') {
    for (const { scope, resource, name } of catalogue.operations.values()) {
      if (scope !== undefined && resource !== '') choices.set(scope, meaning(name, resource, manyIn(facts, resource, manyOf(catalogue, resource))))
    }
  }
  return (
    <div className="flex flex-col items-start gap-2">
      <Button type="button" variant="outline" onClick={() => {
        if (begun) return
        for (const [key, text] of Object.entries(assistant)) form.setValue(key, text, { shouldDirty: true })
        begin(true)
      }}>{t('assistant.begin')}</Button>
      {begun && (
        <fieldset className="min-w-0 text-sm">
          <legend className="font-medium">{t('assistant.scopes')}</legend>
          <p>{t('assistant.explain')}</p>
          <p>{t('assistant.duration')}</p>
          {catalogue === 'failed' && <p role="alert">{t('assistant.failed')}</p>}
          <div className="mt-2 max-h-64 overflow-auto">
            {[...choices].map(([scope, label]) => (
              <label key={scope} className="flex min-h-9 items-center gap-2 wrap-anywhere">
                <input type="checkbox" className="size-6 shrink-0" checked={selected.has(scope)} onChange={(e) => {
                  if (e.target.checked) selected.add(scope)
                  else selected.delete(scope)
                  form.setValue('allowed_scopes', [...selected].join(' '), { shouldDirty: true, shouldValidate: true })
                }} />
                <span>{label} ({scope})</span>
              </label>
            ))}
          </div>
        </fieldset>
      )}
    </div>
  )
}
