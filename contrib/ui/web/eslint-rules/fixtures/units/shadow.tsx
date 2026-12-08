// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import type { ReactNode } from 'react'
import { cn } from '../lib/cn'

// Shadowed names: none of these is the platform's global.
interface Fetcher { fetch: (key: string) => string }
export function useLoader(loader: Fetcher, key: string): string {
  const fetch = loader.fetch
  return fetch(key)
}
export function Panel({ style, window, children }: { style: 'plain' | 'card'; window: { title: string }; children: ReactNode }) {
  const localStorage = new Map<string, string>()
  localStorage.set('k', window.title)
  return <section className={cn(style === 'card' && 'rounded-md border')}>{children}</section>
}
export function Card({ style }: { style: 'plain' | 'card' }) {
  return <Panel style={style} window={{ title: 'x' }}>{null}</Panel>
}
export function copyText(text: string): Promise<void> {
  return navigator.clipboard.writeText(text)
}
export function scrollTop(): void {
  window.scrollTo({ top: 0, behavior: window.matchMedia('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth' })
}
export function currentPath(): string {
  return window.location.pathname
}
export function lang(): string {
  return document.documentElement.lang || navigator.language
}
export type Socket = WebSocket | null
export const api = { fetch: (k: string) => k }
export function viaApi(): string { return api.fetch('x') }
