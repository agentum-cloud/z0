// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Goes to a page of the menu by a part of its name, from anywhere: ⌘K, Ctrl K, or the button at the top of the menu. It knows the pages this person has in
// the menu, and searches no records.
import { X } from 'lucide-react'
import { use, useEffect, useRef, useState } from 'react'
import { NoneFound } from '../components/none-found'
import { Button } from '../components/ui/button'
import { Command, CommandInput, CommandItem, CommandList } from '../components/ui/command'
import { Dialog, DialogClose, DialogContent, DialogTitle } from '../components/ui/dialog'
import { useSidebar } from '../components/ui/sidebar'
import { t } from '../i18n'
import { keepIfMoved } from '../lib/focus'
import { PrefixContext, navigate, toHref } from '../router'
import { focusContent } from './content'
import { type Found, findPlaces } from './menu'
import { Picture } from './picture'

/** What takes what is typed, and what lies over the page and has something to say first; the menu of a phone does not, nor what is on its way out. */
const TYPED = 'input, textarea, select, [contenteditable]'
const OVER = ':is([role="dialog"], [role="alertdialog"], [role="menu"]):not([data-mobile], [data-state="closed"])'

interface FinderProps {
  places: readonly Found[]
  open: boolean
  onOpen: (open: boolean) => void
}

export function Finder({ places, open, onOpen }: FinderProps) {
  /** What had the focus before, which has it again, and whether the person went to a page instead. */
  const from = useRef<Element>(null)
  const gone = useRef(false)
  useEffect(() => {
    const listen = (event: KeyboardEvent) => {
      const { key, metaKey, ctrlKey, altKey, shiftKey, repeat, target } = event
      if (key.toLowerCase() !== 'k' || metaKey === ctrlKey || altKey || shiftKey || repeat || event.defaultPrevented) return
      if ((target instanceof Element && target.closest(TYPED) !== null) || document.querySelector(OVER) !== null) return
      event.preventDefault()
      onOpen(true)
    }
    document.addEventListener('keydown', listen)
    return () => {
      document.removeEventListener('keydown', listen)
    }
  }, [onOpen])
  return (
    <Dialog open={open} onOpenChange={onOpen}>
      <DialogContent
        aria-describedby={undefined}
        showCloseButton={false}
        className="top-[10svh] translate-y-0 gap-0 overflow-hidden p-0"
        onOpenAutoFocus={() => {
          from.current = document.activeElement
          gone.current = false
        }}
        // (a dialog that no button of its own opens gives the focus to nothing)
        onCloseAutoFocus={(event) => {
          keepIfMoved(event)
          if (event.defaultPrevented) return
          event.preventDefault()
          if (gone.current) focusContent()
          else if (from.current instanceof HTMLElement) from.current.focus()
        }}
      >
        <DialogTitle className="sr-only">{t('shell.search-title')}</DialogTitle>
        <Pages
          places={places}
          onGone={() => {
            gone.current = true
            onOpen(false)
          }}
        />
        <DialogClose asChild>
          <Button variant="ghost" size="icon-sm" className="absolute top-2 right-2" aria-label={t('action.close')}>
            <X aria-hidden="true" />
          </Button>
        </DialogClose>
      </DialogContent>
    </Dialog>
  )
}

/** The box and what it finds, begun anew each time it is opened. */
function Pages({ places, onGone }: { places: readonly Found[]; onGone: () => void }) {
  const prefix = use(PrefixContext)
  const { setOpenMobile } = useSidebar()
  const [typed, setTyped] = useState('')
  const [at, setAt] = useState('')
  const found = findPlaces(places, typed)
  const marked = found.some(({ path }) => path === at) ? at : (found[0]?.path ?? '') // Enter goes to the first, until another is marked
  const go = (path: string) => {
    const href = toHref(prefix, path)
    if (href === undefined) return
    onGone()
    navigate(href)
    setOpenMobile(false)
  }
  return (
    <Command label={t('shell.search-title')} shouldFilter={false} value={marked} onValueChange={setAt} className="bg-transparent **:data-[slot=command-input-wrapper]:h-12">
      <CommandInput placeholder={t('shell.search-hint')} value={typed} onValueChange={setTyped} className="mr-8 h-12 min-w-0 text-base md:text-sm" />
      <CommandList label={t('shell.search-title')} className="max-h-[min(24rem,60svh)] p-1">
        {found.map(({ path, label, icon, within }) => (
          <CommandItem
            key={path}
            value={path}
            onSelect={() => {
              go(path)
            }}
            className="gap-3 py-2 pointer-coarse:py-3"
          >
            <Picture of={icon} />
            <bdi className="min-w-0 flex-1 wrap-anywhere">{label}</bdi>
            {within.length > 0 && <bdi className="max-w-1/2 text-right text-xs wrap-anywhere text-muted-foreground">{within.join(' › ')}</bdi>}
          </CommandItem>
        ))}
      </CommandList>
      <NoneFound text={`${t('shell.search-none')} ${t('shell.search-pages')}`} />
    </Command>
  )
}
