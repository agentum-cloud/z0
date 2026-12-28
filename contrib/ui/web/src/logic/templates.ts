// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The catalogue tells the page what to ask. The service expands the answers and saves both the table and the choice.
import type { Hypermedia, Result } from '../sdk'
import { useLoad } from './load'

export const TEMPLATES = ['owners', 'own', 'read-own', 'read', 'together'] as const
export type Template = (typeof TEMPLATES)[number]
export interface People {
  readonly resource: string
  readonly edge: string
  readonly only?: { readonly field: string; readonly value: string }
}
export interface Answer {
  readonly byOthers?: boolean
  readonly open?: boolean
}
export interface Choice {
  readonly template: Template
  readonly everybody?: People
  readonly owners?: People
  readonly answers: Readonly<Record<string, Answer>>
  readonly openParts: readonly string[]
}

interface Question {
  readonly still?: readonly string[]
  readonly templates?: readonly string[]
}
export interface Step {
  readonly name: string
  readonly state?: string
  readonly takes?: readonly { name: string; label?: string }[]
  readonly by?: Question
  readonly changes_after?: Question
}
export interface Whole {
  readonly edge: string
  readonly whole: string
  readonly states: readonly string[]
  readonly within?: readonly string[]
  readonly changes_after?: Question
  readonly keeper?: { input: string; value: unknown; when: unknown }
}
export interface View {
  readonly resource: string
  readonly templates: readonly { name: string }[]
  readonly left_out?: { step?: string; why?: string }
  readonly people?: { lists: readonly { resource: string; edge: string; only: readonly { field: string; values: readonly string[] }[] }[] }
  readonly steps: readonly Step[]
  readonly parts: readonly Whole[]
}

async function readTemplates(hm: Hypermedia, path: string, signal: AbortSignal): Promise<Result<View>> {
  const result = await hm.json(path, { signal })
  if (!result.ok) return result
  const view = result.data as View | null
  if (view?.resource !== new URLSearchParams(path.split('?')[1]).get('resource') || !Array.isArray(view.templates) || !Array.isArray(view.steps) || !Array.isArray(view.parts)) throw new Error('templates')
  return { ...result, data: view }
}

export function useTemplates(resource: string) {
  return useLoad(`/catalogue.json?${new URLSearchParams({ resource, view: 'templates' }).toString()}`, readTemplates)
}

export const staysOpen = (view: View, question: Question | undefined): readonly Step[] => view.steps.filter(({ name }) => question?.still?.includes(name))
export const mayBeOthers = (step: Step, template: Template): boolean => step.by?.templates?.includes(template) === true

/** Send only the answers asked for, even after somebody goes back and chooses another rule. */
export function answersTo(view: View, { template, everybody, owners, answers, openParts }: Choice) {
  const steps = Object.fromEntries(view.steps.map((step) => {
    const answer = answers[step.name]
    return [step.name, {
      ...(mayBeOthers(step, template) && answer?.byOthers === true ? { by: 'somebody_else' } : {}),
      ...(step.changes_after === undefined ? {} : { changes_after: answer?.open === true }),
    }]
  }))
  const parts = Object.fromEntries(view.parts.filter((one) => one.changes_after !== undefined).map(({ edge }) => [edge, { changes_after: openParts.includes(edge) }]))
  return { template: { name: template, everybody, owners, steps, parts } }
}
