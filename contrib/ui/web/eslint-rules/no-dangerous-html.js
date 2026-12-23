// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { hasKey, staticName } from './ast.js'

// A member that is a sink when it is written (`el.innerHTML = x`); reading it (`expect(el.innerHTML)`) parses nothing.
const SETTERS = new Set(['innerHTML', 'outerHTML', 'srcdoc'])
// A member that is a sink whenever it is named: a method that parses its argument.
const PARSERS = new Set(['insertAdjacentHTML', 'setHTMLUnsafe', 'parseHTMLUnsafe', 'createContextualFragment', 'parseFromString', 'write', 'writeln'])
// A key of an object literal that is a sink: the prop bag of `createElement`, `Object.assign(el, { innerHTML })`.
const KEYS = new Set(['dangerouslySetInnerHTML', 'srcDoc', ...SETTERS])
// An attribute set by name that carries markup, style or script.
const ATTRIBUTE = /^(?:srcdoc|style|on.+)$/i

/** Is this `document` (or `x.document`)? `write` is a sink of nothing else a screen uses. */
const isDocument = (node) => (node.type === 'Identifier' && node.name === 'document') || (node.type === 'MemberExpression' && staticName(node.property, node.computed) === 'document')

/**
 * Markup is built by React from values; a string is never parsed as HTML. The attribute is refused by name and, in an object (a spread, a
 * `createElement` prop bag, `Object.assign(el, { innerHTML })`), by the key `dangerouslySetInnerHTML` or by the shape of its value (`{ __html }`),
 * whatever the key is. `srcDoc` is a document of its own markup (it inherits the page's CSP, which blocks script, not a form or a link). An
 * attribute that carries markup, style or script is not set by name from a string (`setAttribute('srcdoc' | 'style' | 'onclick', s)`).
 */
export default {
  meta: {
    type: 'problem',
    docs: { description: 'No dangerouslySetInnerHTML, innerHTML, outerHTML, srcdoc, insertAdjacentHTML, document.write or another way to parse a string as HTML.' },
    messages: {
      html: 'Render the value as a React child: a string is never parsed as HTML.',
      attribute: 'Do not set an attribute that carries markup, style or script from a string: use a prop, a class or a React child.',
    },
    schema: [],
  },
  create: (context) => ({
    JSXAttribute(node) {
      if (typeof node.name.name === 'string' && KEYS.has(node.name.name)) context.report({ node, messageId: 'html' })
    },
    Property(node) {
      const name = staticName(node.key, node.computed)
      const bagKey = node.parent.type === 'ObjectExpression' && name !== undefined && KEYS.has(name)
      if (name === 'dangerouslySetInnerHTML' || bagKey || (node.value.type === 'ObjectExpression' && hasKey(node.value, '__html'))) {
        context.report({ node, messageId: 'html' })
      }
    },
    MemberExpression(node) {
      const name = staticName(node.property, node.computed)
      if (name === undefined) return
      const written = node.parent.type === 'AssignmentExpression' && node.parent.left === node
      const writes = name === 'write' || name === 'writeln'
      if ((PARSERS.has(name) && (!writes || isDocument(node.object))) || (written && SETTERS.has(name))) context.report({ node, messageId: 'html' })
    },
    CallExpression(node) {
      if (node.callee.type !== 'MemberExpression') return
      const callee = staticName(node.callee.property, node.callee.computed)
      const arg = callee === 'setAttribute' ? node.arguments[0] : callee === 'setAttributeNS' ? node.arguments[1] : undefined
      const name = arg === undefined ? undefined : staticName(arg, true)
      if (name !== undefined && ATTRIBUTE.test(name)) context.report({ node, messageId: 'attribute' })
    },
  }),
}
