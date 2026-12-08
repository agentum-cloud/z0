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
  create: (context) => {
    // The attribute is refused on every element, a component too: a component (`<Slot>`, `<Comp>`) forwards `style` to the DOM, and what
    // holds the value (a variable, a string, a literal) is not a thing a rule can follow. A component's own prop has another name
    // (`look`, `variant`). The one exception is a registry copy that cannot be rewritten: a reasoned `eslint-disable-next-line`.
    const building = new Set(['createElement', 'cloneElement'])
    return {
      JSXAttribute(node) {
        if (node.name.name === 'style') context.report({ node, messageId: 'style' })
      },
      JSXSpreadAttribute(node) {
        if (node.argument.type === 'ObjectExpression' && hasKey(node.argument, 'style')) context.report({ node, messageId: 'style' })
      },
      // The calls that build an element from a props object: `createElement('div', { style })`, `React.cloneElement(child, { style })`.
      CallExpression(node) {
        const callee = node.callee.type === 'MemberExpression' ? node.callee.property : node.callee
        if (callee.type !== 'Identifier' || !building.has(callee.name)) return
        for (const argument of node.arguments) {
          if (argument.type === 'ObjectExpression' && hasKey(argument, 'style')) context.report({ node: argument, messageId: 'style' })
        }
      },
    }
  },
}
