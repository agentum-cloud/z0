// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// A directive that turns a rule off names the rule and says why, in the form ESLint reads: `// eslint-disable-next-line z0/no-web-storage --
// the reason`. (An unused directive is an error already: `linterOptions.reportUnusedDisableDirectives`.) A directive with no rule names
// turns off every rule from its own position on, this one included, and so does one that names this rule: both are reported at the start
// of the file, the one place a directive cannot be at (the first character is the copyright header, `bin/headers`). A rule config comment
// (`/* eslint z0/no-web-storage: off */`) turns a rule off for the whole file with no directive and no unused report: it is refused. One
// thing no rule can see: a config comment that turns this rule itself off (`/* eslint z0/disable-needs-reason: off */`) stops the rule
// before it runs; the reviewer reads for it (CONVENTIONS.md).
const DISABLE = /^\s*(?:eslint|oxlint)-disable(?:-next-line|-line)?(?=\s|$)([\s\S]*)$/
const CONFIG = /^\s*eslint\s+\S+\s*:/
const REASON = /\s--+\s+\S/
const SELF = 'z0/disable-needs-reason'
const START = { start: { line: 1, column: 0 }, end: { line: 1, column: 0 } }

export default {
  meta: {
    type: 'problem',
    docs: { description: 'A disable directive names its rules and gives a reason after `--`; no rule config comment.' },
    messages: {
      reason: 'A disable directive needs a reason: add " -- <why>" after the rule names.',
      names: 'A disable directive names the rules it turns off: a directive with no rule names turns off every rule.',
      self: 'A directive may not turn off the rule that checks directives.',
      config: 'Do not turn a rule off with a config comment: use a directive with a reason, `// eslint-disable-next-line <rule> -- <why>`.',
    },
    schema: [],
  },
  create: (context) => ({
    Program() {
      for (const comment of context.sourceCode.getAllComments()) {
        if (comment.type === 'Block' && CONFIG.test(comment.value)) {
          context.report({ loc: comment.loc, messageId: 'config' })
          continue
        }
        const match = DISABLE.exec(comment.value)
        if (match === null) continue
        const rest = match[1] ?? ''
        const names = (rest.split(/\s--/)[0] ?? '').split(/[\s,]+/).filter((name) => name !== '')
        if (names.length === 0) context.report({ loc: START, messageId: 'names' })
        else if (names.includes(SELF)) context.report({ loc: START, messageId: 'self' })
        else if (!REASON.test(rest)) context.report({ loc: comment.loc, messageId: 'reason' })
      }
    },
  }),
}
