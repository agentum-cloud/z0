// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// A change in a JSON text that leaves the bytes of everything else as they are: how a number is spelled (`1.00`), the escapes, the white space.
import { canonicalJson, isRecord, parseJson, pointer } from './json.ts'

interface Span { readonly start: number; readonly end: number; readonly key?: { start: number; end: number } }

/** Where each value of a JSON text is, by its JSON Pointer. A text that has a member twice throws. */
export function spansOf(text: string): ReadonlyMap<string, Span> {
  const tokens = text.matchAll(/"(?:[^"\\]|\\.)*"|[{}[\]]|[^\s,:"{}[\]]+/g)
  const next = () => {
    const token = tokens.next()
    if (token.done) throw new SyntaxError()
    return token.value
  }
  const spans = new Map<string, Span>()
  function scan(token: RegExpExecArray, at: string, depth: number, key?: RegExpExecArray) {
    if (depth > 48) throw new RangeError()
    let last = token
    if (token[0] === '{') {
      const keys = new Set<string>()
      for (last = next(); last[0] !== '}'; last = next()) {
        const name: unknown = JSON.parse(last[0])
        if (typeof name !== 'string' || keys.has(name)) throw new SyntaxError()
        keys.add(name)
        scan(next(), at + pointer(name), depth + 1, last)
      }
    } else if (token[0] === '[') {
      let i = 0
      for (last = next(); last[0] !== ']'; last = next()) scan(last, at + '/' + String(i++), depth + 1)
    }
    spans.set(at, { start: token.index, end: last.index + last[0].length, ...(key && { key: { start: key.index, end: key.index + key[0].length } }) })
  }
  scan(next(), '', 0)
  return spans
}

export function spliced(text: string, patches: readonly (Span & { readonly text: string })[]): string {
  let result = ''
  let pos = 0
  for (const patch of patches.toSorted((a, b) => a.start - b.start)) {
    result += text.slice(pos, patch.start) + patch.text
    pos = patch.end
  }
  return result + text.slice(pos)
}

const spanAt = (text: string, at: string) => {
  try {
    return spansOf(text).get(at)
  } catch {
    return
  }
}
/** The value at a JSON Pointer of a JSON text, as it is written there; undefined where there is none. */
export function jsonAt(text: string, at: string): string | undefined {
  const span = spanAt(text, at)
  return span && text.slice(span.start, span.end)
}
/** The text with another one in the place of that value, as it is given. */
export function putJsonAt(text: string, at: string, value: string): string | undefined {
  const span = spanAt(text, at)
  return span && spliced(text, [{ ...span, text: value }])
}

const same = (a: unknown, b: unknown) => canonicalJson(a) === canonicalJson(b)

/**
 * The text of a definition that says what `definition` does: what the text before says alike keeps its bytes, wherever its step stands now. A step is known by its `stepId`.
 * The text before is JSON with no member twice, or this throws.
 */
export function rewriteFlow(text: string, definition: unknown): string {
  const spans = spansOf(text)
  const isPretty = text.includes('\n')
  const kept = (at: string) => { const span = spans.get(at); return span === undefined ? '' : text.slice(span.start, span.end) }
  const held = (open: string, close: string, items: readonly string[], depth: number) =>
    items.length === 0 ? open + close : isPretty ? `${open}\n${items.map(item => '  '.repeat(depth + 1) + item).join(',\n')}\n${'  '.repeat(depth)}${close}` : open + items.join(',') + close
  const fresh = (value: unknown, depth: number) => isPretty ? JSON.stringify(value, null, 2).replaceAll('\n', '\n' + '  '.repeat(depth)) : JSON.stringify(value)
  /** The value with these of its parts written anew, each in its place. */
  const inPlace = (at: string, parts: readonly (readonly [string, string])[]) => {
    const start = spans.get(at)?.start ?? 0
    return spliced(kept(at), parts.flatMap(([of, written]) => { const span = spans.get(of); return span === undefined ? [] : [{ start: span.start - start, end: span.end - start, text: written }] }))
  }
  const write = (was: unknown, at: string, is: unknown, depth: number): string => {
    if (was === undefined) return fresh(is, depth)
    if (same(was, is)) return kept(at)
    if (isRecord(was) && isRecord(is)) {
      const names = Object.keys(is).filter(name => is[name] !== undefined)
      const one = (name: string) => write(was[name], at + pointer(name), is[name], depth + 1)
      if (names.join('\n') === Object.keys(was).join('\n')) return inPlace(at, names.map(name => [at + pointer(name), one(name)]))
      return held('{', '}', names.map(name => {
        const span = spans.get(at + pointer(name))
        const key = span?.key ? text.slice(span.key.start, span.start) : JSON.stringify(name) + (isPretty ? ': ' : ':')
        return key + one(name)
      }), depth)
    }
    if (Array.isArray(was) && Array.isArray(is)) {
      const before: readonly unknown[] = was
      const free = new Set(before.keys())
      const from = is.map((one: unknown, i) => {
        const id = isRecord(one) ? one.stepId : undefined
        const found = [...free].find(k => { const other = before[k]; return id === undefined ? same(other, one) : isRecord(other) && other.stepId === id }) ?? (is.length === before.length && free.has(i) && id === undefined ? i : undefined)
        if (found !== undefined) free.delete(found)
        return found
      })
      const items = is.map((one: unknown, i) => { const k = from[i]; return k === undefined ? fresh(one, depth + 1) : write(before[k], at + '/' + String(k), one, depth + 1) })
      return is.length === before.length && from.every((k, i) => k === i) ? inPlace(at, items.map((item, i) => [at + '/' + String(i), item])) : held('[', ']', items, depth)
    }
    return fresh(is, depth)
  }
  const old = spans.get('') ?? { start: 0, end: text.length }
  return text.slice(0, old.start) + write(parseJson(text), '', definition, 0) + text.slice(old.end)
}
