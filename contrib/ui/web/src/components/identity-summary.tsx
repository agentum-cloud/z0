// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { use } from 'react'
import { t } from '../i18n'
import { useScopeDescriptions } from '../logic/scope-descriptions'
import { MeContext } from '../logic/actors'
import { FactsContext } from '../logic/facts'
import { isTold, member, textOf } from '../logic/fields'
import type { Doc } from '../sdk'
import { WebKey } from './web-key'
import { CopyButton } from './copy-button'

export function IdentitySummary({ doc, path }: { doc: Doc; path: string }) {
  const { server } = use(FactsContext)
  const scopes = textOf(doc, 'allowed_scopes')
  const describe = useScopeDescriptions(path.startsWith('/oauth_clients/') && scopes !== '')
  const { id: actor } = use(MeContext)
  if (server?.webKeys === true && path.startsWith('/api_keys/') && textOf(doc, 'status') === 'pending' && textOf(doc, 'actor_id') === actor) {
    return <WebKey resource={server.resource} pending={doc} />
  }
  if (server?.provider === undefined) return null
  if (path.startsWith('/users/') && actor !== '' && textOf(doc, 'id') !== '') {
    return <aside className="rounded-xl border p-4 text-sm">
      <h2 className="font-semibold">{t(actor === textOf(doc, 'id') ? 'client.self' : 'client.admin')}</h2>
      <p>{t('client.access')}</p>
    </aside>
  }
  if (path.startsWith('/sessions/')) {
    return <p className="text-sm text-muted-foreground">{t(textOf(doc, 'kind') === 'login' ? 'client.session' : 'client.browser')}</p>
  }
  if (!path.startsWith('/oauth_clients/')) return null
  const id = textOf(doc, 'client_id')
  const mode = textOf(doc, 'signup_mode')
  const issuer = server.provider
  const method = textOf(doc, 'token_endpoint_auth_method')
  const callbacks = member(doc, 'redirect_uris')
  const values = [
    { label: t('client.id'), value: id },
    { label: t('client.issuer'), value: issuer },
    { label: t('client.discovery'), value: issuer + '/.well-known/openid-configuration' },
    { label: t('client.resource'), value: textOf(doc, 'resource') || server.resource },
    { label: t('client.auth'), value: method },
    { label: t('client.permissions'), value: scopes, hints: scopes.split(/\s+/).filter((code) => describe(code) !== code).map(describe) },
    ...(Array.isArray(callbacks) ? callbacks.filter((uri): uri is string => typeof uri === 'string').map((uri) => ({ label: t('client.return'), value: uri })) : []),
    ...(server.mounted && server.issuers.includes(issuer) ? [{ label: t('mcp.address'), value: server.resource + '/mcp' }] : []),
  ]
  return (
    <section className="grid gap-3 rounded-xl border bg-card p-5 text-sm wrap-anywhere">
      <h2 className="font-semibold">{t('client.integrate')}</h2>
      <p>{t('client.signup', { mode: mode || (isTold(doc, 'signup_mode') ? t('client.closed') : t('client.absent')) })}</p>
      <dl className="grid gap-3">
        {values.map((row) => {
          const { label, value } = row
          return <div key={label + value}>
            <dt className="text-muted-foreground">{label}</dt>
            <dd className="flex items-center justify-between gap-2"><code className="min-w-0">{value || t('client.hidden')}</code>{value !== '' && <CopyButton text={value} of={label} size="sm" />}</dd>
            {'hints' in row && row.hints.length > 0 && <dd>{row.hints.join(', ')}</dd>}
          </div>
        })}
      </dl>
      <p>{t(method === 'none' ? 'client.public-next' : 'client.next')}</p>
    </section>
  )
}
