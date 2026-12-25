// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The public face of `@agentum-cloud/z0-ui`: what a page of an application is made of. Each name is a promise (docs/stability.md), so they are few and named one
// by one; the names of the SDK that are not here come from `@agentum-cloud/z0-sdk`.
export { Heading } from './components/heading'
export { Notice } from './components/notice'
export { ProblemScreen } from './components/problem'
export { Button } from './components/ui/button'
export { Skeleton } from './components/ui/skeleton'
export { useHypermedia as useClient } from './logic/client'
export { type Item, type Items, useList, useRecord } from './logic/items'
export type { Loaded } from './logic/load'
export { Link, RecordActions, RecordDetails, RecordForm, type RecordFormProps, RecordList, RecordValue } from './parts'
export type { Doc, FieldDoc, Hypermedia, Problem } from './sdk'
export { type Pages, start } from './start'
