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
import type * as TS from 'typescript'

type DocumentNode = TS.Node & { jsDoc?: readonly TS.JSDoc[] }

const entryTypes = new Map([
  ['requestHook', 'RequestHook'],
  ['responseHook', 'ResponseHook'],
  ['redactHook', 'RedactHook'],
  ['hook', 'Hook'],
  ['upstreamRequestHook', 'UpstreamRequestHook'],
  ['upstreamErrorHook', 'UpstreamErrorHook'],
])

// An ambient function signature alone does not contextually type its JS
// implementation. Attach @type to the language service's parse tree only,
// keeping source offsets, undo history and the submitted script unchanged.
function typeEntries(ts: typeof TS, file: TS.SourceFile): TS.SourceFile {
  if (file.isDeclarationFile) return file
  for (const statement of file.statements) {
    if (!ts.isFunctionDeclaration(statement) || !statement.name) continue
    const type = entryTypes.get(statement.name.text)
    if (!type) continue
    // QuickJS calls these functions from outside the script. Represent that
    // external use in the isolated module without changing ordinary locals.
    if (
      !statement.modifiers?.some(
        (modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword
      )
    ) {
      const exported = ts.factory.createModifier(ts.SyntaxKind.ExportKeyword)
      ts.setTextRange(exported, { pos: statement.pos, end: statement.pos })
      Object.assign(exported, { parent: statement })
      const modifiers = ts.factory.createNodeArray([
        exported,
        ...(statement.modifiers ?? []),
      ])
      ts.setTextRange(modifiers, statement.modifiers ?? exported)
      Object.assign(statement, { modifiers })
    }
    if (!file.fileName.endsWith('.js')) continue
    const node: DocumentNode = statement
    if (
      node.jsDoc?.some((doc) =>
        doc.tags?.some(
          (tag) => ts.isJSDocParameterTag(tag) || ts.isJSDocTypeTag(tag)
        )
      )
    ) {
      continue
    }
    const sample = ts.createSourceFile(
      'entry.js',
      `/** @type {${type}} */ function entry(){}`,
      ts.ScriptTarget.ES2020,
      true
    )
    const sampleNode: DocumentNode = sample.statements[0]
    const doc = sampleNode.jsDoc?.[0]
    if (!doc) continue
    Object.assign(doc, { parent: statement })
    node.jsDoc = [...(node.jsDoc ?? []), doc]
  }
  return file
}

function createHookRegistry(ts: typeof TS): TS.DocumentRegistry {
  const registry = ts.createDocumentRegistry()
  return {
    ...registry,
    acquireDocumentWithKey: (...args) =>
      typeEntries(ts, registry.acquireDocumentWithKey(...args)),
    updateDocumentWithKey: (...args) =>
      typeEntries(ts, registry.updateDocumentWithKey(...args)),
  }
}

// A script's own function shadows the ambient declaration. Reuse the active
// scope's JSDoc so Monaco can mark the declaration itself, not just calls.
export function createHookLanguageService(
  ts: typeof TS,
  host: TS.LanguageServiceHost
): TS.LanguageService {
  const service = ts.createLanguageService(host, createHookRegistry(ts))
  const suggestions = service.getSuggestionDiagnostics.bind(service)
  service.getSuggestionDiagnostics = (name) => {
    const diagnostics = [...suggestions(name)]
    const program = service.getProgram()
    const file = program?.getSourceFile(name)
    if (!file || file.isDeclarationFile || !program) return diagnostics
    const declarations = program
      .getSourceFiles()
      .find((source) =>
        /(?:^|\/)types\.(?:global|user)\.d\.ts$/.test(source.fileName)
      )
    if (!declarations) return diagnostics
    for (const entry of file.statements) {
      if (!ts.isFunctionDeclaration(entry) || !entry.name || !entry.body) {
        continue
      }
      const symbol = entry.name.text
      if (!entryTypes.has(symbol)) continue
      const signature = declarations.statements.find(
        (statement) =>
          ts.isFunctionDeclaration(statement) && statement.name?.text === symbol
      )
      const tag = signature && ts.getJSDocDeprecatedTag(signature)
      if (!tag) continue
      diagnostics.push({
        category: ts.DiagnosticCategory.Suggestion,
        code: 6385,
        file,
        start: entry.name.getStart(file),
        length: entry.name.getWidth(file),
        reportsDeprecated: true,
        messageText: `${symbol} is deprecated. ${ts.getTextOfJSDocComment(tag.comment) ?? ''}`,
      })
    }
    return diagnostics
  }
  return service
}

// The standalone administrator declaration includes every event. Each isolated
// Monaco program only installs the selected global and its supporting types.
export function lifecycleDeclarations(source: string, event: string): string {
  const usage = source.slice(
    source.indexOf('interface SessionUsage'),
    source.indexOf('interface HookTools')
  )
  const [shared, events] = source.split('// @lifecycle')[1].split('// @events')
  const entry = events
    .split('\n')
    .find((line) => line.startsWith(`declare const ${event}:`))
  return [usage, shared, entry].join('\n')
}
