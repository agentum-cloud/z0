// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import rule from './no-dangerous-html.js'
import { tester } from './tester.js'

const bad = (code, column, line = 1, messageId = 'html') => ({ code, filename: 'a.tsx', errors: [{ messageId, line, column }] })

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
    { code: 'const h = el.srcdoc', filename: 'a.tsx' },
    // `write` is a sink only of the document; another object has its own.
    { code: 'stream.write(chunk); log.writeln(line)', filename: 'a.tsx' },
    { code: 'el.setAttribute("aria-label", t)', filename: 'a.tsx' },
    { code: 'el.setAttribute(name, value)', filename: 'a.tsx' },
    { code: 'el.setAttribute("data-style", s); el.setAttribute("data-onclick", s)', filename: 'a.tsx' },
    { code: 'const o = { html: h, srcDocument: d }', filename: 'a.tsx' },
    { code: 'const a = <iframe title={t} src={u} />', filename: 'a.tsx' },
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
    // The sinks the first list missed: a srcdoc document, a compound assignment, a prop bag, document.write, an attribute set by name.
    bad('const a = <iframe title={t} srcDoc={h} />', 29),
    bad('const a = <iframe title={t} srcdoc={h} />', 29),
    bad('el.srcdoc = h', 1),
    bad('el["srcdoc"] = h', 1),
    bad('el.innerHTML += h', 1),
    bad('Object.assign(el, { innerHTML: h })', 21),
    bad('Object.assign(el, { ["outerHTML"]: h })', 21),
    bad('createElement("iframe", { srcDoc: h })', 27),
    bad('document.write(h)', 1),
    bad('document.writeln(h)', 1),
    bad('window.document.write(h)', 1),
    bad('el.setAttribute("srcdoc", h)', 1, 1, 'attribute'),
    bad('el.setAttribute(`style`, s)', 1, 1, 'attribute'),
    bad('el.setAttribute("onclick", s)', 1, 1, 'attribute'),
    bad('el.setAttribute("onLoad", s)', 1, 1, 'attribute'),
    bad('el.setAttributeNS(null, "srcdoc", h)', 1, 1, 'attribute'),
    // Through an object spread into the element, a computed key or a prop bag.
    bad('const a = <div {...{ dangerouslySetInnerHTML: h }} />', 22),
    bad('const a = <div {...{ ["dangerouslySetInnerHTML"]: h }} />', 22),
    bad('const a = <div {...{ [k]: { __html: h } }} />', 22),
    bad('const a = createElement("div", { dangerouslySetInnerHTML: h })', 34),
  ],
})
