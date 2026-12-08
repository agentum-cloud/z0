// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// A directive that turns a rule off says why, in the form ESLint reads: `// eslint-disable-next-line z0/no-web-storage -- the reason`.
// (An unused directive is an error already: `linterOptions.reportUnusedDisableDirectives`.) A directive with no rule names turns off every
// rule from its own position on, this one included, so it is reported at the start of the file: the one place it cannot be at is the
// first character, which is the copyright header (`bin/headers`).
const DISABLE = /^\s*(?:eslint|oxlint)-disable(?:-next-line|-line)?(?=\s|$)([\s\S]*)$/
const REASON = /\s--+\s+\S/
const START = { start: { line: 1, column: 0 }, end: { line: 1, column: 0 } }

export default {
  meta: {
    type: 'problem',
    docs: { description: 'A disable directive needs a written reason after `--`.' },
    messages: { reason: 'A disable directive needs a reason: add " -- <why>" after the rule names.' },
    schema: [],
  },
  create: (context) => ({
    Program() {
      for (const comment of context.sourceCode.getAllComments()) {
        const match = DISABLE.exec(comment.value)
        if (match === null || REASON.test(match[1] ?? '')) continue
        const blanket = (match[1] ?? '').split(/\s--/)[0]?.trim() === ''
        context.report({ loc: blanket ? START : comment.loc, messageId: 'reason' })
      }
    },
  }),
}
