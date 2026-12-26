// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// scripts/icons.mjs: writes ../lucide, the drawings of every icon of Lucide by its names, which the Go module embeds and gives a page those of that the
// application uses (ui.Icon), and their licence. They are read from the package lucide-react of the lockfile; `--check` writes nothing, and exits 1 when what
// is there is another (after a new release of it: run this, and look at the menu).
//
// icons.txt.gz is one line for each icon: its name and the other names it has, with a space between, a tab, and the `d` of one <path>. A drawing of Lucide is a
// few shapes with one stroke and no fill, so they are written as one path: what reaches a page is then a text of path commands and numbers, and no markup.
import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { gunzipSync, gzipSync } from 'node:zlib'
import icons from 'lucide-react/dynamicIconImports.mjs'

const lucide = new URL('../../lucide/', import.meta.url)
const NUMBER = String.raw`[+-]?(?:\d+\.?\d*|\.\d+)`
const MOVE = new RegExp(String.raw`^m\s*(${NUMBER})[\s,]*(${NUMBER})[\s,]*(.*)$`)

/** A path that follows another: a relative first move is one from the point 0 0 where it stands alone, and what follows it with no letter is a relative line. */
function follows(d) {
  const [, x, y, rest] = MOVE.exec(d.trim()) ?? []
  return rest === undefined ? d.trim() : `M${x} ${y}${/^[a-z]/i.test(rest) || rest === '' ? '' : 'l'}${rest}`
}
const ellipse = (cx, cy, rx, ry) => `M${cx - rx} ${cy}a${rx} ${ry} 0 1 0 ${2 * rx} 0a${rx} ${ry} 0 1 0 ${-2 * rx} 0`
function rectangle({ x, y, width, height, rx, ry }) {
  const [w, h] = [Number(width), Number(height)]
  const [a, b] = [Math.min(Number(rx ?? ry ?? 0), w / 2), Math.min(Number(ry ?? rx ?? 0), h / 2)]
  const corner = (dx, dy) => (a === 0 || b === 0 ? '' : `a${a} ${b} 0 0 1 ${dx} ${dy}`)
  return `M${Number(x) + a} ${y}h${w - 2 * a}${corner(a, b)}v${h - 2 * b}${corner(-a, b)}h${2 * a - w}${corner(-a, -b)}v${2 * b - h}${corner(a, -b)}z`
}

/** The shapes there are, each as a path. One that is filled is a dot so small that its stroke fills it. */
const SHAPES = {
  path: ({ d }) => follows(d),
  rect: rectangle,
  circle: ({ cx, cy, r }) => ellipse(Number(cx), Number(cy), Number(r), Number(r)),
  ellipse: ({ cx, cy, rx, ry }) => ellipse(Number(cx), Number(cy), Number(rx), Number(ry)),
  line: ({ x1, y1, x2, y2 }) => `M${x1} ${y1}L${x2} ${y2}`,
  polyline: ({ points }) => `M${points}`,
  polygon: ({ points }) => `M${points}z`,
}
const KNOWN = new Set(['key', 'd', 'x', 'y', 'width', 'height', 'rx', 'ry', 'cx', 'cy', 'r', 'x1', 'y1', 'x2', 'y2', 'points'])

function drawingOf(name, node) {
  const d = node
    .map(([tag, attributes]) => {
      const { fill, ...others } = attributes
      const more = Object.keys(others).filter((one) => !KNOWN.has(one))
      if (!Object.hasOwn(SHAPES, tag) || more.length > 0 || (fill !== undefined && !(tag === 'circle' && Number(attributes.r) <= 1))) throw new Error(`${name}: a <${tag}> with ${JSON.stringify(attributes)} is no shape this script knows`)
      return SHAPES[tag](attributes)
    })
    .join('')
  if (!/^M[MmLlHhVvCcSsQqTtAaZz\d\s.,-]+$/.test(d)) throw new Error(`${name}: ${d} is no path`)
  return d.replaceAll(/\s+/g, ' ').replaceAll(/\d+\.\d{4,}/g, (n) => String(Number(Number(n).toFixed(3))))
}

const names = new Map()
const drawings = new Map()
for (const [name, load] of Object.entries(icons)) {
  const { __iconData: icon } = await load()
  names.set(icon.name, [...(names.get(icon.name) ?? []), name])
  drawings.set(icon.name, icon.node)
}
const text = [...drawings]
  .sort(([a], [b]) => (a < b ? -1 : 1))
  .map(([name, node]) => `${[name, ...(names.get(name) ?? []).filter((one) => one !== name).sort()].join(' ')}\t${drawingOf(name, node)}\n`)
  .join('')
const licence = readFileSync(new URL('LICENSE', import.meta.resolve('lucide-react/dynamicIconImports.mjs')), 'utf8').replaceAll('\r\n', '\n')

const [file, licenceFile] = [new URL('icons.txt.gz', lucide), new URL('LICENSE', lucide)]
if (process.argv.includes('--check')) {
  const same = existsSync(file) && existsSync(licenceFile) && gunzipSync(readFileSync(file)).toString() === text && readFileSync(licenceFile, 'utf8') === licence
  if (!same) {
    console.error('scripts/icons.mjs: contrib/ui/lucide is not what lucide-react holds: run node scripts/icons.mjs, and commit it')
    process.exit(1)
  }
} else {
  mkdirSync(fileURLToPath(lucide), { recursive: true })
  writeFileSync(file, gzipSync(text, { level: 9 }))
  writeFileSync(licenceFile, licence)
}
