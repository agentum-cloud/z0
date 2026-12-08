// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { hasKey } from './ast.js'

/**
 * The page's CSP is `style-src 'self'`, but React sets `style` through the CSSOM, which that directive does not block: this rule is the
 * control. A style comes from the Tailwind file, never from the markup. An attribute is refused as `style=...` and as a key of an object
 * spread into the element (`{...{ style }}`); a spread of a value (`{...props}`) is TypeScript's to type.
 */
export default {
  meta: {
    type: 'problem',
    docs: { description: 'No style attribute on a JSX element.' },
    messages: { style: 'Use a Tailwind class or a token (cn(...)), not the style attribute.' },
    schema: [],
  },
  create: (context) => ({
    JSXAttribute(node) {
      if (node.name.name === 'style') context.report({ node, messageId: 'style' })
    },
    JSXSpreadAttribute(node) {
      if (node.argument.type === 'ObjectExpression' && hasKey(node.argument, 'style')) context.report({ node, messageId: 'style' })
    },
  }),
}
