// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Every document of JSON that the repository ships and somebody wrote: the tests of the words read the rules and the flows in them.
import { readFileSync, readdirSync } from 'node:fs'
import { join } from 'node:path'
import { parseJson } from '../sdk'

const ROOT = new URL('../../../../../', import.meta.url).pathname

/** Every file of JSON of a folder that is written, not made. */
function files(folder: string): string[] {
  return readdirSync(join(ROOT, folder), { withFileTypes: true }).flatMap((entry) => {
    if (['node_modules', 'dist', '__fixtures__', '.git'].includes(entry.name)) return []
    const path = join(folder, entry.name)
    return entry.isDirectory() ? files(path) : entry.name.endsWith('.json') && !entry.name.includes('schema') && !entry.name.includes('openapi') ? [path] : []
  })
}

export const documents = ['internal', 'examples', 'contrib', 'docs'].flatMap(files).map((file) => ({ file, value: parseJson(readFileSync(join(ROOT, file), 'utf8')) }))
