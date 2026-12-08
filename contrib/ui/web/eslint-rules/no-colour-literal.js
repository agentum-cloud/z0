// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// A hex colour (#rgb, #rgba, #rrggbb, #rrggbbaa), a colour function, or either inside a Tailwind arbitrary value (`bg-[#fff]`). A string
// that is only an anchor and happens to be hex (`#add`) is reported too: write it another way.
const COLOUR = /(?:^|[^\w&])#(?:[0-9a-f]{8}|[0-9a-f]{6}|[0-9a-f]{3,4})(?!\w)|\b(?:rgba?|hsla?|hwb|lab|lch|oklab|oklch)\(/i

/** A colour is a token of the theme (a CSS variable, a Tailwind class of the theme), set in one place. */
export default {
  meta: {
    type: 'problem',
    docs: { description: 'No colour literal in a TypeScript string.' },
    messages: { colour: 'Use a theme token (bg-primary, var(--primary)): a colour literal escapes the theme.' },
    schema: [],
  },
  create: (context) => {
    const check = (node, text) => {
      if (typeof text === 'string' && COLOUR.test(text)) context.report({ node, messageId: 'colour' })
    }
    return {
      Literal: (node) => check(node, node.value),
      TemplateElement: (node) => check(node, node.value.cooked),
    }
  },
}
