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

import * as ts from 'typescript'
import { expect, it } from 'vitest'

import { playgroundHookSamples } from '@/features/playground/lib/playground-hook-samples'
import { hookTemplates } from '@/features/system-settings/models/hookjs-templates'

import { createHookRegistry } from '../monaco-hook-types'

function check(
  source: string,
  scope = 'user',
  external = false,
  file = 'example.js'
) {
  const declaration = `types.${scope}.d.ts`
  const files = new Map([
    [file, source],
    [
      declaration,
      readFileSync(path.resolve('public/hookjs', declaration), 'utf8'),
    ],
  ])
  const host: ts.LanguageServiceHost = {
    getCompilationSettings: () => ({
      checkJs: true,
      allowJs: true,
      strict: true,
      noEmit: true,
      types: [],
      moduleDetection: external
        ? ts.ModuleDetectionKind.Legacy
        : ts.ModuleDetectionKind.Force,
      target: ts.ScriptTarget.ES2020,
      lib: ['lib.es2020.d.ts'],
    }),
    getScriptFileNames: () => [...files.keys()],
    getScriptVersion: () => '1',
    getScriptSnapshot: (name) => {
      const text = files.get(name) ?? ts.sys.readFile(name)
      return text === undefined ? undefined : ts.ScriptSnapshot.fromString(text)
    },
    getCurrentDirectory: () => process.cwd(),
    getDefaultLibFileName: ts.getDefaultLibFilePath,
    fileExists: ts.sys.fileExists,
    readFile: ts.sys.readFile,
  }
  const service = ts.createLanguageService(
    host,
    external ? undefined : createHookRegistry(ts)
  )
  try {
    const offset = source.indexOf('/*cursor*/')
    const entries =
      offset < 0
        ? []
        : service
            .getCompletionsAtPosition(file, offset, {})
            ?.entries.map((entry) => entry.name)
    const diagnostics = service.getSemanticDiagnostics(file)
    const unused = service
      .getSuggestionDiagnostics(file)
      .filter((item) => item.code === 6133)
      .map((item) => item.start)
    return {
      entries,
      unused,
      errors: diagnostics.map((error) => error.code),
      offsets: diagnostics.map((error) => error.start),
    }
  } finally {
    service.dispose()
  }
}

it('completes the declared facts for a renamed JavaScript parameter', () => {
  const result = check(
    'function requestHook(req){req.info./*cursor*/model; return {action:"pass"}}'
  )
  expect(result.entries).toEqual(
    expect.arrayContaining(['protocol', 'model', 'tool_names', 'has_audio'])
  )
  expect(result.errors).toEqual([])
})

it('checks return types and reports misspelled fields at original source offsets', () => {
  const source =
    'function requestHook(input){\ninput.info.modl; return {action:"wrong"}\n}'
  const result = check(source)
  expect(result.offsets).toContain(source.indexOf('modl'))
  expect(result.errors).toContain(2322)
})

it('offers the declared fields of a redaction item', () => {
  const result = check(
    'function redactHook({items = []}){items[0]./*cursor*/text; return {matches:[]}}'
  )
  expect(result.entries).toEqual(expect.arrayContaining(['id', 'text', 'path']))
})

it('only offers administrator helpers for the global declaration', () => {
  const source = 'hookUtils./*cursor*/sha256("hello")'
  expect(check(source).entries?.sort()).toEqual([
    'base64_decode',
    'base64_encode',
    'sha256',
  ])
  expect(check(source, 'global').entries).toEqual(
    expect.arrayContaining(['uuid', 'kv', 'hmac_sha256'])
  )
})

it('completes the properties installed on globalThis by QuickJS', () => {
  const source =
    'globalThis.hookUtils.sha256(globalThis.__hookInput.info./*cursor*/model ?? "")'
  const user = check(source)
  expect(user.entries).toContain('has_images')
  expect(user.errors).toEqual([])
  const global = check(
    'globalThis.__hookConfig?.blocked_tools; globalThis.hookUtils./*cursor*/uuid()',
    'global'
  )
  expect(global.entries).toContain('kv')
  expect(global.errors).toEqual([])
  expect(check('globalThis.__hookConfig').errors).toHaveLength(1)
})

it('offers routing hints and user policy fields in the return value', () => {
  const source =
    "function requestHook(input){return { action:'pass', /*cursor*/ }}"
  const { entries } = check(source)
  expect(entries).toEqual(
    expect.arrayContaining(['prefer_model', 'prefer_group', 'policy'])
  )
  expect(entries).not.toContain('headers')
})

it('narrows the stream observation and fallback by kind', () => {
  expect(
    check(
      "function responseHook(input){if(input.kind==='observe') input.observe./*cursor*/format;return {action:'pass'}}"
    ).entries
  ).toContain('finish_reason')
  expect(
    check(
      "function hook(input){if(input.kind==='request') input.body?./*cursor*/tools;return {action:'pass'}}"
    ).entries
  ).toContain('messages')
})

it('checks the scripts offered by the editor and Playground', () => {
  for (const sample of playgroundHookSamples) {
    expect(
      check(sample.script, 'user', false, 'hook.ts').errors,
      sample.label
    ).toEqual([])
  }
  for (const template of hookTemplates) {
    expect(
      check(template.render(), 'global', false, 'hook.ts').errors,
      template.name
    ).toEqual([])
  }
})

it('recognizes gateway entry points as externally called and still flags unused locals', () => {
  const source =
    "function requestHook(input){ const ignored = input.info.model; return {action:'pass'} }"
  expect(check(source).unused).toEqual([source.indexOf('ignored')])
})

it.each(['global', 'user'])(
  'completes %s JS files outside Monaco using the downloaded declaration',
  (scope) => {
    const source =
      "/** @type {RequestHook} */\nfunction requestHook(input){input.info./*cursor*/model;return {action:'pass'}}"
    const result = check(source, scope, true)
    expect(result.entries).toContain('model')
    expect(result.errors).toEqual([])
  }
)

it('checks family fields, session immutability and event capabilities in TypeScript', () => {
  const script = `const max: number = 5
 request.on({family:'conversation'}).where((_,ctx)=>(ctx.session?.usage.costUsd??0)>=max).addHook(it=>it.temperature=0)
 request.on({family:'audio'}).addHook(async(it,ctx)=>{it.voice='x';await ctx.tools.search({query:'x'})})`
  expect(check(script, 'user', false, 'hook.ts').errors).toEqual([])
  const invalid = `request.on({family:'audio'}).addHook((it,ctx)=>{it.temperature=1; if(ctx.session)ctx.session.usage.costUsd=0})
 response.on().addHook((_,ctx)=>{ctx.tools.search({query:'x'})})
 upstream.request.on()`
  expect(check(invalid, 'user', false, 'hook.ts').errors).toEqual([
    2339, 2540, 2339, 2552,
  ])
})
