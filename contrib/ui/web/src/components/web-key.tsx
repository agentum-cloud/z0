// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { use, useRef, useState } from 'react'
import { t } from '../i18n'
import { useScopeDescriptions } from '../logic/scope-descriptions'
import { useHypermedia } from '../logic/client'
import { FactsContext } from '../logic/facts'
import { MeContext } from '../logic/actors'
import { isTold, member, textOf } from '../logic/fields'
import { PrefixContext } from '../router'
import { type Doc, newDraft } from '../sdk'
import { CopyButton } from './copy-button'
import { Button } from './ui/button'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogTrigger } from './ui/dialog'
import { Input } from './ui/input'

interface Terms {
  name: string
  kind: string
  scopes: string
  audience: string
  expires_at: string
}
interface Review {
  terms: Terms
  approval: string
  request: string
  target?: { activate: string; match: string }
}

const field = (data: FormData, key: string) => {
  const value = data.get(key)
  return typeof value === 'string' ? value : ''
}

const denied = (status: number, code: string) => {
  if (status === 412) return t('webkey.stale')
  if (status === 429) return t('webkey.limit')
  if (code === 'mfa_required') return t('webkey.factor')
  if (code === 'mfa_enrolment_required') return t('webkey.enrol')
  return t(code === 'confirmation_failed' ? 'webkey.wrong' : 'webkey.refused')
}

function Summary({ terms, describe }: { terms: Terms; describe: (code: string) => string }) {
  const owner = use(MeContext)
  const rows = [
    ['webkey.owner', owner.name ? owner.name + ' · ' + owner.id : owner.id],
    ['webkey.name', terms.name], ['webkey.kind', terms.kind], ['webkey.scopes', terms.scopes.split(/\s+/).map(describe).join(', ')],
    ['webkey.address', terms.audience], ['webkey.expiry', terms.expires_at || t('webkey.max')],
  ] as const
  return <dl className="grid gap-2 rounded-lg border p-3 text-sm">
    {rows.map(([label, value]) => <div key={label} className="flex flex-wrap justify-between gap-2"><dt className="text-muted-foreground">{t(label)}</dt><dd><bdi>{value}</bdi></dd></div>)}
  </dl>
}

export function WebKey({ resource, pending }: { resource: string; pending?: Doc }) {
  const hm = useHypermedia()
  const prefix = use(PrefixContext)
  const session = use(FactsContext).server?.keySession ?? ''
  const [open, setOpen] = useState(false)
  const [review, setReview] = useState<Review>()
  const describe = useScopeDescriptions(open && (pending !== undefined || review !== undefined))
  const [outcome, setOutcome] = useState<{ message: string; secret?: string }>()
  const [failure, setFailure] = useState('')
  const [busy, setBusy] = useState(false)
  const lock = useRef(false)
  const action = t(pending === undefined ? 'webkey.open' : 'webkey.activate')
  const initial: Terms = pending === undefined
    ? { name: '', kind: 'agent', scopes: '', audience: resource, expires_at: '' }
    : { name: textOf(pending, 'name'), kind: textOf(pending, 'kind'), scopes: textOf(pending, 'scopes'), audience: textOf(pending, 'audience'), expires_at: textOf(pending, 'expires_at') }
  const [draft, setDraft] = useState(initial)
  const [approval, setApproval] = useState('')
  const version = pending === undefined ? undefined : member(pending, 'version')
  if (pending !== undefined && (!isTold(pending, 'expires_at') || typeof version !== 'number' || !initial.name || !initial.kind || !initial.scopes || !initial.audience)) return <p>{t('webkey.hidden')}</p>

  function change(next: boolean) {
    if (lock.current) return
    setOpen(next)
    setReview(undefined)
    setOutcome(undefined)
    const tomorrow = new Date(Date.now() + 86_400_000)
    tomorrow.setMinutes(tomorrow.getMinutes() - tomorrow.getTimezoneOffset())
    setDraft(next && pending === undefined ? { ...initial, expires_at: tomorrow.toISOString().slice(0, 16) } : initial)
    setApproval('')
    setFailure('')
  }

  async function submit(form: HTMLFormElement) {
    if (lock.current) return
    const data = new FormData(form)
    setFailure('')
    if (review === undefined) {
      const expires = field(data, 'expires')
      const terms = pending === undefined ? {
        name: field(data, 'name').trim(), kind: field(data, 'kind'),
        scopes: field(data, 'scopes').trim(), audience: field(data, 'audience').trim(),
        expires_at: expires ? new Date(expires).toISOString() : '',
      } : initial
      const vote = field(data, 'approval').trim()
      setDraft({ ...terms, expires_at: expires })
      setApproval(vote)
      const target = pending === undefined ? {} : { target: { activate: textOf(pending, 'id'), match: String(version) } }
      setReview({ terms, approval: vote, request: newDraft().key, ...target })
      return
    }
    form.reset()
    lock.current = true
    setBusy(true)
    const unknown = { message: t('webkey.unknown') }
    try {
      const operation = review.target ?? { key: review.terms }
      // Only the random key survives an attempt. Never put credentials into the saved draft store.
      const r = await hm.run({ href: '/_web_key', headers: { 'Z0-Key-Session': session }, method: 'POST', type: 'application/json' }, {
        ...operation, approval: review.approval, password: field(data, 'password'), code: field(data, 'code'),
      }, newDraft(review.request))
      if (!r.ok) {
        if (r.status >= 500 || r.problem.code === 'unreadable') setOutcome(unknown)
        else if (r.status === 401) setOutcome({ message: t('webkey.changed') })
        else if (r.status === 422 && pending === undefined) {
          setReview(undefined)
          const fields = [...r.fields.keys()].map((path) => path.replace(/^\//, '')).join(', ')
          setFailure(fields ? t('webkey.correct', { fields }) : t('webkey.refused'))
        } else setFailure(denied(r.status, r.problem.code))
      } else if (r.data !== undefined && !r.replayed) {
        const secret = textOf(r.data, 'digest')
        if (textOf(r.data, 'status') === 'pending') setOutcome({ message: t('webkey.pending') })
        else if (secret.startsWith('z0k_')) setOutcome({ secret, message: t('webkey.once') })
        else setOutcome(unknown)
      } else setOutcome(unknown)
    } catch {
      setOutcome(unknown)
    } finally {
      lock.current = false
      setBusy(false)
    }
  }

  return <Dialog open={open} onOpenChange={change}>
    <DialogTrigger asChild><Button type="button">{action}</Button></DialogTrigger>
    <DialogContent showCloseButton={false} className="max-h-[90dvh] overflow-y-auto wrap-anywhere">
      <DialogHeader>
        <DialogTitle>{outcome?.secret ? t('webkey.key') : review === undefined ? action : t('webkey.review-title')}</DialogTitle>
        <DialogDescription>{outcome?.message ?? t(review === undefined ? 'webkey.access' : 'webkey.auth')}</DialogDescription>
      </DialogHeader>
      {outcome !== undefined ? <>
        {outcome.secret && <div className="grid gap-2"><code className="select-all rounded-md bg-muted p-3 text-sm">{outcome.secret}</code><CopyButton text={outcome.secret} of={t('webkey.copy')} /></div>}
        <Button asChild><a href={prefix + '/api_keys'}>{t('webkey.reload')}</a></Button>
      </> : <form key={review === undefined ? 'edit' : 'review'} className="grid gap-4 text-sm [&_label]:grid [&_label]:gap-1.5" onSubmit={(e) => { e.preventDefault(); void submit(e.currentTarget) }}>
        {review === undefined ? <>
          {pending === undefined ? <>
            <label>{t('webkey.name')}<Input required name="name" maxLength={100} defaultValue={draft.name} /></label>
            <label>{t('webkey.kind')}<select className="h-10 rounded-md border bg-background px-2" name="kind" defaultValue={draft.kind}><option value="agent">{t('webkey.agent')}</option><option value="service">{t('webkey.service')}</option></select></label>
            <label>{t('webkey.scopes')}<Input required name="scopes" maxLength={2000} placeholder={t('webkey.placeholder')} defaultValue={draft.scopes} /></label>
            <label>{t('webkey.address')}<Input required name="audience" maxLength={2000} defaultValue={draft.audience} /></label>
            <label>{t('webkey.expires')}<Input type="datetime-local" required name="expires" defaultValue={draft.expires_at} /></label>
          </> : <Summary describe={describe} terms={initial} />}
          <label>{t('webkey.approval')}<Input name="approval" autoComplete="off" defaultValue={approval} /></label>
        </> : <>
          <Summary describe={describe} terms={review.terms} />
          <p>{t('webkey.independent')}</p>
          {review.approval && <p>{t('webkey.approval-title')} · {review.approval}</p>}
          <label>{t('webkey.password')}<Input type="password" required name="password" autoComplete="current-password" /></label>
          <label>{t('webkey.code')}<Input name="code" autoComplete="one-time-code" maxLength={128} /></label>
        </>}
        {failure && <p role="alert">{failure}</p>}
        <div className="flex flex-wrap justify-end gap-2">
          <Button type="button" variant="outline" disabled={busy} onClick={() => { change(false) }}>{t('webkey.cancel')}</Button>
          {review && <Button type="button" variant="outline" disabled={busy} onClick={() => { setReview(undefined); setFailure('') }}>{t('webkey.edit')}</Button>}
          <Button type="submit" disabled={busy}>{busy ? t('webkey.saving') : review ? action : t('webkey.review')}</Button>
        </div>
      </form>}
    </DialogContent>
  </Dialog>
}
