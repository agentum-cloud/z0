// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { CircleAlert } from 'lucide-react'
import { Component, type ReactNode } from 'react'
import { t } from '../i18n'
import { Notice } from './notice'
import { ReloadButton } from './reload-button'

/** Draws what is in it, and in its place, once a part of it throws, a screen that says so: React would leave nothing on the page. The browser has the error in its console. */
export class Guarded extends Component<{ children: ReactNode }, { failed: boolean }> {
  override state = { failed: false }

  static getDerivedStateFromError() {
    return { failed: true }
  }

  override render() {
    if (!this.state.failed) return this.props.children
    return (
      <Notice icon={CircleAlert} title={t('page.failed')} alert action={<ReloadButton />}>
        {t('page.failed-hint')}
      </Notice>
    )
  }
}
