// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { type ComponentProps, useEffect, useState } from 'react'
import { t } from '../i18n'
import { Button } from './ui/button'

/** How long the button says that it was done, before it can be pressed for the next time. */
const SAID_MS = 2000

/**
 * Copies a text, and says that it has, or that the browser refused it: the text is beside it, to be copied by hand. `of` is what the text is called, for
 * another button beside it copies another. (A page over plain http has no clipboard at all.)
 */
export function CopyButton({ text, of, size }: { text: string; of: string } & Pick<ComponentProps<typeof Button>, 'size'>) {
  const [said, setSaid] = useState<'copy' | 'copied' | 'refused'>('copy')
  useEffect(() => {
    if (said !== 'copied') return undefined
    const timer = setTimeout(() => {
      setSaid('copy')
    }, SAID_MS)
    return () => {
      clearTimeout(timer)
    }
  }, [said])
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(text)
      setSaid('copied')
    } catch {
      setSaid('refused')
    }
  }
  return (
    <>
      <Button type="button" variant="outline" size={size} aria-label={t('once.name', { word: t(`once.${said}`), of })} onClick={() => void copy()}>
        {t(`once.${said}`)}
      </Button>
      <output className="sr-only">{said === 'copy' ? '' : t(`once.${said}`)}</output>
    </>
  )
}
