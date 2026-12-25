// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The public face of the SDK, and the one entry of the package: no other file of it can be imported.
export { type ApiClient, createApiClient } from './client.ts'
export { type Draft, DraftChangedError, SentOnceError, newDraft } from './draft.ts'
export {
  type CollectionDoc,
  type Control,
  type Controls,
  type Doc,
  type FieldDoc,
  type Link,
  type Links,
  type Method,
  type RefOptions,
  type SearchValue,
  type WriteMethod,
  isWrite,
  link,
  searchHref,
} from './documents.ts'
export {
  type CallOptions,
  type Hypermedia,
  type HypermediaOptions,
  type ListOptions,
  type Listing,
  type RunOptions,
  type StoredFile,
  DEFAULT_PAGE_CAP,
  HighImpactNotConfirmedError,
  MAX_PAGES,
  UnsupportedMethodError,
  createHypermedia,
} from './hypermedia.ts'
export { NullMemberError, keepsNumbers, mergePatch, parseJson, pointer } from './json.ts'
export {
  type Challenge,
  type FieldCode,
  type FieldProblem,
  type Problem,
  type ProblemCode,
  KNOWN_CODES,
  KNOWN_FIELD_CODES,
  fieldProblems,
  parseChallenge,
} from './problem.ts'
export type { Conflict, Failure, Rejected, Result, StepUp, Success, Unauthorized } from './result.ts'
export { type Transport, type TransportOptions, ForeignHrefError, createTransport, resolveHref } from './transport.ts'
