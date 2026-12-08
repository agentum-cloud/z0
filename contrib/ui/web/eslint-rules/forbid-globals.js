// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the rules about the platform's globals share: a use of a global (`fetch`) or of the same name on a global object, however it is
// reached. Names are resolved with the scope manager, so a name the file declares itself (an import, a parameter) is not the global.
// A global object is `window`, `globalThis`, `self`, `navigator`, `document`, `top`, `parent`, `frames`, `document.defaultView`, a `.window`
// or `.self` of one, a `const` or `let` that holds one (`const w = window`, `let w; w = window`, `(w = window) =>`), the last of a comma
// expression and a name destructured from one (`const { navigator: n } = window`). A member of it is read as `.name`, `['name']` or by
// destructuring (`const { name } = window`); `Reflect.get(window, 'name')` and `Object.getOwnPropertyDescriptor(window, 'name')` read it too.
// A key computed from a value (`window[k]`) cannot be known and is not read.
// When the compiler's types are there (the config runs the rule under the project), a value whose type is `Window`, `Navigator`, `Document`
// or `typeof globalThis` is a global object whatever the expression is (`get().localStorage`, `el.ownerDocument.defaultView?.localStorage`,
// `Navigator.prototype.sendBeacon`).
import { staticName } from './ast.js'

const GLOBAL_OBJECTS = new Set(['window', 'globalThis', 'self', 'navigator', 'document', 'top', 'parent', 'frames'])
const GLOBAL_TYPES = new Set(['Window', 'Navigator', 'Document', 'WorkerGlobalScope', 'WorkerNavigator', 'globalThis'])
const WRAPPERS = new Set(['TSAsExpression', 'TSNonNullExpression', 'TSTypeAssertion', 'TSSatisfiesExpression', 'ChainExpression'])
const READERS = new Set(['Reflect.get', 'Reflect.has', 'Object.getOwnPropertyDescriptor'])

function unwrap(node) {
  let current = node
  while (WRAPPERS.has(current.type)) current = current.expression
  return current
}

/**
 * The keys of the destructuring that lead from the value to the name `target` binds, or undefined when the pattern does not bind it.
 * @returns {string[] | undefined}
 */
function pathTo(pattern, target) {
  switch (pattern.type) {
    case 'Identifier':
      return pattern === target ? [] : undefined
    case 'AssignmentPattern':
      return pathTo(pattern.left, target)
    case 'ObjectPattern':
      for (const property of pattern.properties) {
        const inner = pathTo(property.type === 'Property' ? property.value : property.argument, target)
        if (inner === undefined) continue
        // A rest element is a copy of the object itself: no key between.
        return property.type === 'Property' ? [staticName(property.key, property.computed) ?? '', ...inner] : inner
      }
      return undefined
    default:
      return undefined
  }
}

/**
 * @param {readonly string[]} names
 * @param {string} messageId
 * @returns {(context: import('eslint').Rule.RuleContext) => import('eslint').Rule.RuleListener}
 */
export function forbidGlobals(names, messageId) {
  const forbidden = new Set(names)
  return (context) => {
    const { sourceCode } = context
    const services = sourceCode.parserServices
    const checker = services?.program?.getTypeChecker()
    const variableOf = (identifier) => {
      for (let scope = sourceCode.getScope(identifier); scope !== null; scope = scope.upper) {
        const variable = scope.set.get(identifier.name)
        if (variable !== undefined) return variable
      }
      return undefined
    }
    /** Is this the global of that name (no declaration in the file hides it)? */
    const isGlobal = (node, name) => node.type === 'Identifier' && node.name === name && (variableOf(node)?.defs.length ?? 0) === 0

    /**
     * Is the type (or a part of a union or an intersection) a global object's? The name is not enough (an app's `interface Document` is its
     * own): the symbol must be declared in a default library file of the compiler (`lib.dom.d.ts`), or be `globalThis`, which has no
     * declaration at all.
     */
    const typeIsGlobal = (type) => {
      if (type.isUnionOrIntersection()) return type.types.some(typeIsGlobal)
      const name = type.symbol?.getName() ?? ''
      if (!GLOBAL_TYPES.has(name)) return false
      const declarations = type.symbol.getDeclarations() ?? []
      return name === 'globalThis' || declarations.some((declaration) => services.program.isSourceFileDefaultLibrary(declaration.getSourceFile()))
    }
    const hasGlobalType = (node) => {
      const tsNode = checker === undefined ? undefined : services.esTreeNodeToTSNodeMap.get(node)
      return tsNode !== undefined && typeIsGlobal(checker.getTypeAtLocation(tsNode))
    }

    const isGlobalObject = (expression, seen = new Set()) => {
      const node = unwrap(expression)
      if (hasGlobalType(node)) return true
      if (node.type === 'SequenceExpression') return isGlobalObject(node.expressions.at(-1), seen)
      if (node.type === 'Identifier') {
        const variable = variableOf(node)
        if (variable === undefined || variable.defs.length === 0) return GLOBAL_OBJECTS.has(node.name)
        if (seen.has(variable)) return false
        seen.add(variable)
        // Assigned later (`let w; w = window`) or defaulted (`(w = window) =>`): any value that is a global object makes the name one.
        const assigned = variable.references.some((reference) => {
          const { parent } = reference.identifier
          const plain = (parent.type === 'AssignmentExpression' && parent.operator === '=' && parent.left === reference.identifier) || (parent.type === 'AssignmentPattern' && parent.left === reference.identifier)
          return plain && reference.writeExpr != null && isGlobalObject(reference.writeExpr, seen)
        })
        return (
          assigned ||
          variable.defs.some((def) => {
            if (def.type !== 'Variable' || def.node.init == null) return false
            const path = pathTo(def.node.id, def.name)
            return path !== undefined && path.every((key) => GLOBAL_OBJECTS.has(key)) && isGlobalObject(def.node.init, seen)
          })
        )
      }
      if (node.type !== 'MemberExpression') return false
      const name = staticName(node.property, node.computed)
      if (name === 'defaultView') return isGlobal(unwrap(node.object), 'document')
      return name !== undefined && GLOBAL_OBJECTS.has(name) && isGlobalObject(node.object, seen)
    }

    const report = (node) => context.report({ node, messageId })
    /** The properties of a pattern that unpacks a global object: the forbidden names, and the global objects inside it. */
    const checkPattern = (pattern) => {
      for (const property of pattern.properties) {
        if (property.type !== 'Property') continue
        const name = staticName(property.key, property.computed)
        if (name !== undefined && forbidden.has(name)) report(property)
        else if (name !== undefined && GLOBAL_OBJECTS.has(name)) {
          const value = property.value.type === 'AssignmentPattern' ? property.value.left : property.value
          if (value.type === 'ObjectPattern') checkPattern(value)
        }
      }
    }
    const checkUnpack = (pattern, value) => {
      if (value != null && pattern.type === 'ObjectPattern' && isGlobalObject(value)) checkPattern(pattern)
    }

    return {
      Program(node) {
        const globalScope = sourceCode.getScope(node)
        // Unresolved names, and the globals the parser or the config declares (they have no definition in the file).
        const declared = [...globalScope.set.values()].filter((variable) => variable.defs.length === 0)
        for (const reference of [...globalScope.through, ...declared.flatMap((variable) => variable.references)]) {
          // A name in a type (`WebSocket | null`, `typeof fetch`) reaches nothing.
          const typeOnly = reference.isTypeReference || reference.identifier.parent?.type === 'TSTypeQuery'
          if (forbidden.has(reference.identifier.name) && !typeOnly) report(reference.identifier)
        }
      },
      MemberExpression(node) {
        const name = staticName(node.property, node.computed)
        if (name !== undefined && forbidden.has(name) && isGlobalObject(node.object)) report(node)
      },
      CallExpression(node) {
        const [target, key] = node.arguments
        const callee = node.callee.type === 'MemberExpression' && node.callee.object.type === 'Identifier' ? `${node.callee.object.name}.${staticName(node.callee.property, node.callee.computed) ?? ''}` : ''
        const name = key === undefined ? undefined : staticName(key, true)
        if (READERS.has(callee) && target !== undefined && name !== undefined && forbidden.has(name) && isGlobalObject(target)) report(node)
      },
      VariableDeclarator: (node) => checkUnpack(node.id, node.init),
      AssignmentExpression: (node) => checkUnpack(node.left, node.right),
    }
  }
}
