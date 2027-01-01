// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Rules that find mistakes, none of taste. `npm run lint`; the version of every part stands in package-lock.json.
//
// typescript-eslint needs the compiler API of TypeScript 6, which TypeScript 7 no longer has. So `typescript` in
// package.json is TypeScript 6 (its command is tsc6): for the linter, and for Vue's compiler, which loads `typescript` in
// the build to read the types of props that a component imports (vue/compiler-sfc/register-ts.js). `@typescript/native` is the TypeScript 7 that
// checks the types (tsc). What is lost: TypeScript 6 does not read .vue files, so everything imported from one has the
// type any here; rules about any are therefore off. `npm run typecheck` sees those types. Once typescript-eslint works
// with TypeScript 7 alone (its issue 13496), `typescript` becomes 7 again and the alias goes.
import js from '@eslint/js'
import vue from 'eslint-plugin-vue'
import { defineConfig } from 'eslint/config'
import globals from 'globals'
import tseslint from 'typescript-eslint'

export default defineConfig(
  { ignores: ['dist/'] },
  { linterOptions: { reportUnusedDisableDirectives: 'error' } },
  js.configs.recommended,
  tseslint.configs.base,
  vue.configs['flat/essential'],
  {
    rules: {
      eqeqeq: ['error', 'always', { null: 'ignore' }],
      'no-constructor-return': 'error',
      'no-self-compare': 'error',
      'no-template-curly-in-string': 'error',
      'no-unmodified-loop-condition': 'error',
      'no-unreachable-loop': 'error',
      'array-callback-return': 'error',
      'no-eval': 'error',
      'no-empty': ['error', { allowEmptyCatch: true }],
      'no-unused-vars': ['error', { caughtErrors: 'none' }],
    },
  },
  {
    files: ['**/*.{ts,vue}'],
    languageOptions: {
      globals: globals.browser,
      parserOptions: {
        parser: tseslint.parser,
        projectService: true,
        tsconfigRootDir: import.meta.dirname,
        extraFileExtensions: ['.vue'],
      },
    },
    rules: {
      // the compiler does these, and better
      'no-undef': 'off',
      'no-unused-vars': 'off',
      'no-redeclare': 'off',

      '@typescript-eslint/await-thenable': 'error',
      '@typescript-eslint/no-array-delete': 'error',
      '@typescript-eslint/no-base-to-string': 'error',
      '@typescript-eslint/no-duplicate-enum-values': 'error',
      '@typescript-eslint/no-floating-promises': 'error',
      '@typescript-eslint/no-for-in-array': 'error',
      '@typescript-eslint/no-implied-eval': 'error',
      '@typescript-eslint/no-misused-promises': 'error',
      '@typescript-eslint/no-misused-spread': ['error', { allow: ['string'] }],
      '@typescript-eslint/no-unsafe-unary-minus': 'error',
      '@typescript-eslint/no-unused-expressions': ['error', { allowShortCircuit: true, allowTernary: true }],
      '@typescript-eslint/only-throw-error': 'error',
      '@typescript-eslint/prefer-promise-reject-errors': 'error',
      '@typescript-eslint/require-array-sort-compare': 'error',
      '@typescript-eslint/restrict-plus-operands': 'error',
      '@typescript-eslint/return-await': ['error', 'error-handling-correctness-only'],
      '@typescript-eslint/switch-exhaustiveness-check': ['error', { considerDefaultExhaustiveForUnions: true }],
    },
  },
  {
    files: ['**/*.vue'],
    rules: {
      'vue/eqeqeq': ['error', 'always', { null: 'ignore' }],
      'vue/html-button-has-type': 'error', // without a type a button in a form sends it
      'vue/no-deprecated-html-elements': 'error',
      'vue/no-duplicate-attr-inheritance': 'error',
      'vue/no-duplicate-class-names': 'error',
      // a parent gives the dialogs one reactive object to fill in; replacing a prop itself is still found
      'vue/no-mutating-props': ['error', { shallowOnly: true }],
      'vue/no-template-shadow': 'error',
      'vue/no-template-target-blank': 'error',
      'vue/no-unused-emit-declarations': 'error',
      'vue/no-unused-refs': 'error',
      'vue/no-use-v-else-with-v-for': 'error',
      'vue/no-v-html': 'error', // names and chat lines come from players
      'vue/multi-word-component-names': 'off', // a matter of taste: Pager, Popover
    },
  },
  // `${NAME}` is text of the configuration file there; the mock takes any request body as it comes
  {
    files: ['**/*.test.ts', 'src/mock/**'],
    rules: {
      'no-template-curly-in-string': 'off',
      '@typescript-eslint/no-base-to-string': 'off',
      '@typescript-eslint/require-array-sort-compare': 'off',
    },
  },
  { files: ['public/**/*.js'], languageOptions: { globals: globals.browser } },
  { files: ['*.{js,ts}', 'scripts/**/*.mjs'], languageOptions: { globals: globals.node } },
)
