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
/** Reading request and response documents, whose fields are never trusted. */

export type SystemOneJsonObject = Record<string, unknown>

export function isJsonObject(value: unknown): value is SystemOneJsonObject {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

export function parseDocumentJson(
  text: string
): { ok: true; value: SystemOneJsonObject } | { ok: false } {
  let parsed: unknown
  try {
    parsed = JSON.parse(text)
  } catch {
    return { ok: false }
  }
  if (!isJsonObject(parsed)) return { ok: false }
  return { ok: true, value: parsed }
}

/** The string a field holds, or null when it holds no string at all. */
export function textOrNull(value: unknown): string | null {
  if (value === undefined || value === null) return null
  return typeof value === 'string' ? value : null
}
