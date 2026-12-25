// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { PackageX } from 'lucide-react'
import type { ReactNode } from 'react'
import type { ConfigError } from '../config'
import { t } from '../i18n'
import { Notice } from './notice'
import { ReloadButton } from './reload-button'

/** The screen in the place of an app that cannot start. Without it the page would be blank. */
function Fault({ children }: { children: ReactNode }) {
  return (
    <main className="flex min-h-svh p-4">
      <Notice icon={PackageX} title={t('fault.title')} alert action={<ReloadButton />}>
        {children}
      </Notice>
    </main>
  )
}

/** The page has a config this bundle cannot read: what was expected and found, and what to build again. */
export function ConfigFault({ error }: { error: ConfigError }) {
  const vars = { at: error.at, expected: error.expected, found: error.found ?? t('fault.none') }
  return (
    <Fault>
      <p>{t(error.at === 'version' ? 'fault.version' : 'fault.field', vars)}</p>
      <p>{t('fault.rebuild')}</p>
    </Fault>
  )
}

/** The app has pages (`ui.Page` in Go) that this bundle was built without: which, and where to add them. */
export function PagesFault({ paths }: { paths: readonly string[] }) {
  return (
    <Fault>
      <p>{t('fault.pages', { count: paths.length, paths: paths.join(', ') })}</p>
      <p>{t('fault.pages-add')}</p>
    </Fault>
  )
}
