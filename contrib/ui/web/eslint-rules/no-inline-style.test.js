// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import rule from './no-inline-style.js'
import { tester } from './tester.js'

const bad = (code, column, line = 1) => ({ code, filename: 'a.tsx', errors: [{ messageId: 'style', line, column }] })

tester().run('no-inline-style', rule, {
  valid: [
    { code: 'const a = <div className="p-2" />', filename: 'a.tsx' },
    // React sets the prop through the CSSOM, which the policy does not govern.
    { code: 'const a = <div style={{ width }} />', filename: 'a.tsx' },
    { code: 'const a = <Slot style={{ "--size": size }}>x</Slot>', filename: 'a.tsx' },
    { code: 'const a = createElement("div", { style })', filename: 'a.tsx' },
    // A component that is only called Style, and calls that build something else.
    { code: 'const a = <Style />', filename: 'a.tsx' },
    { code: 'const a = <Ui.style />', filename: 'a.tsx' },
    { code: 'document.createElement("div")', filename: 'a.ts' },
    { code: 'document.createElement(tag)', filename: 'a.ts' },
    { code: 'createStyle("style")', filename: 'a.ts' },
  ],
  invalid: [
    bad('const a = <style>{css}</style>', 11),
    bad('const a = <style nonce={nonce} />', 11),
    bad('const a = (\n  <style />\n)', 3, 2),
    bad('const a = createElement("style", null, css)', 11),
    bad('const a = React.createElement("style")', 11),
    bad('const a = document.createElement("style")', 11),
    bad('const a = document.createElement(`STYLE`)', 11),
    bad('const a = document.createElementNS(svg, "style")', 11),
  ],
})
