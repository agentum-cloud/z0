// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { use, useState } from 'react'
import { type UseFormReturn, useWatch } from 'react-hook-form'
import { t } from '../i18n'
import { useScopeDescriptions } from '../logic/scope-descriptions'
import { callbackFor, preset, tools } from '../logic/client-setup'
import { FactsContext } from '../logic/facts'
import { words } from '../logic/fields'
import type { Held, Slot, Values } from '../logic/form'
import { Button } from './ui/button'
import { Input } from './ui/input'

const applicationTypes = ['public', 'server', 'native', 'assistant'] as const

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
  const [requested, request] = useState(false)
  const facts = use(FactsContext)
  const values = useWatch({ control: form.control })
  const get = (key: string) => typeof values[key] === 'string' ? values[key] : ''
  const supported = facts.server?.scopes
  const available = (key: string) => slots.some(({ field, why, unseen }) => field.name === key && why === undefined && unseen !== true)
  const editable = available('redirect_uris') && available('allowed_scopes') && facts.server?.provider !== undefined
  const describe = useScopeDescriptions(editable && requested)
  if (!editable) return null
  const set = (key: string, value: string) => { form.setValue(key, value, { shouldDirty: true, shouldValidate: true }) }
  const scopes = get('allowed_scopes')
  const selected = new Set(scopes.split(/\s+/).filter(Boolean))
  const claims = (supported ?? []).filter((scope) => ['openid', 'email', 'profile'].includes(scope))
  const filter = search.toLocaleLowerCase().trim()
  const choices = [...new Set(supported)].filter((code) => !claims.includes(code))
  // Keep the refresh control within reach even for a large issuer.
  if (choices.includes('offline_access')) choices.unshift(...choices.splice(choices.indexOf('offline_access'), 1))
  const matches = choices.filter((code) => describe(code).toLocaleLowerCase().includes(filter))
  const reviewValue = (key: string, value: string) => key === 'allowed_scopes' ? value.split(/\s+/).filter(Boolean).map(describe).join(', ') : value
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
    if (next === 'assistant') request(true)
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
      {!begun && <Button type="button" className="w-fit" variant="outline" aria-expanded={more} onClick={() => {
        request(true)
        showMore(!more)
      }}>{t('client.choose')}</Button>}
      {(begun || more) && <fieldset className="min-w-0">
          <legend className="font-medium">{t('client.operations')}</legend>
          <p>{t('assistant.duration')}</p>
          <Input className="mt-2" type="search" autoComplete="off" value={search} onChange={(event) => { find(event.currentTarget.value) }} aria-label={t('client.filter')} placeholder={t('client.filter')} />
          {matches.length === 0 && <output>{t('client.empty')}</output>}
          <div className="mt-2 max-h-56 overflow-auto">
            {matches.map((scope) => (
              <label key={scope} className="flex min-h-9 items-center gap-2 wrap-anywhere">
                <input type="checkbox" className="size-6 shrink-0" checked={selected.has(scope)} onChange={() => { toggleScope(scope) }} />
                <span>{describe(scope)}</span>
              </label>
            ))}
          </div>
        </fieldset>}
      {unsupported.length > 0 && <p role="alert">{t('client.unsupported', { scopes: unsupported.join(' ') })}</p>}
      <p>{t('client.signup', { mode: signup })}</p>
      <details onToggle={(event) => { if (event.currentTarget.open) request(true) }}>
        <summary className="cursor-pointer font-medium">{t('client.review')}</summary>
        <dl className="mt-2 grid gap-2">
          {review.map((key) =>
            <div key={key}><dt className="text-muted-foreground">{words(key)}</dt><dd>
              {!creating && available(key) && get(key) !== (first[key] ?? '') && <><del><bdi>{reviewValue(key, original(key)) || t('client.none')}</bdi></del> → </>}
              <bdi>{reviewValue(key, available(key) ? get(key) : original(key)) || (key === 'signup_mode' ? signup : t('client.none'))}</bdi>
            </dd></div>)}
        </dl>
      </details>
    </section>
  )
}
