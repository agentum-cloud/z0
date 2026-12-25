// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { type ComponentProps, useState } from 'react'
import { t } from '../i18n'
import { Button } from './ui/button'

/** Copies a text, and says that it has, or that the browser refused it: the text is beside it, to be copied by hand. */
export function CopyButton({ text, size }: { text: string } & Pick<ComponentProps<typeof Button>, 'size'>) {
  const [said, setSaid] = useState<'copy' | 'copied' | 'refused'>('copy')
  return (
    <Button
      type="button"
      variant="outline"
      size={size}
      onClick={() => {
        navigator.clipboard.writeText(text).then(
          () => {
            setSaid('copied')
          },
          () => {
            setSaid('refused')
          },
        )
      }}
    >
      {t(`once.${said}`)}
    </Button>
  )
}
