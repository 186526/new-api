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
import type { Completion, CompletionContext } from '@codemirror/autocomplete'
import { javascriptLanguage } from '@codemirror/lang-javascript'

export type HookTemplate = {
  name: string
  render: () => string
}

// Each snippet is a complete function the gateway accepts on its own, so a
// rule that starts from a template passes the script check before it is
// edited.
export const hookTemplates = [
  {
    name: 'requestHook',
    render: () => `function requestHook(input) {
  return { action: 'pass' }
}`,
  },
  {
    name: 'responseHook',
    render: () => `function responseHook(input) {
  return { action: 'pass' }
}`,
  },
  {
    name: 'redactHook',
    render: () => `function redactHook(input) {
  return { matches: [] }
}`,
  },
  {
    name: 'observe-annotate',
    render: () => `function responseHook(input) {
  if (!input.observe) {
    return { action: 'pass' }
  }
  return {
    action: 'annotate',
    note: input.observe.finish_reason || '',
    tags: { status: String(input.observe.status || '') }
  }
}`,
  },
]

export function appendSnippet(current: string, snippet: string) {
  const trimmedDoc = current.replace(/\s+$/, '')
  return trimmedDoc ? `${trimmedDoc}\n\n${snippet}` : snippet
}

const contractMembers = [
  '__hookInput',
  'requestHook',
  'responseHook',
  'redactHook',
  'hook',
  'body',
  'model',
  'headers',
  'status',
  'message',
  'note',
  'matches',
  'action',
  'token_group',
  'token_id',
  'has_tools',
  'context_chars',
  'id',
  'scope',
  'path',
  'text',
  'start',
  'end',
  'label',
  'restorable',
  'redactHook',
  'pass',
  'rewrite',
  'reject',
  'annotate',
]

const contractCompletions: Completion[] = contractMembers.map((label) => ({
  label,
  type: 'property',
}))

const memberPattern = /[\w$]*/

/**
 * Offers the Hook contract beside the script's own JavaScript. The
 * JavaScript language's parser decides whether the cursor sits in code, a
 * string or a comment, so a word is only offered inside code.
 */
export function hookCompletionSource(
  context: CompletionContext
): { from: number; options: Completion[] } | null {
  const word = context.matchBefore(memberPattern)
  if (!word || (word.from === word.to && !context.explicit)) {
    return null
  }
  const node = javascriptLanguage.parser
    .parse(context.state.doc.toString())
    .resolveInner(context.pos, -1)
  if (node.name === 'String' || node.name === 'LineComment') {
    return null
  }
  return { from: word.from, options: contractCompletions }
}
