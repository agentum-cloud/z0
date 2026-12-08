import rule from './no-colour-literal.js'
import { tester } from './tester.js'

const bad = [
  "'#fff'",
  "'#ffcc00'",
  "'#ffcc0080'",
  "'color: #FFF'",
  "'rgb(0 0 0)'",
  "'rgba(0, 0, 0, .5)'",
  "'hsl(10 20% 30%)'",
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
    { code: 'const a = <div className="p-2" />', filename: 'a.tsx' },
  ],
  invalid: [
    ...bad.map((literal) => ({ code: `const a = ${literal}`, filename: 'a.ts', errors: [{ messageId: 'colour' }] })),
    { code: 'const a = <div className="bg-[#fff]" />', filename: 'a.tsx', errors: [{ messageId: 'colour' }] },
  ],
})
