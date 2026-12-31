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
  /** With no `id` the query says which it is. */
  | { readonly kind: 'try'; readonly plural: string; readonly id?: string }
  | { readonly kind: 'page'; readonly path: string }
  | { readonly kind: 'missing' }
  /** A page of the application that is not this person's: the server says so of the address that was asked for. */
  | { readonly kind: 'refused' }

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
  if (id === 'try' && tail === undefined) return { kind: 'try', plural }
  if (!NAME.test(id)) return { kind: 'missing' }
  if (tail === undefined) return { kind: 'record', plural, id }
  return tail === 'edit' || tail === 'try' ? { kind: tail, plural, id } : { kind: 'missing' }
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

/** What keeps the page while something was typed in it, and the step it is on. */
interface Guard {
  /** Whether something would be lost now. */
  readonly holds: () => boolean
  /** Asks the person, and calls `go` when they want to leave all the same. */
  readonly ask: (go: () => void) => void
}

/** The guard, with the step it stands on as the browser has it. */
let guard: (Guard & { readonly state: unknown; readonly href: string }) | undefined
/** What is asked once a step of the browser that would have left the guarded page is taken back. Until then the page is still where it was. */
let undoing: { readonly state: unknown; readonly href: string; readonly then: () => void } | undefined

const here = (): string => undoing?.href ?? window.location.pathname + window.location.search
const stateHere = (): unknown => (undoing === undefined ? (window.history.state as unknown) : undoing.state)

/** How many steps of this app are before a step, in the tab: it is in the state of each, and one the browser made itself (an address that was typed) has none. */
const placeOf = (state: unknown): number => (typeof state === 'object' && state !== null && 'place' in state && typeof state.place === 'number' ? state.place : 0)

/** Asks before the page is left, by a link of the app or by the back button, for as long as something would be lost. Gives the function that stops it. */
export function guardLeaving(asked: Guard): () => void {
  const mine = { ...asked, state: stateHere(), href: here() }
  guard = mine
  return () => {
    if (guard === mine) guard = undefined
  }
}

/** Runs `go`, which takes away what the person typed, or asks them first. */
export function leave(go: () => void): void {
  if (guard?.holds() === true) guard.ask(go)
  else go()
}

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

/** The step that is on its way was made by the app: a save leads back to where the edit was opened, a panel that closes takes its step away. */
let own = false
const go = (far: number): void => {
  own = true
  window.history.go(far)
}
const heard = new Set<() => void>()

/** Tells of each step the person makes with the back and the forward button, and of none that the app makes. Gives the function that stops it. */
export function onPersonsStep(listener: () => void): () => void {
  heard.add(listener)
  return () => {
    heard.delete(listener)
  }
}

let steps = 0
let back = false
/** Where the page is, for the moment after it has left. */
let at: { readonly step: Step; readonly href: string } = { step: readStep(window.history.state), href: here() }
let closing = false
// The first listener there is, so no screen has drawn the address of before when a panel is left by the back button: what was changed in the panel
// stays, as a step after the one under it. (A listener of the panel itself would be too late: Chromium calls those of a window in the order they came.)
window.addEventListener('popstate', (event) => {
  if (!own) for (const listener of heard) listener()
  own = false
  if (undoing !== undefined) {
    const { then } = undoing
    undoing = undefined
    event.stopImmediatePropagation()
    then()
    return
  }
  const far = placeOf(window.history.state) - placeOf(guard?.state)
  if (guard?.holds() === true && here() !== guard.href && far !== 0) {
    const { ask, state, href } = guard
    event.stopImmediatePropagation() // no screen hears of it: the page has not left
    undoing = {
      state,
      href,
      then: () => {
        ask(() => {
          go(far)
        })
      },
    }
    go(-far)
    return
  }
  back = true
  closing = false
  const left = at
  at = { step: readStep(window.history.state), href: here() }
  if (layerOf(left.step)?.step === at.step.name && left.href !== at.href) navigate(left.href)
})

/** Whether the page of now was reached by the back or the forward button: the browser then puts the scroll where it was. */
export const cameBack = (): boolean => back

/** Goes to `href`, an address `toHref` made: the history gets an entry (or, with `replace`, the one it is on) and every `useLocation` reads again. */
export function navigate(href: string, going: Going = {}): void {
  if (guard?.holds() === true && href !== here()) {
    guard.ask(() => {
      navigate(href, going)
    })
    return
  }
  const { replace = false, note, step } = going
  back = false
  steps++
  // the time the page was loaded is in the name: the steps of the page before a reload are still in the history
  const instead = replace || isOver() // (the page that is gone to takes the place of what lay over this one)
  const now: Step = step ?? { name: `${String(performance.timeOrigin)} ${String(steps)}`, ...(note === undefined ? {} : { note }) }
  const place = placeOf(window.history.state)
  if (instead) window.history.replaceState({ ...now, place }, '', href)
  else window.history.pushState({ ...now, place: place + 1 }, '', href)
  at = { step: now, href: here() }
  for (const listener of listeners) listener()
}

/** Goes back to the screen this one was opened from, as it was left there; with none in this tab, to `href`, in place of this one. */
export function goBack(href: string): void {
  if (placeOf(window.history.state) > 0) go(-1)
  else navigate(href, { replace: true })
}

/** The step the page is on, for a function that runs later than the render it was made in. */
export const stepNow = (): Step => readStep(stateHere())

/** The step the page is on. */
export function useStep(): Step {
  const state = useSyncExternalStore(subscribe, stateHere)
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
    go(-1)
  }
}

/** Whether the step is that of something that lies over the page, whatever the page is: the menu of a phone. */
export function isOver(): boolean {
  const state = stateHere()
  return typeof state === 'object' && state !== null && 'over' in state && state.over === true
}

/** Makes a step for what lies over the page, so that the back button closes it first. It is the step under it once more: no screen sees that there is another. */
export function goOver(): void {
  if (isOver()) return
  const state: unknown = window.history.state
  window.history.pushState({ ...(typeof state === 'object' ? state : {}), place: placeOf(state) + 1, over: true }, '')
}

/** Takes that step away again, when it was closed in another way. */
export function leaveOver(): void {
  if (!isOver() || closing) return
  closing = true
  go(-1)
}
