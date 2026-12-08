// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import rule from './no-inline-style.js'
import { tester } from './tester.js'

const bad = (code, column, line = 1) => ({ code, filename: 'a.tsx', errors: [{ messageId: 'style', line, column }] })

tester().run('no-inline-style', rule, {
  valid: [
    { code: 'const a = <div className="p-2" />', filename: 'a.tsx' },
    { code: 'const a = <div data-style="x" />', filename: 'a.tsx' },
    { code: 'const style = { color: 1 }; export default style', filename: 'a.tsx' },
    { code: 'const a = <div {...props} />', filename: 'a.tsx' },
    { code: 'const a = <div {...{ className: "p-2" }} />', filename: 'a.tsx' },
  ],
  invalid: [
    bad('const a = <div style={{ color: "x" }} />', 16),
    bad('const a = <Button style={s} />', 19),
    bad('const a = <p style="x" />', 14),
    bad('const a = (\n  <div style={s} />\n)', 8, 2),
    // Through a spread of an object written in the element.
    bad('const a = <div {...{ style: s }} />', 16),
    bad('const a = <div {...{ style }} />', 16),
    bad('const a = <div {...{ ["style"]: s }} />', 16),
    bad('const a = <div {...{ "style": s }} />', 16),
  ],
})
