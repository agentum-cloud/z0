// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { use, useState } from 'react'
import { type UseFormReturn, useWatch } from 'react-hook-form'
import { t } from '../i18n'
import { useCatalogue, manyOf } from '../logic/catalogue'
import { callbackFor, preset, tools } from '../logic/client-setup'
import { FactsContext, manyIn } from '../logic/facts'
import { words } from '../logic/fields'
import type { Held, Slot, Values } from '../logic/form'
import { Button } from './ui/button'
import { Input } from './ui/input'

const applicationTypes = ['public', 'server', 'native', 'assistant'] as const

function meaning(name: string, resource: string, records: string) {
  const subject = ['decision', 'decision_version'].includes(resource) ? t('review.rules') : ['flow', 'flow_version'].includes(resource) ? t('review.flows') : ''
  const what = subject || records
  switch (name) {
    case 'get': return t('assistant.read', { what })
    case 'list': return t('assistant.list', { what })
    case 'create': return t(subject === '' ? 'assistant.create' : 'assistant.draft', { what })
    case 'update':
    case 'patch': return t('assistant.change', { what })
    case 'delete': return t('assistant.delete', { what })
    case 'restore': return t('assistant.restore', { what })
    case 'erase': return t('assistant.erase', { what })
  }
  if (subject !== '' && name === 'activate') return t('assistant.activate', { what })
  if (['flow', 'flow_version'].includes(resource) && name === 'requirements') return t('review.title')
  return t('assistant.use', { action: words(name), what })
}

/** These controls edit the same draft as the regular fields below. */
export function AssistantSetup({ form, slots, creating, first }: {
  form: UseFormReturn<Record<string, Held>>
  slots: readonly Slot[]
  creating: boolean
  first: Values
}) {
  const [type, choose] = useState<typeof applicationTypes[number]>()
  const begun = type === 'assistant'
  const [more, showMore] = useState(false)
  const [search, find] = useState('')
  const catalogue = useCatalogue(begun || more)
  const facts = use(FactsContext)
  const values = useWatch({ control: form.control })
  const get = (key: string) => typeof values[key] === 'string' ? values[key] : ''
  const supported = facts.server?.scopes
  const available = (key: string) => slots.some(({ field, why, unseen }) => field.name === key && why === undefined && unseen !== true)
  if (!available('redirect_uris') || !available('allowed_scopes') || facts.server?.provider === undefined) return null
  const set = (key: string, value: string) => { form.setValue(key, value, { shouldDirty: true, shouldValidate: true }) }
  const scopes = get('allowed_scopes')
  const selected = new Set(scopes.split(/\s+/).filter(Boolean))
  const choices = new Map<string, string>()
  if (supported?.includes('offline_access') === true) choices.set('offline_access', t('assistant.offline'))
  if (catalogue !== undefined && catalogue !== 'failed') {
    for (const { scope, resource, name } of catalogue.operations.values()) {
      if (scope !== undefined && resource !== '' && supported?.includes(scope) === true) choices.set(scope, meaning(name, resource, manyIn(facts, resource, manyOf(catalogue, resource))))
    }
  }
  const filter = search.toLocaleLowerCase().trim()
  const matches = [...choices].filter(([scope, label]) => (scope + ' ' + label).toLocaleLowerCase().includes(filter))
  const addresses = get('redirect_uris')
  const custom = callbackFor(addresses, 'localhost')
  const pick = (next: NonNullable<typeof type>) => {
    const previous = type === undefined ? first : { ...first, token_endpoint_auth_method: type === 'server' ? 'client_secret_basic' : 'none' }
    const method = next === 'server' ? 'client_secret_basic' : 'none'
    // Never overwrite a choice from the ordinary form or a saved client.
    if (creating) {
      for (const [key, value] of Object.entries(preset)) {
        if (!available(key) || get(key) !== (previous[key] ?? '')) continue
        if (key === 'token_endpoint_auth_method') set(key, method)
        else if (next === 'assistant') set(key, value)
      }
    }
    choose(next)
  }
  const incompatible = Object.entries(preset).some(([key, expected]) => get(key) !== expected)
  const unsupported = [...selected].filter((scope) => supported !== undefined && !supported.includes(scope))
  const toggleScope = (scope: string) => {
    const next = new Set(selected)
    if (next.has(scope)) next.delete(scope)
    else next.add(scope)
    set('allowed_scopes', [...next].join(' '))
  }
  const original = (key: string) => typeof first[key] === 'string' ? first[key] : ''
  const review = ['name', ...Object.keys(preset), 'redirect_uris', 'post_logout_redirect_uris', 'allowed_scopes', 'id_token_alg', 'resource'].filter((key) =>
    slots.some(({ field, unseen }) => field.name === key && unseen !== true && !field.writeOnly))
  const claims = (supported ?? []).filter((scope) => ['openid', 'email', 'profile'].includes(scope))
  const signup = available('signup_mode') ? get('signup_mode') || t(creating ? 'client.default' : 'client.closed') : t('client.hidden')
  return (
    <section className="grid min-w-0 gap-3 rounded-xl border bg-card p-4 text-sm wrap-anywhere">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 className="font-semibold">{t('client.type')}</h2>
        <div className="flex flex-wrap gap-2">
          {applicationTypes.map((one) => (
            <Button type="button" key={one} variant={one === type ? 'default' : 'outline'} aria-pressed={one === type} onClick={() => { pick(one) }}>
              {t(one === 'assistant' ? 'assistant.begin' : 'client.' + one)}
            </Button>
          ))}
        </div>
      </div>
      <p>{t(type === undefined ? 'client.explain' : type === 'assistant' ? 'assistant.explain' : 'client.' + type + '-help')}</p>
      {type !== undefined && !begun && (type === 'server' ? !['client_secret_basic', 'client_secret_post'].includes(get('token_endpoint_auth_method')) : get('token_endpoint_auth_method') !== 'none') && <p role="alert">{t('client.conflict')}</p>}
      <h3 className="font-medium">{t('client.connection')}</h3>
      <p>{t(begun ? 'client.web' : 'client.callback')}</p>
      {begun && <>
        {incompatible && <p role="alert">{t('client.conflict')}</p>}
        <div className="flex flex-wrap gap-2">
          {tools.map(({ name, host }) => {
            const next = callbackFor(addresses, host)
            return <Button key={name} type="button" variant="outline" disabled={next === undefined || next.present || incompatible} onClick={() => {
              if (next !== undefined) set('redirect_uris', next.text)
            }}>{t(next?.present === true ? 'client.ready' : 'client.add', { name })}</Button>
          })}
        </div>
        {custom === undefined && <p role="alert">{t('client.invalid')}</p>}
        {custom?.other === true && <p role="alert">{t('client.other')}</p>}
      </>}
      <h3 className="font-medium">{t('assistant.scopes')}</h3>
      <p>{t('client.oidc', { scopes: claims.join(' ') })}</p>
      <div className="flex flex-wrap gap-2">
        {claims.map((scope) => <Button type="button" variant={selected.has(scope) ? 'secondary' : 'outline'} key={scope} aria-pressed={selected.has(scope)} onClick={() => { toggleScope(scope) }}>{scope}</Button>)}
      </div>
      {!begun && <Button type="button" className="w-fit" variant="outline" aria-expanded={more} onClick={() => { showMore(!more) }}>{t('client.choose')}</Button>}
      {(begun || more) && <fieldset className="min-w-0">
          <legend className="font-medium">{t('client.operations')}</legend>
          <p>{t('assistant.duration')}</p>
          {catalogue === 'failed' && <p role="alert">{t('assistant.failed')}</p>}
          <Input className="mt-2" type="search" autoComplete="off" value={search} onChange={(event) => { find(event.currentTarget.value) }} aria-label={t('client.filter')} placeholder={t('client.filter')} />
          {matches.length === 0 && catalogue !== undefined && catalogue !== 'failed' && <output>{t('client.empty')}</output>}
          <div className="mt-2 max-h-56 overflow-auto">
            {matches.map(([scope, label]) => (
              <label key={scope} className="flex min-h-9 items-center gap-2 wrap-anywhere">
                <input type="checkbox" className="size-6 shrink-0" checked={selected.has(scope)} onChange={() => { toggleScope(scope) }} />
                <span>{label} ({scope})</span>
              </label>
            ))}
          </div>
        </fieldset>}
      {unsupported.length > 0 && <p role="alert">{t('client.unsupported', { scopes: unsupported.join(' ') })}</p>}
      <p>{t('client.signup', { mode: signup })}</p>
      <details>
        <summary className="cursor-pointer font-medium">{t('client.review')}</summary>
        <dl className="mt-2 grid gap-2">
          {review.map((key) =>
            <div key={key}><dt className="text-muted-foreground">{words(key)}</dt><dd>
              {!creating && available(key) && get(key) !== (first[key] ?? '') && <><del><bdi>{original(key) || t('client.none')}</bdi></del> → </>}
              <bdi>{(available(key) ? get(key) : original(key)) || (key === 'signup_mode' ? signup : t('client.none'))}</bdi>
            </dd></div>)}
        </dl>
      </details>
    </section>
  )
}
