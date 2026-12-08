// What the rules about the platform's globals share: a read of a global (`fetch`) or of the same name on the global object (`window.fetch`).
// A name the file declares itself (an import, a parameter) is not the global and is not reported.

const GLOBAL_OBJECTS = new Set(['window', 'globalThis', 'self', 'navigator'])

/**
 * @param {readonly string[]} names
 * @param {string} messageId
 * @returns {(context: import('eslint').Rule.RuleContext) => import('eslint').Rule.RuleListener}
 */
export function forbidGlobals(names, messageId) {
  const forbidden = new Set(names)
  return (context) => ({
    Program(node) {
      const globalScope = context.sourceCode.getScope(node)
      // Unresolved names, and the globals the parser or the config declares (they have no definition in the file).
      const declared = [...globalScope.set.values()].filter((variable) => variable.defs.length === 0)
      for (const reference of [...globalScope.through, ...declared.flatMap((variable) => variable.references)]) {
        if (forbidden.has(reference.identifier.name)) context.report({ node: reference.identifier, messageId })
      }
    },
    MemberExpression(node) {
      if (node.object.type === 'Identifier' && GLOBAL_OBJECTS.has(node.object.name) && !node.computed && node.property.type === 'Identifier' && forbidden.has(node.property.name)) {
        context.report({ node, messageId })
      }
    },
  })
}
