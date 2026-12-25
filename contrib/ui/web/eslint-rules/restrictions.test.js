// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

import { builtinRules } from 'eslint/use-at-your-own-risk'
import { REF, restrictedGlobals, restrictedImports, restrictedSyntax } from './restrictions.js'
import { tester } from './tester.js'

const syntax = (code) => ({ code, filename: 'a.tsx', options: restrictedSyntax })
const syntaxBad = (code, line = 1) => ({ ...syntax(code), errors: [{ message: REF, line }] })

tester().run('no-restricted-syntax (forwardRef)', builtinRules.get('no-restricted-syntax'), {
  valid: [
    // How every registry copy starts: a namespace import is not forwardRef.
    syntax("import * as React from 'react'\nexport const a = React.useState"),
    syntax("import React, { useRef } from 'react'\nconst { useState } = React"),
    syntax('const f = (props: { ref?: unknown }) => props.ref'),
    syntax("const o = { forwardRef: 1 }\nconst p = { 'forwardRef': 2 }"),
  ],
  invalid: [
    syntaxBad("import { forwardRef } from 'react'"),
    syntaxBad("import { forwardRef as fr } from 'react'"),
    syntaxBad("export { forwardRef } from 'react'"),
    syntaxBad("import * as React from 'react'\nexport const a = React.forwardRef(() => null)", 2),
    syntaxBad("import * as React from 'react'\nexport const a = React['forwardRef'](() => null)", 2),
    syntaxBad("import React from 'react'\nconst { forwardRef } = React", 2),
    syntaxBad("import React from 'react'\nconst { 'forwardRef': fr } = React", 2),
    syntaxBad("import React from 'react'\nconst { a: { forwardRef } } = { a: React }", 2),
  ],
})

const globalsOk = (code) => ({ code, filename: 'a.ts', options: restrictedGlobals })
const globalsBad = (code) => ({ ...globalsOk(code), errors: 1 })

tester().run('no-restricted-globals (Function)', builtinRules.get('no-restricted-globals'), {
  valid: [globalsOk('const F = (a: number) => a; new F(1)'), globalsOk('const o = { Function: 1 }; o.Function')],
  invalid: [globalsBad('const F = Function; new F("return 1")'), globalsBad('new Function("return 1")'), globalsBad('Function("return 1")()')],
})

const imports = (code) => ({ code, filename: 'a.tsx', options: [restrictedImports] })
const importsBad = (code) => ({ ...imports(code), errors: 1 })

tester().run('no-restricted-imports (the HTTP client)', builtinRules.get('no-restricted-imports'), {
  valid: [imports("import * as React from 'react'"), imports("import { forwardRef } from 'react'"), imports("import { cn } from '../lib/cn'")],
  invalid: [importsBad("import createClient from 'openapi-fetch'"), importsBad("import x from 'openapi-fetch/sub'")],
})
