/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { readFileSync } from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

import type { Diagnostic } from 'typescript'
import { expect, it } from 'vitest'

const webRoot = path.resolve(
  path.dirname(fileURLToPath(import.meta.url)),
  '../../../../..'
)
const declarationPath = path.join(webRoot, 'public/hookjs/types.global.d.ts')

function declarationSource(): string {
  return readFileSync(declarationPath, 'utf8')
}

function topLevelInterfaces(source: string): string[] {
  return [...source.matchAll(/^interface (\w+)/gm)].map((match) => match[1])
}

it('is parsed by the TypeScript compiler without syntactic diagnostics', async () => {
  // TypeScript is the compiler behind `bun check -b`; the package is resolved
  // from Bun's install cache because it is not a direct dependency of web/.
  const typescript = await import('typescript')
  const source = declarationSource()
  const file = typescript.createSourceFile(
    'types.d.ts',
    source,
    typescript.ScriptTarget.Latest,
    true
  )
  // parseDiagnostics is the parser's own list and is not part of the public
  // SourceFile type, so it is read for the syntactic check only.
  const parsed = file as unknown as {
    parseDiagnostics: Diagnostic[]
  }
  const diagnostics = parsed.parseDiagnostics.map((diagnostic) =>
    typescript.flattenDiagnosticMessageText(diagnostic.messageText, '\n')
  )

  expect(diagnostics).toEqual([])
})

it('declares the redaction contract and the new HookInfo facts', () => {
  const source = declarationSource()

  expect(topLevelInterfaces(source)).toEqual(
    expect.arrayContaining([
      'RedactItem',
      'RedactHookInput',
      'RedactMatch',
      'RedactHookResult',
    ])
  )
  expect(source).toMatch(
    /declare function redactHook\(input: RedactHookInput\): RedactHookResult/
  )
  expect(source).toMatch(/token_group\?: string/)
  expect(source).toMatch(/token_id\?: number/)
  expect(source).toMatch(/has_tools: boolean/)
  expect(source).toMatch(/context_chars: number/)
  expect(source).toMatch(/hookUtils: \{/)
  expect(source).toMatch(/kv: \{/)
  expect(source).not.toContain('declare const hookKV')
  expect(source).not.toContain('function observeHook')
  expect(source).toContain('matches?: RedactMatch[]')
})

it.each(['global', 'user'])(
  'serves the same %s contract to Monaco and external editors',
  (scope) => {
    const name = scope === 'global' ? 'types.d.ts' : 'types.user.d.ts'
    const served = readFileSync(
      path.join(webRoot, '..', 'controller', name),
      'utf8'
    )
    const bundled = readFileSync(
      path.join(webRoot, 'public/hookjs', `types.${scope}.d.ts`),
      'utf8'
    )
    expect(bundled).toEqual(served)
    if (scope === 'global') {
      expect(
        readFileSync(path.join(webRoot, 'public/hookjs', name), 'utf8')
      ).toEqual(served)
    }
  }
)
