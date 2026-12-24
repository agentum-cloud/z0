// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { t } from '../i18n'
import { clip } from '../logic/fields'
import type { Label } from '../logic/refs'
import { Link } from './link'

/**
 * The name of the record a Ref field points at, as the person may read it. A name that could not be read says so, in words: an id is never
 * shown in its place. With `to` the name is a link to that record.
 */
export function RefName({ label, to }: { label: Label; to?: string | undefined }) {
  switch (label.state) {
    case 'pending':
      return <span className="text-muted-foreground">{t('list.loading')}</span>
    case 'unavailable':
      return <span className="text-muted-foreground">{t('ref.unavailable')}</span>
    case 'known':
      return to === undefined ? (
        <span className="block max-w-40 truncate xl:max-w-64" title={label.text}>
          <bdi>{clip(label.text)}</bdi>
        </span>
      ) : (
        <Link to={to} className="inline-block py-0.5 underline underline-offset-4 hover:text-primary">
          <bdi>{label.text}</bdi>
        </Link>
      )
  }
}
