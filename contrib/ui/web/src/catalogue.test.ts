// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The catalogue holds texts that stand alone, and none that is a piece of another: nothing of this interface puts a text together of parts, so that a rule or a flow is drawn and
// never told. And it holds no text that nothing asks for.
import { readFileSync, readdirSync } from 'node:fs'
import { join } from 'node:path'
import { describe, expect, it } from 'vitest'
import en from './locales/en.json'

const keys = Object.keys(en)
const texts = new Map(Object.entries(en))

const filesIn = (folder: string): readonly string[] =>
  readdirSync(folder, { withFileTypes: true }).flatMap((one) => (one.isDirectory() ? filesIn(join(folder, one.name)) : /\.tsx?$/.test(one.name) && !/\.test\.tsx?$/.test(one.name) ? [join(folder, one.name)] : []))
const source = filesIn('src').map((file) => readFileSync(file, 'utf8')).join('\n')

/** A text that only makes sense behind, before or between others. */
const isPiece = (text: string): boolean => /^[\s,;.)]|[\s,;(]$/.test(text) || /^(and|or|but|nor|that|which|while|with|of|by|is|are|was|were|a|an|the)$/i.test(text.trim())
/** What a text says with its names and values taken away: a text of these alone joins what others say. */
const isJoint = (text: string): boolean => /^[\s\p{P}]*(and|or|whose|that|who|where)[\s\p{P}]*$/iu.test(text.replace(/\{\w+\}/g, '')) && text.includes('{')

/**
 * What stands behind the dot of a key that a template makes whole, by its area: every such key is named here, for a template tells nothing of it. An area whose every key is made so
 * has no list.
 */
const MADE: Readonly<Record<string, readonly string[] | 'all'>> = {
  actor: ['app-start', 'me-start', 'flow-start', 'unseen-start', 'unseen-other-start', 'unseen-more-start', 'unseen-thing-start'], client: ['public', 'server', 'native', 'public-help', 'server-help', 'native-help'], mcp: ['access', 'idle', 'absolute'], trial: ['true', 'false', 'unknown', 'invalid'],
  action: ['delete', 'restore', 'erase'], amr: 'all', approval: ['approve', 'reject'], box: ['all', 'any', 'none'], cell: ['all-of', 'any-of', 'none-of', 'who', 'may', 'does', 'when', 'own', 'not-own', 'own-made', 'not-own-made'], check: ['required-choice', 'type-int', 'type-decimal', 'type-email', 'type-phone', 'type-url', 'type-domain', 'type-ip', 'type-cidr', 'type-date', 'type-time', 'type-bool', 'type-ref', 'type-file', 'type-string', 'type-text', 'type-json', 'type-duration', 'json-line', 'json-twice', 'json-null', 'too-short', 'too-long', 'digits-after', 'digits-before', 'not-in-enum', 'unique-conflict', 'unknown-reference', 'file-unavailable', 'forbidden-character', 'immutable'], choice: ['everybody', 'owner', 'everybody-all', 'owner-all', 'everybody-list', 'owner-list'],
  expr: ['definition', 'sample', 'runtime'], flow: ['count', 'failed', 'ids', 'first', 'gave', 'code', 'row', 'not-yet', 'no-more', 'starts-create', 'starts-update', 'starts-patch', 'starts-delete', 'starts-restore'], form: ['mine', 'theirs'], key: ['revoked', 'unused', 'revoked-hint', 'unused-hint'], line: ['allow', 'deny', 'yes', 'alone', 'also', 'allow-what', 'deny-what', 'alone-what', 'also-what', 'any-what', 'who-all', 'who-some', 'who-flow', 'who-owners', 'who-list'], once: ['copy', 'copied', 'refused'], parts: ['kept', 'open', 'unsure', 'closed'], people: ['owners', 'others', 'unsure', 'closed'], read: 'all', review: ['allowed', 'denied', 'unknown'],
  rule: ['unread', 'unsure', 'unread-version', 'now', 'after', 'not-yet', 'no-more'], sign: 'all', slot: 'all', trail: ['delete', 'restore', 'erase'], try: ['maker', 'changer'], way: 'all', words: ['hours', 'minutes', 'seconds'],
}
/** The keys that a template of the source can make of what it says itself: `run.why-${code}`. */
const made = [...source.matchAll(/`((?:[\w.-]|\$\{(?:[^{}`]|`[^`]*`|\{[^{}]*\})*\})+)`/g)].flatMap(([, text = '']) => {
  const parts = text.split(/\$\{(?:[^{}`]|`[^`]*`|\{[^{}]*\})*\}/)
  // (one whose keys are named above makes those alone)
  const [area = '', begins = ''] = (parts[0] ?? '').split('.')
  const listed: readonly string[] | 'all' = MADE[area] ?? []
  if (begins !== '' && listed !== 'all' && listed.some((name) => name.startsWith(begins))) return []
  return parts.length > 1 && /\.[\w-]/.test(parts.join('\0')) ? [new RegExp(`^${parts.map((part) => part.replaceAll('.', '\\.')).join('[\\w.-]*')}$`)] : []
})
const named = new Set([...source.matchAll(/'([a-z][\w-]*(?:\.[\w-]+)+)'/g)].map(([, key]) => key))
const isMade = (key: string): boolean => { const [area = '', ...name] = key.split('.'); const of = MADE[area]; return of === 'all' || of?.includes(name.join('.')) === true }
const isUsed = (key: string): boolean => [key, key.replace(/_(one|other)$/, '')].some((one) => named.has(one) || isMade(one) || made.some((of) => of.test(one)))

describe('the catalogue', () => {
  it('has no text that is a piece of another', () => {
    // (the words that somebody gives to their AI end where they go on writing)
    expect([...texts].filter(([key, text]) => key !== 'choice.ai-text' && (isPiece(text) || isJoint(text)))).toEqual([])
  })

  it('tells a piece when it sees one', () => {
    for (const text of [' whose {what}', ', and {what}', 'and', '{before} or {last}', 'either ', 'whose {what}']) expect(isPiece(text) || isJoint(text)).toBe(true)
    for (const text of ['Any of these', '{field} before', '“{step}” went through', 'Yes']) expect(isPiece(text) || isJoint(text)).toBe(false)
  })

  it('has no text that nothing asks for', () => {
    expect(keys.filter((key) => !isUsed(key))).toEqual([])
  })

  it('has every text that the source names', () => {
    const areas = new Set(keys.map((key) => key.split('.')[0]))
    const isThere = (key: string) => texts.has(key) || texts.has(`${key}_other`)
    const asked = [...source.matchAll(/\bt\(\s*'([^']+)'/g)].map(([, key = '']) => key)
    expect(asked.filter((key) => /^[a-z]+\.\w/.test(key) && areas.has(key.split('.')[0] ?? '') && !isThere(key))).toEqual([])
  })

  it('has no name in the source of what puts texts together', () => {
    // (the whole of a rule or of a flow is drawn by components/drawn.tsx, from the tree of logic/words.ts; a comment may say what a sentence is)
    const code = source.replaceAll(/\/\*[\s\S]*?\*\/|(?<![:'"`])\/\/.*$/gm, '')
    expect([...new Set(code.match(/\b\w*(?:sentence|phrase)\w*\b/gi))]).toEqual([])
  })
})
