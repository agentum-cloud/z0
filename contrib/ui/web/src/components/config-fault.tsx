// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { PackageX } from 'lucide-react'
import type { ConfigError } from '../config'
import { t } from '../i18n'
import { Notice } from './notice'
import { Button } from './ui/button'

/** The screen of a page whose config this bundle cannot read: what was expected and found, and what to build again. Without it the page would be blank. */
export function ConfigFault({ error }: { error: ConfigError }) {
  const vars = { at: error.at, expected: error.expected, found: error.found ?? t('fault.none') }
  return (
    <main className="flex min-h-svh p-4">
      <Notice
        icon={PackageX}
        title={t('fault.title')}
        alert
        action={
          <Button
            variant="outline"
            onClick={() => {
              window.location.reload()
            }}
          >
            {t('fault.reload')}
          </Button>
        }
      >
        <p>{t(error.at === 'version' ? 'fault.version' : 'fault.field', vars)}</p>
        <p>{t('fault.rebuild')}</p>
      </Notice>
    </main>
  )
}
