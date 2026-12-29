// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { t } from '../i18n'
import type { Label } from '../logic/refs'
import { Cut } from './cut'
import { Link } from './link'

/**
 * The name of the record a Ref field points at, as the person may read it. A name that could not be read says so, in words: an id is never
 * shown in its place. With `to` the name is a link to that record; without, it is a text of a list, on the one line that it had while it was read.
 */
export function RefName({ label, to }: { label: Label; to?: string | undefined }) {
  switch (label.state) {
    case 'pending':
      return <span className="text-muted-foreground">{t('list.loading')}</span>
    case 'unavailable':
      return <span className="text-muted-foreground">{t('ref.unavailable')}</span>
    case 'known':
      return to === undefined ? (
        <Cut text={label.text} one />
      ) : (
        <Link to={to} className="inline-block min-h-7 py-1 underline underline-offset-4 hover:text-primary">
          <bdi>{label.text}</bdi>
        </Link>
      )
  }
}
