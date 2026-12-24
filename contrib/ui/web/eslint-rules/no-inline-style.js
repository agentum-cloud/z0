// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

/** The name an element is built by: a string, or a template with nothing in it. */
const literal = (node) => (node?.type === 'Literal' ? node.value : node?.type === 'TemplateLiteral' && node.expressions.length === 0 ? node.quasis[0].value.cooked : undefined)

/**
 * The page's CSP is `style-src 'self'` with a nonce: a `<style>` element without the nonce is blocked, and the rules of the app are in the
 * stylesheet the build writes. React's `style` prop is another thing: React sets it through the CSSOM (`element.style`), which the policy does not
 * govern, and a computed size or a CSS variable has no other way in. `setAttribute('style', ...)`, which the policy blocks, is refused by
 * `no-dangerous-html` with the other attributes that carry markup, style or script.
 */
export default {
  meta: {
    type: 'problem',
    docs: { description: 'No <style> element.' },
    messages: { style: 'A <style> element is blocked by the policy of the page: use a class, a token, or the `style` prop for a computed value.' },
    schema: [],
  },
  create: (context) => ({
    JSXOpeningElement(node) {
      if (node.name.type === 'JSXIdentifier' && node.name.name === 'style') context.report({ node, messageId: 'style' })
    },
    // `createElement('style')` of React and of the document, and `createElementNS(ns, 'style')`.
    CallExpression(node) {
      const callee = node.callee.type === 'MemberExpression' ? node.callee.property : node.callee
      if (callee.type !== 'Identifier') return
      const name = callee.name === 'createElement' ? node.arguments[0] : callee.name === 'createElementNS' ? node.arguments[1] : undefined
      if (literal(name)?.toLowerCase?.() === 'style') context.report({ node, messageId: 'style' })
    },
  }),
}
