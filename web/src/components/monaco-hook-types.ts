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
  if (!file.fileName.endsWith('.js')) return file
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

export function createHookRegistry(ts: typeof TS): TS.DocumentRegistry {
  const registry = ts.createDocumentRegistry()
  return {
    ...registry,
    acquireDocumentWithKey: (...args) =>
      typeEntries(ts, registry.acquireDocumentWithKey(...args)),
    updateDocumentWithKey: (...args) =>
      typeEntries(ts, registry.updateDocumentWithKey(...args)),
  }
}
