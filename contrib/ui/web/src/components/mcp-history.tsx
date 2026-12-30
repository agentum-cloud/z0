// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { useState } from 'react'
import { t } from '../i18n'
import { useHypermedia } from '../logic/client'
import { Button } from './ui/button'
import { Input } from './ui/input'

interface Call {
  sequence: number
  at: string
  actor?: string
  client?: string
  tool: string
  operation?: string
  result: string
  status?: number
  request: string
}
interface Report {
  instance: string
  events: Call[]
  logging: boolean
  enabled: boolean
  next?: number
}
function isCall(item: unknown): item is Call {
  return typeof item === 'object' && item !== null
    && 'sequence' in item && Number.isSafeInteger(item.sequence)
    && 'at' in item && typeof item.at === 'string' && Number.isFinite(Date.parse(item.at))
    && 'tool' in item && typeof item.tool === 'string'
    && 'result' in item && typeof item.result === 'string'
    && 'request' in item && typeof item.request === 'string'
    && (!('status' in item) || Number.isSafeInteger(item.status))
    && (!('operation' in item) || typeof item.operation === 'string')
    && (!('client' in item) || typeof item.client === 'string')
    && (!('actor' in item) || typeof item.actor === 'string')
}

function isReport(value: unknown): value is Report {
  return typeof value === 'object' && value !== null && 'instance' in value && typeof value.instance === 'string'
    && 'logging' in value && typeof value.logging === 'boolean' && 'enabled' in value && typeof value.enabled === 'boolean'
    && (!('next' in value) || Number.isSafeInteger(value.next))
    && 'events' in value && Array.isArray(value.events) && value.events.length <= 25 && value.events.every(isCall)
}

const state = (v: boolean) => t(v ? 'mcp.on' : 'mcp.off')
const result = (v: string) => t(v === 'ok' ? 'mcp.ok' : v === 'denied' ? 'mcp.blocked' : 'mcp.error')

export function MCPHistory() {
  const hm = useHypermedia()
  const [page, setPage] = useState<Report>()
  const [message, setMessage] = useState('')
  const [busy, setBusy] = useState(false)
  const [filter, setFilter] = useState('')
  async function load(after?: Report) {
    if (busy) return
    setBusy(true)
    setMessage('')
    setFilter('')
    setPage(undefined)
    try {
      const query = after === undefined ? '' : '?' + new URLSearchParams({ instance: after.instance, before: String(after.next ?? 0) }).toString()
      const r = await hm.json('/_mcp_activity' + query)
      if (r.ok && isReport(r.data)) setPage(r.data)
      else setMessage(t(r.status === 403 ? 'mcp.denied' : r.status === 409 ? 'mcp.changed' : 'mcp.failed'))
    } catch {
      setMessage(t('mcp.failed'))
    } finally {
      setBusy(false)
    }
  }
  return (
    <section className="grid min-w-0 gap-3 rounded-lg border p-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h3 className="font-medium">{t('mcp.history')}</h3>
        <Button type="button" variant="outline" size="sm" disabled={busy} onClick={() => { void load() }}>{t('mcp.load')}</Button>
      </div>
      <p className="text-muted-foreground">{t('mcp.log-info')}</p>
      <output>{busy ? t('mcp.wait') : message || (page === undefined ? '' : t('mcp.live', { id: page.instance, http: state(page.enabled), log: state(page.logging) }))}</output>
      {page !== undefined && page.logging && (page.events.length === 0 ? <p>{t('mcp.empty')}</p> : <>
        <label className="grid gap-1">{t('mcp.filter')}<Input type="search" value={filter} onChange={(e) => { setFilter(e.target.value) }} /></label>
        <ol className="divide-y">
          {page.events.filter((e) => [e.at, e.actor, e.client, e.request, e.operation, e.result, result(e.result), e.tool, e.status].join(' ').toLowerCase().includes(filter.trim().toLowerCase())).map((e) => (
            <li key={e.sequence} className="grid gap-1 py-3">
              <div className="flex flex-wrap justify-between gap-2"><b>{e.tool === 'http' ? t('mcp.transport') : e.tool} · {result(e.result)} {e.status}</b><time dateTime={e.at}>{new Date(e.at).toLocaleString()}</time></div>
              {e.operation && <code>{e.operation}</code>}
              <p>{t('mcp.who', { actor: e.actor ?? t('mcp.unknown'), client: e.client ?? t('mcp.unknown') })}</p>
              <p className="text-muted-foreground">{t('mcp.correlation', { id: e.request })}</p>
            </li>
          ))}
        </ol>
        {page.next !== undefined && <Button variant="outline" onClick={() => { void load(page) }}>{t('mcp.older')}</Button>}
      </>)}
    </section>
  )
}
