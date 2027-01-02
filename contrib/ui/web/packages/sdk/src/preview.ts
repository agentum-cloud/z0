// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import type { Control, WriteMethod } from './documents.ts'
import type { Result } from './result.ts'

type Fields = Readonly<Record<string, unknown>>

export type PreviewInput =
  | { readonly record_id: string; readonly record?: never; readonly old?: never }
  | { readonly record: Fields; readonly record_id?: never; readonly old?: Fields }
  | { readonly record?: never; readonly record_id?: never; readonly old?: never }

export interface PreviewStep {
  readonly step_id: string
  readonly status: 'not_evaluated' | 'computed' | 'skipped' | 'ended' | 'would_call' | 'blocked' | 'waiting'
  readonly field?: string
  readonly code?: string
  readonly operationId?: string
  readonly parameters?: Fields
  readonly requestBody?: Fields
  readonly outputs?: Fields
  readonly sources?: readonly { readonly field: string; readonly reads: readonly string[] }[]
  readonly wait?: Fields
  readonly delay?: string
}

export interface FlowPreview {
  readonly version_id: string
  readonly at: string
  readonly trigger: 'matched' | 'not_matched' | 'assumed' | 'unknown'
  readonly source?: 'current' | 'sample'
  readonly old?: 'sample'
  readonly complete: boolean
  readonly effects_sent: 0
  readonly steps: readonly PreviewStep[]
  readonly code?: string
  readonly field?: string
}

declare module './hypermedia.ts' {
  interface Hypermedia {
    /** Try a saved flow as the caller, without sending any step. */
    previewFlow: (control: Control<WriteMethod>, input: PreviewInput, options?: CallOptions) => Promise<Result<FlowPreview>>
  }
}
