// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { hasKey, staticName } from './ast.js'

// A member that is a sink when it is written (`el.innerHTML = x`); reading it (`expect(el.innerHTML)`) parses nothing.
const SETTERS = new Set(['innerHTML', 'outerHTML'])
// A member that is a sink whenever it is named: a method that parses its argument.
const PARSERS = new Set(['insertAdjacentHTML', 'setHTMLUnsafe', 'parseHTMLUnsafe', 'createContextualFragment', 'parseFromString'])

/**
 * Markup is built by React from values; a string is never parsed as HTML. The attribute is refused by name and, in an object (a spread, a
 * `createElement` prop bag), by the key `dangerouslySetInnerHTML` or by the shape of its value (`{ __html }`), whatever the key is.
 */
export default {
  meta: {
    type: 'problem',
    docs: { description: 'No dangerouslySetInnerHTML, innerHTML, outerHTML, insertAdjacentHTML or another way to parse a string as HTML.' },
    messages: { html: 'Render the value as a React child: a string is never parsed as HTML.' },
    schema: [],
  },
  create: (context) => ({
    JSXAttribute(node) {
      if (node.name.name === 'dangerouslySetInnerHTML') context.report({ node, messageId: 'html' })
    },
    Property(node) {
      if (staticName(node.key, node.computed) === 'dangerouslySetInnerHTML' || (node.value.type === 'ObjectExpression' && hasKey(node.value, '__html'))) {
        context.report({ node, messageId: 'html' })
      }
    },
    MemberExpression(node) {
      const name = staticName(node.property, node.computed)
      if (name === undefined) return
      const written = node.parent.type === 'AssignmentExpression' && node.parent.left === node
      if (PARSERS.has(name) || (written && SETTERS.has(name))) context.report({ node, messageId: 'html' })
    },
  }),
}
