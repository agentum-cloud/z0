// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// scripts/templates.mjs: the ready-made rules as the page makes them (src/logic/templates.ts, which it runs as it is), for the tests in Go that have a real
// application save them and put them in force. It reads one JSON document from its input and writes one:
//   {"page": <a page of /catalogue.json>, "wholes": {<resource>: <its page>}, "choices": [<choice>]}     the table of each choice
//   {"compact": <the compact catalogue>, "pages": {<resource>: <its page>}}  every choice there is for each of these resources: {resource, name, open, table}
import { TEMPLATES, asksParts, asksStays, joined, mayBeEmpty, ruledOf, tableOf } from '../src/logic/templates.ts'

let text = ''
for await (const chunk of process.stdin) text += chunk
const given = JSON.parse(text)

/** What a rule of a resource can speak of, with the wholes it is a part of, whose pages are given beside its own. */
const ruledIn = (page, pages = {}) => joined(ruledOf(page), (name) => (pages[name] === undefined ? undefined : ruledOf(pages[name])))

/** The lists that hold somebody who acts, each by the field that does, whole and by one word of one of its fields. */
function lists() {
  const acting = new Set(given.compact.resources.filter(({ actor }) => actor === true).map(({ name }) => name))
  const paths = given.compact.operations.filter(({ name, resource }) => name === 'list' && acting.has(resource)).map(({ path }) => path)
  return Object.entries(given.pages).flatMap(([resource, page]) => {
    const fields = page.operations.find(({ name }) => name === 'create')?.fields ?? []
    const optional = (field) => (mayBeEmpty(field) ? { optional: true } : {})
    const kind = fields.find((field) => field.type === 'string' && Array.isArray(field.options))
    return fields
      .filter((field) => field.type === 'ref' && paths.some((path) => field.options?.href?.endsWith(path)))
      .flatMap((field) => {
        const people = { resource, edge: field.name, ...optional(field) }
        return [people, ...(kind === undefined ? [] : [{ ...people, only: { field: kind.name, value: String(kind.options[0]), ...optional(kind) } }])]
      })
  })
}

/** Every way to answer what is asked of the steps and of the wholes, all of them alike. */
function answersOf(ruled) {
  const parts = ruled.wholes.filter((whole) => asksParts(ruled, whole)).map(({ edge }) => edge)
  if (ruled.steps.length === 0) return parts.length === 0 ? [{}] : [{}, { openParts: parts }]
  const all = [{}, { open: true }, ...(ruled.writers ? [{ byOthers: true }, { byOthers: true, open: true }] : [])]
  return all.map((answer) => ({ answer, answers: Object.fromEntries(ruled.steps.map(({ name }) => [name, answer])), ...(answer.open === true ? { openParts: parts } : {}) }))
}

/** Each rule for each resource, for whoever signs in and for the people of two lists: other lists for the next resource, so that each list there is has its turn. */
function everyChoice() {
  const people = lists()
  return Object.entries(given.pages).flatMap(([resource, page], i) => {
    const ruled = ruledIn(page, given.pages)
    const others = people.filter((one) => one.resource !== resource)
    const list = (n) => others[(2 * i + n) % others.length]
    const who = others.length === 0 ? [{}] : [{}, { everybody: list(0) }, { everybody: list(1), owners: list(0) }]
    return TEMPLATES.flatMap((template) =>
      who.flatMap((people) =>
        answersOf(ruled).map(({ answer = {}, answers, openParts = [] }) => {
          const choice = { template, ...people, answers, openParts }
          return { resource, name: JSON.stringify(choice), open: answer.open === true && ruled.steps.some((step) => asksStays(ruled, step)), table: tableOf(ruled, choice) }
        }),
      ),
    )
  })
}

process.stdout.write(JSON.stringify(given.choices === undefined ? everyChoice() : given.choices.map((choice) => tableOf(ruledIn(given.page, given.wholes), choice))))
