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
    // Another name of the same idea is fine, and so are calls that carry no style.
    { code: 'const a = <Panel look="card" />', filename: 'a.tsx' },
    { code: 'const a = cloneElement(child, { className: "p-2" })', filename: 'a.tsx' },
    { code: 'const a = React.createElement("div", { className: "p-2" })', filename: 'a.tsx' },
    { code: 'const a = other(child, { style })', filename: 'a.tsx' },
  ],
  invalid: [
    bad('const a = <div style={{ color: "x" }} />', 16),
    bad('const a = <Button style={{ color: "x" }} />', 19),
    bad('const a = <Comp style={{ color: "x" }} />', 17),
    bad('const a = <Ui.Comp style={{ color: "x" }} />', 20),
    bad('const a = <svg:rect style={s} />', 21),
    bad('const a = <p style="x" />', 14),
    bad('const a = (\n  <div style={s} />\n)', 8, 2),
    // On any element: a component forwards `style` to the DOM, whatever holds the value (a string, a variable, a literal).
    bad('const a = <Panel style="card" />', 18),
    bad('const a = <Panel style={kind} />', 18),
    bad('const a = <Ui.Panel style={kind} />', 21),
    bad('const a = <Slot style={style}>x</Slot>', 17),
    bad('const a = <Comp style={styles} />', 17),
    // Through the calls that build an element.
    bad('const a = cloneElement(child, { style })', 31),
    bad('const a = React.cloneElement(child, { style: s })', 37),
    bad('const a = createElement("div", { "style": s })', 32),
    bad('const a = React.createElement("div", { ["style"]: s })', 38),
    // Through a spread of an object written in the element.
    bad('const a = <div {...{ style: s }} />', 16),
    bad('const a = <div {...{ style }} />', 16),
    bad('const a = <div {...{ ["style"]: s }} />', 16),
    bad('const a = <div {...{ "style": s }} />', 16),
  ],
})
