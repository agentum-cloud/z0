// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import type { Problem } from '@agentum-cloud/z0-sdk'
import { t } from '../i18n'

/** What the API refused with, shown as it said it (its title and detail are the server's words): a 403 of a page is the answer, never an empty screen. */
export function ProblemPanel({ problem }: { problem: Problem }) {
  return (
    <div role="alert" className="flex flex-col gap-1 rounded-md border border-border p-4">
      <h2 className="font-semibold">{problem.title}</h2>
      {problem.detail !== undefined && <p>{problem.detail}</p>}
      <p className="text-sm text-muted-foreground">{t('problem.status', { status: problem.status })}</p>
    </div>
  )
}
