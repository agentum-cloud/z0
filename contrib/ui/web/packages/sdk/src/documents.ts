// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The documents of `application/vnd.z0+json` (docs/hypermedia.md). A record's own members come from the types an app generates from its
// OpenAPI document (`components['schemas']['order']`): every member but the stamps is optional there because a mask can hide it; `Doc` adds
// what the document adds.

export type Method = 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE'
export type WriteMethod = Exclude<Method, 'GET'>

export interface Link {
  readonly href: string
}

/** `item` of an entry is a list; every other relation is one link. */
export type Links = Readonly<Record<string, Link | readonly Link[]>>

/** The `options` of a `ref` field: the list the choices are in and the member of its items that is the value. */
export interface RefOptions {
  readonly href: string
  readonly value: string
  /** Of a `ref` filter: the parameter of that list that finds a choice by any part of its name. Absent, the list is only paged. */
  readonly search?: string
}

/** One entry of `_fields` (section 5), or of a `search` control's `fields` (section 6.1). */
export interface FieldDoc {
  readonly name: string
  /** One of section 5.1; a type this client does not know is shown and sent as the JSON value it has. */
  readonly type: string
  readonly required?: boolean
  readonly default?: unknown
  readonly options?: readonly (string | number | boolean)[] | RefOptions
  readonly minLength?: number
  readonly maxLength?: number
  readonly minimum?: number
  readonly maximum?: number
  /** The service writes it, the client never does: a form draws it read-only or leaves it out (section 5). */
  readonly readOnly?: boolean
  /** The client writes it and no answer shows it back (a secret). */
  readonly writeOnly?: boolean
  readonly description?: string
  readonly immutable?: boolean
  readonly strict?: boolean
  readonly precision?: number
  readonly scale?: number
  readonly accept?: readonly string[]
  readonly maxSize?: number
  readonly label?: string
  /** True on the field that names a record. */
  readonly title?: boolean
  /** Of a search field: its value is a comma list. */
  readonly list?: boolean
  readonly minItems?: number
  readonly maxItems?: number
}

interface ControlMembers {
  readonly href: string
  /** The media type of the body. */
  readonly type?: string
  /** Every header here is sent, whether or not the client knows its name (section 2, rule 3). */
  readonly headers?: Readonly<Record<string, string>>
  readonly fields?: readonly FieldDoc[]
  /** Of an action: what will happen, in the words of the application. */
  readonly description?: string
  readonly high_impact?: boolean
  /** Its route takes no `Idempotency-Key`: sent again after a lost answer, it is done again. Absent, a key makes a second try safe. */
  readonly idempotent?: false
  /** Of `patch`: the fields a patch body may name; absent when nothing limits a field. A hint, never a permission. */
  readonly writable?: readonly string[]
  readonly sets?: string
}

/**
 * A control of a document. It is a union over its method, so a `search` is `Control<'GET'>` once the method is looked at
 * (`if (control.method === 'GET')`, or `!isWrite(control)`), with no cast.
 */
export type Control<M extends Method = Method> = { readonly [K in M]: ControlMembers & { readonly method: K } }[M]

export type Controls = Readonly<Record<string, Control>>

/** A change that has no control, for others have to approve it first: an `approval_request` for its `operation`, with their votes, gives it one (section 6). */
export interface Approvable {
  /** The name its control will have. */
  readonly name: string
  /** What the `operation` of the request is. */
  readonly operation: string
  /** What it takes, for the `input` of the request; absent for one that takes nothing, and for `patch` and `update`, which take the fields of the record. */
  readonly fields?: readonly FieldDoc[]
}

/** A step of a record that its state takes and the rules refuse this caller now, as far as they may know why: it has no control (section 6). */
export interface RefusedStep {
  /** The name of the action. */
  readonly name: string
  /** The field it changes. */
  readonly sets: string
  /** The table and the row that refuse it, as the 403 names them; the row is "default" where none allows it. */
  readonly decision: string
  readonly row: string
  /** The title of that row, for a person; absent where it has none. */
  readonly row_title?: string
}

/** A record or an embedded record as a document: the resource's members, then the reserved ones. */
export type Doc<R extends object = object> = R & {
  readonly _links: Links
  readonly _fields?: readonly FieldDoc[]
  readonly _controls?: Controls
  /** Of the document of one record, never of a list: what only waits for the approval of others. */
  readonly _approvable?: readonly Approvable[]
  /** Of the document of one record, never of a list: the steps that somebody else may take. */
  readonly _refused?: readonly RefusedStep[]
  readonly _embedded?: Readonly<Record<string, Doc>>
}

/** A collection document (section 3.3). */
export interface CollectionDoc<R extends object = object> {
  readonly _links: Links
  readonly _fields?: readonly FieldDoc[]
  readonly _items: readonly Doc<R>[]
  readonly _controls?: Controls
}

/** The `href` of a relation that is one link (`self`, `next`, `collection`, an edge), or undefined. */
export function link(doc: { readonly _links: Links }, rel: string): string | undefined {
  const l = doc._links[rel]
  return l === undefined || 'length' in l ? undefined : l.href
}

export function isWrite(control: Control): control is Control<WriteMethod> {
  return control.method !== 'GET'
}

/** A value of a search field: a list is sent as a comma list (section 6.1). */
export type SearchValue = string | number | boolean | readonly (string | number | boolean)[] | undefined

/**
 * The address of a `search` control with the values the client holds: `name=value`, form-urlencoded, a field without a value left out,
 * no name twice. The result goes to `list`, which prefixes it; the control's own `href` already holds nothing but the path.
 */
export function searchHref(control: Control<'GET'>, values: Readonly<Record<string, SearchValue>>): string {
  const query = new URLSearchParams()
  for (const field of control.fields ?? []) {
    const value = values[field.name]
    if (value === undefined || (Array.isArray(value) && value.length === 0)) continue
    query.set(field.name, Array.isArray(value) ? value.join(',') : String(value))
  }
  const q = query.toString()
  return q === '' ? control.href : `${control.href}?${q}`
}
