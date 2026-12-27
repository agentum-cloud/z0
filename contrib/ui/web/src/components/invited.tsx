// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Who was invited and has not come in yet, over the list of the users of contrib/identity: nobody is a user before they accept, and who invited them looks here.
import { MailPlus } from 'lucide-react'
import { use } from 'react'
import { t } from '../i18n'
import { MeContext } from '../logic/actors'
import { textOf } from '../logic/fields'
import { useLoad } from '../logic/load'
import type { Hypermedia } from '../sdk'
import { Link } from './link'

const INVITATIONS = '/invitations'
/** As many as are named; of more it is said that there are. */
const NAMED = 5

const readPending = async (hm: Hypermedia, path: string, signal: AbortSignal) => hm.list(path, { pages: 1, signal })

export function Invited() {
  return use(MeContext).lists.has(INVITATIONS) ? <Pending /> : null
}

function Pending() {
  const loaded = useLoad(`${INVITATIONS}?${new URLSearchParams({ status: 'pending', sort: '-created_at', limit: String(NAMED) }).toString()}`, readPending)
  const names = loaded.state === 'ready' ? loaded.data.items.map((one) => textOf(one, 'email')).filter((email) => email !== '') : []
  if (loaded.state !== 'ready' || names.length === 0) return null
  return (
    <p className="flex items-start gap-2 text-sm text-muted-foreground">
      <MailPlus aria-hidden="true" className="mt-0.5 size-4 shrink-0" />
      <span className="min-w-0 wrap-anywhere">
        <bdi>{t(loaded.data.more === undefined ? 'invited.pending' : 'invited.pending-more', { names: names.join(', ') })}</bdi>{' '}
        <Link to={`${INVITATIONS}?status=pending`} className="inline-block py-0.5 underline underline-offset-4 hover:text-primary">
          {t('invited.see')}
        </Link>
      </span>
    </p>
  )
}
