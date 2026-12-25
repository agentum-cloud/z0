// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// What the rules read of a syntax tree and say the same way: the name a key spells, and a pattern that unpacks an object.

/**
 * The name a member or a key spells in the source: `a.b`, `a['b']`, ``a[`b`]``, `{ b: 1 }`, `{ 'b': 1 }`; undefined when it is computed
 * from a value (`a[k]`).
 * @param {{ type: string }} key
 * @param {boolean} computed
 * @returns {string | undefined}
 */
export function staticName(key, computed) {
  if (!computed && key.type === 'Identifier') return key.name
  if (key.type === 'Literal' && typeof key.value === 'string') return key.value
  if (key.type === 'TemplateLiteral' && key.expressions.length === 0) return key.quasis[0]?.value.cooked ?? undefined
  return undefined
}

/**
 * The properties of an object literal whose key spells `name`, however it is written.
 * @param {{ properties: { type: string }[] }} object
 * @param {string} name
 */
export function hasKey(object, name) {
  return object.properties.some((property) => property.type === 'Property' && staticName(property.key, property.computed) === name)
}
