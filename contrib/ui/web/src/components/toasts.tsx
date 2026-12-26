// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The place of the toasts: the part `sonner` of the shadcn registry, written out and not copied. The registry's asks the package `next-themes` which
// colours the page has, and here the class of <html> says it (src/logic/mode.ts); and it does not compile under `exactOptionalPropertyTypes`.
import { CircleCheckIcon } from 'lucide-react'
import { useSyncExternalStore } from 'react'
import { Toaster } from 'sonner'
import { t } from '../i18n'

function subscribe(listener: () => void): () => void {
  const observer = new MutationObserver(listener)
  observer.observe(document.documentElement, { attributeFilter: ['class'] })
  return () => {
    observer.disconnect()
  }
}

// the variables the package reads, as the registry gives them
const COLOURS: object = { '--normal-bg': 'var(--popover)', '--normal-text': 'var(--popover-foreground)', '--normal-border': 'var(--border)', '--border-radius': 'var(--radius)' }

/** Over the actions a record has at the foot of a phone, when they are there (src/index.css). */
const FOOT = { bottom: 'var(--foot)' }

export function Toasts() {
  const theme = useSyncExternalStore(subscribe, () => (document.documentElement.classList.contains('dark') ? 'dark' : 'light'))
  return (
    // in the middle at the foot: the pages of a list are turned at the right
    <Toaster
      theme={theme}
      position="bottom-center"
      offset={FOOT}
      mobileOffset={FOOT}
      containerAriaLabel={t('shell.toasts')}
      className="font-sans"
      icons={{ success: <CircleCheckIcon className="size-4" /> }}
      style={COLOURS}
      toastOptions={{
        closeButtonAriaLabel: t('shell.toast-close'),
        classNames: {
          toast: 'focus-visible:ring-2 focus-visible:ring-ring',
          description: 'text-muted-foreground',
          actionButton: 'h-7 focus-visible:ring-2 focus-visible:ring-ring',
          closeButton: 'after:absolute after:-inset-1 border-border bg-popover text-popover-foreground hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring',
        },
      }}
    />
  )
}
