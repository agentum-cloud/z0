// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { hasKey, staticName } from './ast.js'

const SINKS = new Set(['innerHTML', 'outerHTML', 'insertAdjacentHTML', 'setHTMLUnsafe', 'parseHTMLUnsafe', 'createContextualFragment', 'parseFromString'])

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
      if (name !== undefined && SINKS.has(name)) context.report({ node, messageId: 'html' })
    },
  }),
}
