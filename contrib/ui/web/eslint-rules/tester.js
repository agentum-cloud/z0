// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Shared by the test files of the rules: ESLint's RuleTester run by Vitest. The type-aware rules read the compiler's types of the fixtures
// folder (strict, DOM): a test names `typedFile` and gives the code; the file on disk is only a place for the program to find the code.
import path from 'node:path'
import { RuleTester } from 'eslint'
import tseslint from 'typescript-eslint'
import { describe, it } from 'vitest'

RuleTester.describe = describe
RuleTester.it = it
RuleTester.itOnly = it.only

export const typedFile = path.join(import.meta.dirname, 'fixtures', 'a.ts')

export const tester = () => new RuleTester({ languageOptions: { parser: tseslint.parser, parserOptions: { ecmaFeatures: { jsx: true } } } })

export const typedTester = () =>
  new RuleTester({
    languageOptions: {
      parser: tseslint.parser,
      parserOptions: {
        project: './fixtures/tsconfig.json',
        tsconfigRootDir: import.meta.dirname,
        // With CI=true the parser reads each file from the disk once, and never sees the code of a test.
        disallowAutomaticSingleRunInference: true,
      },
    },
  })
