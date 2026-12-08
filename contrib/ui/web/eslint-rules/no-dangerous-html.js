const SINKS = new Set(['innerHTML', 'outerHTML', 'insertAdjacentHTML'])

/** Markup is built by React from values; a string is never parsed as HTML. */
export default {
  meta: {
    type: 'problem',
    docs: { description: 'No dangerouslySetInnerHTML, innerHTML, outerHTML or insertAdjacentHTML.' },
    messages: { html: 'Render the value as a React child: a string is never parsed as HTML.' },
    schema: [],
  },
  create: (context) => ({
    JSXAttribute(node) {
      if (node.name.type === 'JSXIdentifier' && node.name.name === 'dangerouslySetInnerHTML') context.report({ node, messageId: 'html' })
    },
    MemberExpression(node) {
      if (!node.computed && node.property.type === 'Identifier' && SINKS.has(node.property.name)) context.report({ node, messageId: 'html' })
    },
  }),
}
