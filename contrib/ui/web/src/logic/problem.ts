// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { t } from '../i18n'
import type { Problem } from '../sdk'
import { isBlank } from './fields'

/**
 * The heading of a problem: the title the API gave, in its own words. An answer that is no problem document (a proxy's page for a 502) has
 * no title, and the heading is then said by its status: the service could not be reached (0), nothing was found (404), the service failed (5xx).
 */
export function problemTitle(problem: Problem): string {
  if (!isBlank(problem.title)) return problem.title
  if (problem.status === 0) return t('problem.network')
  if (problem.status === 404) return t('problem.missing')
  return problem.status >= 500 ? t('problem.server') : t('problem.failed')
}

/** What the person can do about a problem: sign in, leave for a page that is theirs, or read again. */
export type Way = 'sign-in' | 'leave' | 'again'

export function wayOut(problem: Problem): Way {
  if (problem.status === 401) return 'sign-in'
  return problem.status === 403 || problem.status === 404 ? 'leave' : 'again'
}
