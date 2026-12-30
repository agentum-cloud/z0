// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { use } from 'react'
import { t } from '../i18n'
import { durationText } from '../logic/duration'
import { FactsContext } from '../logic/facts'
import type { Setting } from '../logic/settings'
import { MCPHistory } from './mcp-history'
import { CopyButton } from './copy-button'
import { Card, CardContent, CardHeader, CardTitle } from './ui/card'

export function MCPSettings({ settings, incomplete }: { settings: readonly Setting[]; incomplete: boolean }) {
  const { server } = use(FactsContext)
  if (server === undefined) return null
  const registration = ['client_metadata', 'registration'].map((name) => ({ name, key: 'identity.' + name + '.enabled' }))
  const limits = ['access', 'idle', 'absolute'].map((name) => ({ name, key: 'identity.token.' + name + '_ttl', cap: 'identity.token.public_' + name + '_ttl' }))
  const url = server.resource + '/mcp'
  const local = server.provider !== undefined && server.issuers.includes(server.provider)
  const known = (key: string) => settings.find((s) => s.key === key)
  const value = (key: string) => {
    const setting = known(key)
    if (setting === undefined || !setting.declared.live || incomplete || setting.state !== 'changed') return undefined
    return setting.value
  }
  const jump = (key: string, label: string) => known(key) === undefined ? label : (
    <a href={'#' + key} className="inline-flex min-h-7 min-w-6 max-w-full items-center underline underline-offset-4">{label}</a>
  )
  const httpKey = 'z0.mcp.http_enabled'
  const logKey = 'z0.mcp.log_enabled'
  const httpEnabled = value(httpKey)
  const logging = value(logKey)
  const state = (v: unknown) => typeof v === 'boolean' ? t(v ? 'mcp.on' : 'mcp.off') : t('mcp.unknown')
  const fallback = (key: string) => {
    const setting = known(key)
    return setting?.state === 'default' && !incomplete && setting.declared.live ? setting.declared.default : undefined
  }
  const status = (key: string, current: unknown) => {
    const initial = fallback(key)
    return typeof initial === 'boolean' ? t('mcp.default', { value: state(initial) }) : state(current)
  }
  return (
    <Card>
      <CardHeader><CardTitle><h2>{t('mcp.title')}</h2></CardTitle></CardHeader>
      <CardContent className="grid gap-4 text-sm wrap-anywhere">
        <div>
          <p className="font-medium">{t(server.mounted ? 'mcp.mounted' : 'mcp.disabled')}</p>
          <div className="flex items-center justify-between gap-2"><code className="min-w-0">{url}</code>{server.mounted && <CopyButton text={url} of={t('mcp.address')} size="sm" />}</div>
          <p className="text-muted-foreground">{t('mcp.issuers', { issuers: server.issuers.join(', ') || t('mcp.unknown') })}</p>
        </div>
        {server.mounted && <>
          <div className="flex flex-wrap justify-between gap-2 border-t pt-3">
            {jump(httpKey, t('mcp.switch'))}
            <strong>{status(httpKey, httpEnabled)}</strong>
          </div>
          <p className="text-muted-foreground">{t('mcp.switch-help')}</p>
          <div className="flex flex-wrap justify-between gap-2">
            {jump(logKey, t('mcp.capture'))}
            <span>{status(logKey, logging)}</span>
          </div>
          <MCPHistory key={state(httpEnabled) + "/" + state(logging)} />
        </>}
        {!local ? <p>{t('mcp.external')}</p> : <>
          <p>{t('mcp.limits')}</p>
          <dl className="grid divide-y">
            {registration.map(({ name, key }) => {
              const enabled = value(key)
              return <div key={key} className="flex flex-wrap justify-between gap-2 py-2">
                <dt>{jump(key, t(name === 'registration' ? 'mcp.dcr' : 'mcp.cimd'))}</dt>
                <dd>{status(key, enabled)}</dd>
              </div>
            })}
            {limits.map(({ name, key, cap }) => {
              const base = value(key)
              const limit = value(cap)
              const baseDefault = fallback(key)
              const capDefault = fallback(cap)
              const unverified = typeof baseDefault === 'number' && typeof capDefault === 'number'
                ? t('mcp.default', { value: durationText(Math.min(baseDefault, capDefault)) }) : t('mcp.unknown')
              return <div key={name} className="flex flex-wrap justify-between gap-2 py-2">
                <dt className="flex flex-wrap gap-x-4 gap-y-2">
                  {jump(key, t('mcp.' + name))}
                  {jump(cap, t('mcp.cap'))}
                </dt>
                <dd>{typeof base === 'number' && typeof limit === 'number' ? durationText(Math.min(base, limit)) : unverified}</dd>
              </div>
            })}
          </dl>
          <p className="text-muted-foreground">{t('mcp.scope')}</p>
        </>}
      </CardContent>
    </Card>
  )
}
