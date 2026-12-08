// Type-aware: a field the person may not read is absent from a record, so the SDK's types make it optional. TypeScript already refuses a
// use that needs the value; this rule refuses the three ways to look away: `!`, an `as` that drops undefined, and a template literal (which
// writes the word "undefined" on the screen).
import ts from 'typescript'

const UNDEFINED = ts.TypeFlags.Undefined | ts.TypeFlags.Any | ts.TypeFlags.Unknown | ts.TypeFlags.Void

/** @param {import('typescript').Type} type */
function mayBeUndefined(type) {
  return (type.flags & UNDEFINED) !== 0 || (type.isUnion() && type.types.some(mayBeUndefined))
}

export default {
  meta: {
    type: 'problem',
    docs: { description: 'A field the types mark optional (a mask can hide it) is checked, never asserted away or written into a string.' },
    messages: {
      asserted: 'This field is absent when the mask hides it: handle undefined (?., ??, a check), do not assert it present.',
      written: 'This field is absent when the mask hides it: a template literal would write "undefined". Handle undefined first.',
    },
    schema: [],
  },
  create: (context) => {
    const services = context.sourceCode.parserServices
    if (services?.program == null) throw new Error('masked-field-needs-undefined needs type information: set parserOptions.projectService')
    const checker = services.program.getTypeChecker()
    /** Is the member read a property the type declares optional? */
    const optional = (node) => {
      const tsNode = services.esTreeNodeToTSNodeMap.get(node)
      const name = ts.isPropertyAccessExpression(tsNode) ? tsNode.name : ts.isElementAccessExpression(tsNode) ? tsNode.argumentExpression : undefined
      const symbol = name === undefined ? undefined : checker.getSymbolAtLocation(name)
      return symbol !== undefined && (symbol.flags & ts.SymbolFlags.Optional) !== 0
    }
    return {
      MemberExpression(node) {
        if (!optional(node)) return
        const parent = node.parent
        if (parent.type === 'TSNonNullExpression') context.report({ node, messageId: 'asserted' })
        else if ((parent.type === 'TSAsExpression' || parent.type === 'TSTypeAssertion') && parent.expression === node && !mayBeUndefined(services.getTypeAtLocation(parent.typeAnnotation))) {
          context.report({ node, messageId: 'asserted' })
        } else if (parent.type === 'TemplateLiteral') context.report({ node, messageId: 'written' })
      },
    }
  },
}
