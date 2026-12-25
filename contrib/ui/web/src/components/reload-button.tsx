// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { t } from '../i18n'
import { Button } from './ui/button'

/** Loads the page again, where nothing on it can help. */
export function ReloadButton() {
  return (
    <Button
      variant="outline"
      onClick={() => {
        window.location.reload()
      }}
    >
      {t('fault.reload')}
    </Button>
  )
}
