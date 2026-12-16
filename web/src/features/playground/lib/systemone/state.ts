import { isJsonObject } from './json'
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
/** The `state` value: the text the builder edits and the shape it sends. */
import type { SystemOneState } from './model'

/**
 * Reads the state text a user typed into the value the relay receives. Text
 * wrapped in braces or brackets is read as the JSON it spells, and anything
 * else as a string, the only other shape the relay accepts.
 *
 * The conversion happens once, on entry: `documentToVisual` holds the result
 * and `stateToText` writes it back exactly, so switching between the two views
 * never changes the type the upstream sees.
 */
export function stateFromText(text: string): SystemOneState {
  const trimmed = text.trim()
  const bracketed =
    (trimmed.startsWith('{') && trimmed.endsWith('}')) ||
    (trimmed.startsWith('[') && trimmed.endsWith(']'))
  if (bracketed) {
    try {
      const parsed: unknown = JSON.parse(trimmed)
      if (Array.isArray(parsed) || isJsonObject(parsed)) {
        return { kind: 'json', value: parsed }
      }
    } catch {
      // Not JSON after all: the text is the string the user wrote.
    }
  }
  return { kind: 'string', text }
}

/** The text the state is edited as; `stateFromText` reads it back exactly. */
export function stateToText(state: SystemOneState): string {
  return state.kind === 'string'
    ? state.text
    : JSON.stringify(state.value, null, 2)
}

/** The `state` value a document carries, for the document that is sent. */
export function stateValue(state: SystemOneState): unknown {
  return state.kind === 'string' ? state.text : state.value
}

/** Reads a document's `state` into the shape the builder holds it in. */
export function stateFromDocument(value: unknown): SystemOneState | null {
  if (typeof value === 'string') return { kind: 'string', text: value }
  if (Array.isArray(value) || isJsonObject(value)) {
    return { kind: 'json', value }
  }
  return null
}
