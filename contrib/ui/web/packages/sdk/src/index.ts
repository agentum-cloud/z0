// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The public face of the SDK, and the one entry of the package: no other file of it can be imported.
export { type ApiClient, createApiClient } from './client.ts'
export { expressionCapability, previewNumber, type ExpressionCapability, type NumberPreview } from './expression.ts'
export { type Draft, DraftChangedError, SentOnceError, newDraft } from './draft.ts'
export {
  type Approvable,
  type CollectionDoc,
  type Control,
  type Controls,
  type Doc,
  type FieldDoc,
  type Link,
  type Links,
  type Method,
  type RefOptions,
  type RefusedStep,
  type SearchValue,
  type WriteMethod,
  isWrite,
  link,
  searchHref,
} from './documents.ts'
export {
  type BatchOperation,
  type BatchOptions,
  type BatchResult,
  type CallOptions,
  type GetOptions,
  type Hypermedia,
  type HypermediaOptions,
  type ListOptions,
  type Listing,
  type PermissionAnswer,
  type PermissionTrial,
  type RunOptions,
  type StoredFile,
  type ValueAnswer,
  type ValueTrial,
  DEFAULT_PAGE_CAP,
  HighImpactNotConfirmedError,
  MAX_PAGES,
  UnsupportedMethodError,
  createHypermedia,
} from './hypermedia.ts'
export { NullMemberError, canonicalJson, keepsNumbers, mergePatch, parseJson, pointer } from './json.ts'
export {
  type Challenge,
  type FieldCode,
  type FieldProblem,
  type Near,
  type Problem,
  type ProblemCode,
  KNOWN_CODES,
  KNOWN_FIELD_CODES,
  fieldProblems,
  parseChallenge,
} from './problem.ts'
export { type Conflict, type Failure, type Rejected, type Result, type StepUp, type Success, type Unauthorized, wasNotDone } from './result.ts'
export { type Transport, type TransportOptions, ForeignHrefError, createTransport, resolveHref } from './transport.ts'
export type { FlowPreview, PreviewInput, PreviewStep } from './preview.ts'
export { type ScopeDescription, scopeDescriptions } from './scopes.ts'
export { computeFields, type ComputeStep, type ComputeCell } from './compute.ts'
export { inspectCondition, type ReadSite } from './condition.ts'
export { type FlowDraft, type FlowReference, readFlow } from './references.ts'
export { jsonAt, putJsonAt, rewriteFlow } from './rewrite.ts'
export { type Branch, type BranchStep, type FlowPart, type FlowStep, readBranches, writeBranches } from './branches.ts'
