// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { type ComponentProps, type MouseEvent, use } from 'react'
import { PrefixContext, type Step, navigate, toHref } from '../router'

type LinkProps = Omit<ComponentProps<'a'>, 'href' | 'download'> & {
  /** The file name of a download; React types it `any`. */
  download?: string | undefined
  /** A path of the app (`/orders/42`); the prefix is put in front of it. A path that leads out of the app makes an anchor with no address. */
  to: string
  /** Called after the app took the click over, for a menu that closes. */
  onNavigate?: (() => void) | undefined
  /** The step of the history this link goes back to: the screen is as it was left there. */
  step?: Step | undefined
}

/**
 * A real anchor: it has its address, so a middle click, a copy of the link and "open in a new tab" work. Only a plain left click on a
 * path of the app is taken over (`navigate`); a click with a modifier, another button, a `target` or a `download` is the browser's.
 */
export function Link({ to, onNavigate, step, onClick, target, download, children, ...rest }: LinkProps) {
  const href = toHref(use(PrefixContext), to)
  function click(event: MouseEvent<HTMLAnchorElement>) {
    onClick?.(event)
    if (href === undefined || event.defaultPrevented || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return
    if ((target !== undefined && target !== '_self') || download !== undefined) return
    event.preventDefault()
    navigate(href, { step })
    onNavigate?.()
  }
  return (
    <a {...rest} href={href} target={target} download={download} onClick={click}>
      {children}
    </a>
  )
}
