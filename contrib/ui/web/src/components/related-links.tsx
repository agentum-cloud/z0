// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { relatedOf } from '../logic/related'
import type { Doc } from '../sdk'
import { Link } from './link'
import { Button } from './ui/button'

/** The lists the document of a record names, each a link to the list with its filter. */
export function RelatedLinks({ doc }: { doc: Doc }) {
  const related = relatedOf(doc)
  if (related.length === 0) return null
  return (
    <ul className="flex flex-wrap gap-2">
      {related.map(({ label, to }) => (
        <li key={to}>
          <Button asChild variant="outline" size="sm">
            <Link to={to}>
              <bdi>{label}</bdi>
            </Link>
          </Button>
        </li>
      ))}
    </ul>
  )
}
