// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { type ReactNode, useEffect, useRef } from 'react'
import { Cut } from '../components/cut'
import { Link } from '../components/link'
import { Breadcrumb, BreadcrumbItem, BreadcrumbLink, BreadcrumbList, BreadcrumbPage, BreadcrumbSeparator } from '../components/ui/breadcrumb'
import { Separator } from '../components/ui/separator'
import { SidebarInset, SidebarTrigger, useSidebar } from '../components/ui/sidebar'
import { t } from '../i18n'
import { type Step, cameBack } from '../router'

/** The id of the content of the page: where the skip link leads, and where the focus goes when the page changes. */
export const CONTENT = 'content'

/** Puts the focus on the content when what led to it from over the page has gone, and nothing else has taken the focus since: the page, or what was opened next. */
export const focusContent = (): void => {
  if (document.activeElement === null || document.activeElement === document.body) document.getElementById(CONTENT)?.focus({ preventScroll: true })
}

/** Where the person is: the list of the page, and the record when the page is one. */
export interface Trail {
  readonly title: string
  /** The list, at the address it was last seen at in this visit; `step` is where in the history that was, so that the list is as it was left. */
  readonly parent?: { readonly path: string; readonly title: string; readonly step?: Step | undefined }
}

/** The part beside the menu: a header with the button of the menu and the trail, and the page under it, which takes the focus when it changes. */
export function Content({ path, trail, children }: { path: string; trail: Trail; children: ReactNode }) {
  const { isMobile, open, openMobile } = useSidebar()
  const content = useRef<HTMLDivElement>(null)
  const shown = useRef(path)
  useEffect(() => {
    const from = shown.current
    if (from === path) return
    shown.current = path
    // Not from the first page, which only leads on to the first list: the person has done nothing yet, and the next Tab is the skip link. Nor from a page
    // that has put the focus in a place of its own: a list one comes back to, on the row that was opened.
    if (from === '/' || openMobile || content.current?.contains(document.activeElement) === true) return
    content.current?.focus({ preventScroll: true })
    if (!cameBack()) window.scrollTo(0, 0)
  }, [path, openMobile])
  return (
    <SidebarInset className="min-w-0">
      <header className="flex h-14 shrink-0 items-center gap-2 border-b px-4">
        <SidebarTrigger className="-ml-1 size-8" aria-label={t('shell.toggle')} aria-expanded={isMobile ? openMobile : open} />
        <Separator orientation="vertical" className="mr-2 data-[orientation=vertical]:h-4" />
        <Breadcrumb aria-label={t('shell.trail')} className="min-w-0 flex-1">
          <BreadcrumbList className="flex-nowrap">
            {trail.parent !== undefined && (
              <>
                {/* the way back keeps its place: a long name of the record is cut first, and it only where that is not enough */}
                <BreadcrumbItem className="min-w-0">
                  <BreadcrumbLink asChild className="truncate py-1">
                    <Link to={trail.parent.path} step={trail.parent.step}>
                      {trail.parent.title}
                    </Link>
                  </BreadcrumbLink>
                </BreadcrumbItem>
                <BreadcrumbSeparator />
              </>
            )}
            <BreadcrumbItem className="min-w-12 shrink-[9999] min-[320px]:min-w-20">
              <Cut text={trail.title} one>
                {(title) => (
                  <BreadcrumbPage>
                    <bdi>{title}</bdi>
                  </BreadcrumbPage>
                )}
              </Cut>
            </BreadcrumbItem>
          </BreadcrumbList>
        </Breadcrumb>
      </header>
      <div id={CONTENT} ref={content} tabIndex={-1} className="flex min-w-0 flex-1 flex-col p-4 outline-none md:p-6">
        {children}
      </div>
    </SidebarInset>
  )
}
