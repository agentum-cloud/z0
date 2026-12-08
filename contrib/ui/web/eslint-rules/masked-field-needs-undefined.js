// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Type-aware: a field the person may not read is absent from a record, so the SDK's types make it optional. TypeScript already refuses a
// use that needs the value; this rule refuses the ways to look away: `!`, an `as` that drops undefined (through `as unknown` and
// `satisfies` too), and a template literal or `String(...)` (which write the word "undefined" on the screen). The field is read as
// `record.field`, `record['field']` or by destructuring (`const { field } = record`); a read the code has already narrowed is fine.
import ts from 'typescript'

const UNDEFINED = ts.TypeFlags.Undefined | ts.TypeFlags.Any | ts.TypeFlags.Unknown | ts.TypeFlags.Void
const ASSERTIONS = new Set(['TSAsExpression', 'TSTypeAssertion'])

/** Does a type admit undefined (as `string | undefined`, `unknown`, `any` or `void` do)? */
function mayBeUndefined(type) {
  return (type.flags & UNDEFINED) !== 0 || (type.isUnion() && type.types.some(mayBeUndefined))
}

/** Is undefined one of the values of this type? */
function hasUndefined(type) {
  return (type.flags & ts.TypeFlags.Undefined) !== 0 || (type.isUnion() && type.types.some(hasUndefined))
}

export default {
  meta: {
    type: 'problem',
    docs: { description: 'A field the types mark optional (a mask can hide it) is checked, never asserted away or written into a string.' },
    messages: {
      asserted: 'This field is optional (absent when the mask hides it): handle undefined (?., ??, a check), do not assert it present.',
      written: 'This field is optional (absent when the mask hides it): writing it into a string would write "undefined". Handle undefined first.',
    },
    schema: [],
  },
  create: (context) => {
    const services = context.sourceCode.parserServices
    if (services?.program == null) throw new Error('masked-field-needs-undefined needs type information: set parserOptions.projectService')
    const checker = services.program.getTypeChecker()
    const isOptional = (symbol) => symbol !== undefined && (symbol.flags & ts.SymbolFlags.Optional) !== 0

    /** Is this a read of a property the type declares optional (a member, or a name destructured from a record)? */
    const optionalRead = (node) => {
      const tsNode = services.esTreeNodeToTSNodeMap.get(node)
      if (node.type === 'MemberExpression') {
        const name = ts.isPropertyAccessExpression(tsNode) ? tsNode.name : ts.isElementAccessExpression(tsNode) ? tsNode.argumentExpression : undefined
        return name !== undefined && isOptional(checker.getSymbolAtLocation(name))
      }
      const declaration = checker.getSymbolAtLocation(tsNode)?.valueDeclaration
      if (declaration === undefined || !ts.isBindingElement(declaration) || !ts.isObjectBindingPattern(declaration.parent)) return false
      const key = declaration.propertyName ?? declaration.name
      return (ts.isIdentifier(key) || ts.isStringLiteral(key)) && isOptional(checker.getTypeAtLocation(declaration.parent).getProperty(key.text))
    }

    const check = (node) => {
      if (!optionalRead(node) || !hasUndefined(services.getTypeAtLocation(node))) return
      // Look through what changes nothing at run time: `satisfies`, and an `as` to a type that still admits undefined (`as unknown`).
      let outer = node
      for (;;) {
        const parent = outer.parent
        if ((parent.type === 'TSSatisfiesExpression' || parent.type === 'ChainExpression') && parent.expression === outer) outer = parent
        else if (ASSERTIONS.has(parent.type) && parent.expression === outer) {
          if (!mayBeUndefined(services.getTypeAtLocation(parent.typeAnnotation))) return context.report({ node, messageId: 'asserted' })
          outer = parent
        } else break
      }
      const parent = outer.parent
      if (parent.type === 'TSNonNullExpression') context.report({ node, messageId: 'asserted' })
      else if (parent.type === 'TemplateLiteral') context.report({ node, messageId: 'written' })
      else if (parent.type === 'CallExpression' && parent.callee.type === 'Identifier' && parent.callee.name === 'String' && parent.arguments[0] === outer) {
        context.report({ node, messageId: 'written' })
      }
    }
    return { MemberExpression: check, Identifier: check }
  },
}
