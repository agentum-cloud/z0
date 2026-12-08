// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import rule from './no-colour-literal.js'
import { tester } from './tester.js'

const bad = [
  "'#fff'",
  "'#abcd'",
  "'#ffcc00'",
  "'#ffcc0080'",
  "'color: #FFF'",
  "'rgb(0 0 0)'",
  "'rgba(0, 0, 0, .5)'",
  "'hsl(10 20% 30%)'",
  "'hwb(10 20% 30%)'",
  "'lab(50 1 1)'",
  "'lch(50 1 1)'",
  "'oklab(0.5 0.1 0.1)'",
  "'oklch(0.5 0.1 200)'",
  "'bg-[#ff0000]'",
  "'text-[rgb(1,2,3)]'",
  '`border-[#abc] ${x}`',
]

tester().run('no-colour-literal', rule, {
  valid: [
    { code: "const a = 'bg-primary text-foreground'", filename: 'a.ts' },
    { code: "const a = 'var(--primary)'", filename: 'a.ts' },
    { code: "const a = '/orders#top'", filename: 'a.ts' },
    { code: "const a = 'colour'", filename: 'a.ts' },
    { code: "const a = 'rgbfoo'", filename: 'a.ts' },
    { code: "const a = 'Tom & #12'", filename: 'a.ts' },
    { code: "const a = '&#123;'", filename: 'a.ts' }, // an HTML entity is not a colour
    { code: "const a = '#abcxyz'", filename: 'a.ts' }, // hex digits that go on into a word
    { code: "const a = '#abcde'", filename: 'a.ts' }, // five digits are no colour
    { code: 'const a = <div className="p-2" />', filename: 'a.tsx' },
  ],
  invalid: [
    ...bad.map((literal) => ({ code: `const a = ${literal}`, filename: 'a.ts', errors: [{ messageId: 'colour', line: 1, column: 11 }] })),
    { code: 'const a = <div className="bg-[#fff]" />', filename: 'a.tsx', errors: [{ messageId: 'colour', line: 1, column: 26 }] },
    { code: 'const a = 1\nconst b = "#fff"', filename: 'a.ts', errors: [{ messageId: 'colour', line: 2, column: 11 }] },
  ],
})
