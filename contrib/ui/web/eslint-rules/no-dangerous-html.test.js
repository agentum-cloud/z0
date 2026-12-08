// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import rule from './no-dangerous-html.js'
import { tester } from './tester.js'

const bad = (code, column, line = 1) => ({ code, filename: 'a.tsx', errors: [{ messageId: 'html', line, column }] })

tester().run('no-dangerous-html', rule, {
  valid: [
    { code: 'const a = <div>{text}</div>', filename: 'a.tsx' },
    { code: 'el.textContent = text', filename: 'a.tsx' },
    { code: 'const html = 1; use(html)', filename: 'a.tsx' },
    { code: 'const a = { html: { text: 1 } }', filename: 'a.tsx' },
    { code: 'el["textContent"] = text', filename: 'a.tsx' },
    // Reading markup parses nothing.
    { code: 'expect(container.innerHTML).toContain("A")', filename: 'a.tsx' },
    { code: 'const h = el["outerHTML"]', filename: 'a.tsx' },
    { code: 'const { innerHTML } = el', filename: 'a.tsx' },
    { code: 'const a = <div {...{ className: "p-2" }} />', filename: 'a.tsx' },
  ],
  invalid: [
    bad('const a = <div dangerouslySetInnerHTML={{ __html: x }} />', 16),
    bad('const a = <div dangerouslySetInnerHTML={h} />', 16),
    bad('const a = (\n  <div dangerouslySetInnerHTML={h} />\n)', 8, 2),
    bad('el.innerHTML = x', 1),
    bad('el.outerHTML = x', 1),
    bad('el.insertAdjacentHTML("beforeend", x)', 1),
    // The same sinks reached another way, and the ones the list did not name first.
    bad('el["innerHTML"] = x', 1),
    bad('el[`outerHTML`] = x', 1),
    bad('el.setHTMLUnsafe(x)', 1),
    bad('Document.parseHTMLUnsafe(x)', 1),
    bad('range.createContextualFragment(x)', 1),
    bad('new DOMParser().parseFromString(x, "text/html")', 1),
    // Through an object spread into the element, a computed key or a prop bag.
    bad('const a = <div {...{ dangerouslySetInnerHTML: h }} />', 22),
    bad('const a = <div {...{ ["dangerouslySetInnerHTML"]: h }} />', 22),
    bad('const a = <div {...{ [k]: { __html: h } }} />', 22),
    bad('const a = createElement("div", { dangerouslySetInnerHTML: h })', 34),
  ],
})
