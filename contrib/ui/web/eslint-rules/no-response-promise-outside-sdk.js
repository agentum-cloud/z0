// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Type-aware: a call whose type is Promise<Response>, whatever it is called (`fetch`, an alias, a function of ours that returns it).

/**
 * @param {import('typescript').Type} type
 * @param {import('typescript').TypeChecker} checker
 */
function isPromiseOfResponse(type, checker) {
  if (type.getSymbol()?.getName() !== 'Promise') return false
  const [argument] = checker.getTypeArguments(/** @type {import('typescript').TypeReference} */ (type))
  return argument?.getSymbol()?.getName() === 'Response'
}

/** Only the SDK holds a `Response`: it reads it into a result (a refusal is a value, a redirect is a sign-in). */
export default {
  meta: {
    type: 'problem',
    docs: { description: 'No expression of type Promise<Response> outside the SDK.' },
    messages: { response: 'This is a Promise<Response>: ask the SDK for a result instead of holding the raw response.' },
    schema: [],
  },
  create: (context) => {
    const services = context.sourceCode.parserServices
    if (services?.program == null) throw new Error('no-response-promise-outside-sdk needs type information: set parserOptions.projectService')
    const checker = services.program.getTypeChecker()
    const check = (node) => {
      if (isPromiseOfResponse(services.getTypeAtLocation(node), checker)) context.report({ node, messageId: 'response' })
    }
    return { CallExpression: check, NewExpression: check }
  },
}
