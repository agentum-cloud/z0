// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The licences of the code a bundle ships, as one text: a minifier drops the notices that sit in the code, and the licences (MIT, ISC, ...) ask for them in
// every copy. Read by the build of the bundle that contrib/ui embeds (scripts/notices.mjs) and by that of an application (vite.ts); it runs in Node alone.
import { readFileSync, readdirSync } from 'node:fs'
import { join } from 'node:path'

/** The name z0 serves the text under, beside the files of the bundle. */
export const NOTICES = 'THIRD-PARTY-NOTICES.txt'

export interface Shipped {
  /** Its name and version: `react@19.3.1`. */
  readonly name: string
  readonly license: string
  readonly homepage?: string | undefined
}

const lf = (text: string): string => text.replaceAll('\r\n', '\n').trim()
const rule = (c: string): string => `${c.repeat(80)}\n`

/** The part of one package: what it is, and each of its texts. */
export function noticeOf({ name, license, homepage = '' }: Shipped, texts: readonly string[]): string {
  return `${rule('=')}Package: ${name}\nLicense: ${license}\n${homepage === '' ? '' : `Homepage: ${homepage}\n`}${texts.map((text) => `${rule('-')}${lf(text)}\n`).join('')}\n`
}

/** The parts of what is a copy in the sources of z0 UI (`src`) and no package: the parts of shadcn/ui and the font Inter. */
export function noticesOfCopies(src: string): string {
  return [
    noticeOf({ name: 'shadcn/ui@new-york-v4', license: 'MIT', homepage: 'https://ui.shadcn.com' }, [readFileSync(join(src, 'components/ui/LICENSE.txt'), 'utf8')]),
    noticeOf({ name: 'inter@5.3.0', license: 'OFL-1.1', homepage: 'https://rsms.me/inter/' }, [readFileSync(join(src, 'fonts/OFL.txt'), 'utf8')]),
  ].join('')
}

const MIT = `MIT License

Copyright (c) HOLDER

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.`

const isNotice = (name: string): boolean => /^(licen[cs]e|copying|notice)([.-]|$)/i.test(name)

/**
 * The texts of the licence and the notice files of a package, by its folder. One that ships none and declares the MIT licence has the standard text of it, held by
 * the author its package.json names; any other has none here, and whoever asks says what that means.
 */
export function textsOf(dir: string, license: string): readonly string[] {
  const files = readdirSync(dir, { withFileTypes: true })
    .filter((e) => e.isFile() && isNotice(e.name))
    .map((e) => e.name)
    .sort()
  if (files.length > 0) return files.map((file) => readFileSync(join(dir, file), 'utf8'))
  const { author } = JSON.parse(readFileSync(join(dir, 'package.json'), 'utf8')) as { author?: string | { name?: string } }
  const holder = (typeof author === 'string' ? author : (author?.name ?? '')).replace(/\s*[<(].*$/, '').trim()
  if (license !== 'MIT' || holder === '') return []
  return [`(The package ships no licence file: this is the standard text of the licence its package.json declares, held by the author it names.)\n\n${MIT.replace('HOLDER', holder)}`]
}
