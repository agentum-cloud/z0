// The client of `application/vnd.z0+json` (docs/hypermedia.md): it follows links and runs controls, and builds no URL of its own.
import type { Draft } from './draft'
import { type CollectionDoc, type Control, type Controls, type Doc, type FieldDoc, type WriteMethod, link } from './documents'
import { type Result, failure, success } from './result'
import { type Transport, resolveHref } from './transport'

const MEDIA_TYPE = 'application/vnd.z0+json'

/** Pages `list` reads at most when the caller does not say. */
export const DEFAULT_PAGE_CAP = 20

export interface CallOptions {
  readonly signal?: AbortSignal
}

export interface ListOptions extends CallOptions {
  /** The most pages to read; the answer holds `more` when there were more. */
  readonly pages?: number
}

export interface Listing<R extends object = object> {
  readonly items: readonly Doc<R>[]
  readonly fields: readonly FieldDoc[]
  /** The controls of the first page: `create`, `search`. */
  readonly controls: Controls
  readonly pages: number
  /** The `next` link of the last page read, when the cap stopped the read before the end. */
  readonly more?: string
}

export interface Hypermedia {
  /** GET a document: the entry, a record or a collection page. `href` is a path the service gave. */
  get: <R extends object = object>(href: string, options?: CallOptions) => Promise<Result<Doc<R>>>
  /** GET a collection and follow `next` until the end or the page cap. */
  list: <R extends object = object>(href: string, options?: ListOptions) => Promise<Result<Listing<R>>>
  /**
   * Run a write control: its method to its href, `Content-Type` of its `type`, every header it lists (`If-Match` of the version the
   * document it came from showed) and the `Idempotency-Key` of the draft. A body is JSON; `undefined` sends none.
   */
  run: <R extends object = object>(control: Control<WriteMethod>, body: unknown, draft: Draft, options?: CallOptions) => Promise<Result<Doc<R>>>
}

export function createHypermedia(transport: Transport): Hypermedia {
  async function call(method: string, href: string, headers: Record<string, string>, body: string | undefined, options: CallOptions): Promise<Result<unknown>> {
    const init: RequestInit = { method, headers, credentials: 'same-origin' }
    if (body !== undefined) init.body = body
    if (options.signal !== undefined) init.signal = options.signal
    const response = await transport.fetch(resolveHref(transport.baseUrl, href), init)
    const text = await response.text()
    if (!response.ok) return failure(response, text)
    if (text === '') return success(response, undefined)
    try {
      // The boundary: the answer is trusted for its shape as the server's documents are (docs/hypermedia.md section 2, rule 1).
      return success(response, JSON.parse(text) as unknown)
    } catch {
      return failure(response, '') // a success that is no JSON: `unreadable`
    }
  }

  const get: Hypermedia['get'] = async <R extends object>(href: string, options: CallOptions = {}) =>
    (await call('GET', href, { Accept: MEDIA_TYPE }, undefined, options)) as Result<Doc<R>>

  const list: Hypermedia['list'] = async <R extends object>(href: string, options: ListOptions = {}): Promise<Result<Listing<R>>> => {
    const cap = options.pages ?? DEFAULT_PAGE_CAP
    const items: Doc<R>[] = []
    let fields: readonly FieldDoc[] = []
    let controls: Controls = {}
    let next: string | undefined = href
    let pages = 0
    while (next !== undefined && pages < cap) {
      const page: Result<CollectionDoc<R>> = (await call('GET', next, { Accept: MEDIA_TYPE }, undefined, options)) as Result<CollectionDoc<R>>
      if (!page.ok) return page
      if (pages === 0) {
        fields = page.data._fields ?? []
        controls = page.data._controls ?? {}
      }
      items.push(...page.data._items)
      next = link(page.data, 'next')
      pages++
    }
    return { ok: true, status: 200, replayed: false, data: { items, fields, controls, pages, ...(next === undefined ? {} : { more: next }) } }
  }

  const run: Hypermedia['run'] = async <R extends object>(control: Control<WriteMethod>, body: unknown, draft: Draft, options: CallOptions = {}) => {
    const text = body === undefined ? undefined : JSON.stringify(body)
    draft.bind(`${control.method} ${control.href} ${text ?? ''}`)
    const headers: Record<string, string> = { Accept: MEDIA_TYPE, 'Idempotency-Key': draft.key }
    if (text !== undefined && control.type !== undefined) headers['Content-Type'] = control.type
    return (await call(control.method, control.href, { ...headers, ...control.headers }, text, options)) as Result<Doc<R>>
  }

  return { get, list, run }
}
