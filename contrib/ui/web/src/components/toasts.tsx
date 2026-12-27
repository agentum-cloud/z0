// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The place of the toasts: the part `sonner` of the shadcn registry, written out and not copied. The registry's asks the package `next-themes` which
// colours the page has, and here the class of <html> says it (src/logic/mode.ts); and it does not compile under `exactOptionalPropertyTypes`.
import { CircleCheckIcon } from 'lucide-react'
import { useEffect, useSyncExternalStore } from 'react'
import { Toaster, useSonner } from 'sonner'
import { t } from '../i18n'
import { useIsMobile } from '../lib/use-mobile'

function subscribe(listener: () => void): () => void {
  const observer = new MutationObserver(listener)
  observer.observe(document.documentElement, { attributeFilter: ['class'] })
  return () => {
    observer.disconnect()
  }
}

// the variables the package reads, as the registry gives them
// (and under whatever opens over the page: a menu, a question, the sheet of a phone)
const LOOK: object = { zIndex: 40,  '--normal-bg': 'var(--popover)', '--normal-text': 'var(--popover-foreground)', '--normal-border': 'var(--border)', '--border-radius': 'var(--radius)' }

/** Over the actions a record has at the foot of a phone, when they are there (src/index.css). */
const FOOT = { bottom: 'var(--foot)' }
const ON_PHONE = { bottom: 'var(--told-at)' }

/** What is between a toast and what is under it. */
const GAP = 8

/**
 * On a phone a toast has room of its own and lies over nothing: the bar of the actions grows by its height, over its buttons, and where there is no bar the page has
 * a band for it at its foot (src/index.css). The bar is as high as its buttons need, so it is measured, for as long as there is something to say.
 */
function useRoomFor(isTold: boolean): void {
  useEffect(() => {
    if (!isTold) return
    const root = document.documentElement
    const set = (name: string, px: number) => {
      const value = `${String(Math.round(px))}px`
      if (root.style.getPropertyValue(name) !== value) root.style.setProperty(name, value)
    }
    let bar: Element | null = null
    const sizes = new ResizeObserver(() => {
      measure()
    })
    const measure = () => {
      const toast = document.querySelector<HTMLElement>('[data-sonner-toast][data-front="true"]')
      const now = document.querySelector('[data-over="true"]')
      if (now !== bar) {
        if (bar !== null) sizes.unobserve(bar)
        if (now !== null) sizes.observe(now)
        bar = now
      }
      const { borderTopWidth = '0', paddingTop = '0' } = now === null ? {} : getComputedStyle(now)
      const buttons = now === null ? 0 : now.getBoundingClientRect().height - Number.parseFloat(borderTopWidth) - Number.parseFloat(paddingTop)
      if (toast !== null) set('--told', toast.offsetHeight + GAP)
      set('--told-at', buttons + GAP)
    }
    const changes = new MutationObserver(measure)
    changes.observe(document.body, { childList: true, subtree: true })
    measure()
    return () => {
      changes.disconnect()
      sizes.disconnect()
      root.style.removeProperty('--told')
      root.style.removeProperty('--told-at')
    }
  }, [isTold])
}

export function Toasts() {
  const phone = useIsMobile()
  const { toasts } = useSonner()
  useRoomFor(phone && toasts.length > 0)
  const theme = useSyncExternalStore(subscribe, () => (document.documentElement.classList.contains('dark') ? 'dark' : 'light'))
  return (
    // in the middle at the foot: the pages of a list are turned at the right
    <Toaster
      theme={theme}
      position="bottom-center"
      offset={phone ? ON_PHONE : FOOT}
      mobileOffset={phone ? ON_PHONE : FOOT}
      containerAriaLabel={t('shell.toasts')}
      visibleToasts={phone ? 1 : 3}
      className="font-sans"
      icons={{ success: <CircleCheckIcon className="size-4" /> }}
      style={LOOK}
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
