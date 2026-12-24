// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The one router: `history` and `popstate`, no library. A route is read from the path under the prefix of the app (`/app`); links stay real
// anchors and this module only decides which clicks the app takes over (components/link.tsx) and where `navigate` may go.
import { createContext, useMemo, useSyncExternalStore } from 'react'
import { isAppPath } from './config'

export type Route =
  | { readonly kind: 'home' }
  | { readonly kind: 'list'; readonly plural: string }
  | { readonly kind: 'new'; readonly plural: string }
  | { readonly kind: 'record'; readonly plural: string; readonly id: string }
  | { readonly kind: 'edit'; readonly plural: string; readonly id: string }
  | { readonly kind: 'page'; readonly path: string }
  | { readonly kind: 'missing' }

// A plural or an id is a plain name. A percent sign is not in it, so `%2e%2e` and `%2f` are never read as a segment.
const NAME = /^[A-Za-z0-9_-]+$/

/** The path of the app a route is read from: `/app/orders` under `/app` is `/orders`; undefined outside the prefix. */
export function appPath(pathname: string, prefix: string): string | undefined {
  if (pathname === prefix) return '/'
  return pathname.startsWith(`${prefix}/`) ? pathname.slice(prefix.length) : undefined
}

/** `pages` are the paths of the pages the app declared (`config.pages`); they win over a resource of the same name. */
export function matchRoute(path: string, pages: readonly string[]): Route {
  if (path === '/') return { kind: 'home' }
  if (pages.includes(path)) return { kind: 'page', path }
  const [, plural, id, tail, ...more] = path.split('/')
  if (plural === undefined || !NAME.test(plural) || more.length > 0) return { kind: 'missing' }
  if (id === undefined) return { kind: 'list', plural }
  if (id === 'new' && tail === undefined) return { kind: 'new', plural }
  if (!NAME.test(id)) return { kind: 'missing' }
  if (tail === undefined) return { kind: 'record', plural, id }
  return tail === 'edit' ? { kind: 'edit', plural, id } : { kind: 'missing' }
}

// What the URL parser of a browser drops or reads as something else: a C0 control, a space, DEL and a backslash (a slash to the parser).
// eslint-disable-next-line no-control-regex -- the control characters are what this pattern refuses
const FORBIDDEN = /[\u0000- \u007f\\]/
const PLACEHOLDER = 'http://z0.invalid'
// A `.` or `..` segment of a path, plain or with its dots percent-encoded (`%2e`): the parser reads it as a step up, and what it leaves behind
// (`/a/..//evil`) can be `//evil`, an address that leaves the site.
const DOT_SEGMENT = /(?:^|\/)(?:\.|%2e){1,2}(?=\/|$)/i

/**
 * The address of `to`, a path of the app (`/orders/42`), behind the prefix; undefined when it is not one or when the prefix is not a clean
 * path of the application (an empty prefix would let `//host` through). A `//host`, a scheme, a control character and a dot segment, plain or
 * percent-encoded, are refused before the URL is read, so a path from a config, a menu or a record can never take the person to another place.
 */
export function toHref(prefix: string, to: string): string | undefined {
  if (!isAppPath(prefix) || !to.startsWith('/') || to.startsWith('//') || FORBIDDEN.test(to)) return undefined
  const [path = ''] = to.split(/[?#]/, 1)
  if (DOT_SEGMENT.test(path)) return undefined
  const url = new URL(prefix + to, PLACEHOLDER)
  if (url.origin !== PLACEHOLDER || appPath(url.pathname, prefix) === undefined) return undefined
  return url.pathname + url.search + url.hash
}

/** The prefix of the app (`config.prefix`), for the links under it. */
export const PrefixContext = createContext('')

const listeners = new Set<() => void>()

function subscribe(listener: () => void): () => void {
  listeners.add(listener)
  window.addEventListener('popstate', listener)
  return () => {
    listeners.delete(listener)
    window.removeEventListener('popstate', listener)
  }
}

/** One step of the browser's history: its name, which no other step of this page has, and what a screen noted beside its address. */
export interface Step {
  readonly name: string
  readonly note?: unknown
}

// The browser keeps the state of a step for as long as the tab lives, a load of the page included. The first step of a page has none.
const FIRST: Step = { name: '' }

function readStep(state: unknown): Step {
  return typeof state === 'object' && state !== null && 'name' in state && typeof state.name === 'string' ? { name: state.name, ...('note' in state ? { note: state.note } : {}) } : FIRST
}

interface Going {
  /** The entry the history is on gets the address, and there is no new one. */
  readonly replace?: boolean
  readonly note?: unknown
  /** The step this one goes back to, with its note: the screen is as it was left there. */
  readonly step?: Step | undefined
}

const here = (): string => window.location.pathname + window.location.search

/** The step under a panel that lies over the screen, and its address. */
interface Layer {
  readonly step: string
  readonly href: string
}

/**
 * The panel that is open at a step, if one is. A panel is a step of its own, so that the back button closes it first, as a person with a phone expects;
 * what is changed in it is written into its step (List.tsx). The state of the history can be written by others, so its shape is checked.
 */
export function layerOf({ note }: Step): Layer | undefined {
  const layer = typeof note === 'object' && note !== null && 'layer' in note ? note.layer : undefined
  return typeof layer === 'object' && layer !== null && 'step' in layer && typeof layer.step === 'string' && 'href' in layer && typeof layer.href === 'string' ? { step: layer.step, href: layer.href } : undefined
}

let steps = 0
let back = false
/** Where the page is, for the moment after it has left. */
let at = { step: readStep(window.history.state), href: here() }
let closing = false
// The first listener there is, so no screen has drawn the address of before when a panel is left by the back button: what was changed in the panel
// stays, as a step after the one under it. (A listener of the panel itself would be too late: Chromium calls those of a window in the order they came.)
window.addEventListener('popstate', () => {
  back = true
  closing = false
  const left = at
  at = { step: readStep(window.history.state), href: here() }
  if (layerOf(left.step)?.step === at.step.name && left.href !== at.href) navigate(left.href)
})

/** Whether the page of now was reached by the back or the forward button: the browser then puts the scroll where it was. */
export const cameBack = (): boolean => back

/** Goes to `href`, an address `toHref` made: the history gets an entry (or, with `replace`, the one it is on) and every `useLocation` reads again. */
export function navigate(href: string, { replace = false, note, step }: Going = {}): void {
  back = false
  steps++
  // the time the page was loaded is in the name: the steps of the page before a reload are still in the history
  const state: Step = step ?? { name: `${String(performance.timeOrigin)} ${String(steps)}`, ...(note === undefined ? {} : { note }) }
  if (replace) window.history.replaceState(state, '', href)
  else window.history.pushState(state, '', href)
  at = { step: state, href: here() }
  for (const listener of listeners) listener()
}

/** The step the page is on, for a function that runs later than the render it was made in. */
export const stepNow = (): Step => readStep(window.history.state)

/** The step the page is on. */
export function useStep(): Step {
  const state = useSyncExternalStore(subscribe, () => window.history.state as unknown)
  return useMemo(() => readStep(state), [state])
}

/** The path and the query of the page now, which changes with `navigate` and with the back and forward buttons. */
export function useLocation(): string {
  return useSyncExternalStore(subscribe, here)
}

/** Opens a panel over the screen, as a step of the history, or closes the one that is open: with nothing changed in it, its step is gone again. */
export function setLayer(open: boolean): void {
  const step = stepNow()
  const layer = layerOf(step)
  if (open) navigate(here(), { note: { ...(typeof step.note === 'object' ? step.note : {}), layer: { step: step.name, href: here() } } })
  else if (layer !== undefined && here() !== layer.href) navigate(here(), { replace: true })
  else if (layer !== undefined && !closing) {
    closing = true // the way back takes a moment, and a second press must not go one further
    window.history.back()
  }
}
