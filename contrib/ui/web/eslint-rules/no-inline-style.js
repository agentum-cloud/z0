/** The page's CSP is `style-src 'self'`: a style comes from the Tailwind file, never from the markup. */
export default {
  meta: {
    type: 'problem',
    docs: { description: 'No style attribute on a JSX element.' },
    messages: { style: 'Use a Tailwind class or a token (cn(...)), not the style attribute.' },
    schema: [],
  },
  create: (context) => ({
    JSXAttribute(node) {
      if (node.name.type === 'JSXIdentifier' && node.name.name === 'style') context.report({ node, messageId: 'style' })
    },
  }),
}
