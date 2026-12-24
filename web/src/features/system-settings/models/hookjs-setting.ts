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
export type ParsedHookSetting = {
  scriptErrors: string[]
  fields: unknown[]
  valid: boolean
}

export function parseHookSetting(raw: string): ParsedHookSetting {
  const trimmed = raw.trim()
  if (!trimmed) {
    return { scriptErrors: [], fields: [], valid: true }
  }
  let parsed: unknown
  try {
    parsed = JSON.parse(trimmed)
  } catch (cause) {
    return {
      scriptErrors: [cause instanceof Error ? cause.message : 'Invalid JSON'],
      fields: [],
      valid: false,
    }
  }
  if (typeof parsed !== 'object' || parsed === null || Array.isArray(parsed)) {
    return {
      scriptErrors: ['The Hook setting must be a JSON object.'],
      fields: [],
      valid: false,
    }
  }
  const fields = (parsed as { fields?: unknown }).fields
  if (fields === undefined) {
    return { scriptErrors: [], fields: [], valid: true }
  }
  if (!Array.isArray(fields)) {
    return {
      scriptErrors: ['"fields" must be an array.'],
      fields: [],
      valid: false,
    }
  }
  const scriptErrors: string[] = []
  for (const [index, field] of fields.entries()) {
    const script = (field as { script?: unknown } | null)?.script
    if (typeof script !== 'string') {
      scriptErrors.push(`Field ${index + 1} has no script`)
    }
  }
  return { scriptErrors, fields, valid: scriptErrors.length === 0 }
}

type RawHookField = {
  key: string
  path: string
  mode: string
  script?: unknown
}

export type HookScriptRule = {
  index: number
  key: string
  path: string
  mode: string
  script: string
}

// A script only lives on a rule whose key, path and mode already name where it
// runs; a blank array entry is left for the JSON editor to show.
export function isHookScriptField(rule: unknown): rule is RawHookField {
  if (typeof rule !== 'object' || rule === null) {
    return false
  }
  const { key, path, mode } = rule as RawHookField
  return (
    typeof key === 'string' &&
    typeof path === 'string' &&
    typeof mode === 'string'
  )
}

export function readHookScriptFields(raw: string): HookScriptRule[] {
  const { fields } = parseHookSetting(raw)
  return fields.flatMap((rule, index) => {
    if (!isHookScriptField(rule) || typeof rule.script !== 'string') {
      return []
    }
    return [
      {
        index,
        key: rule.key,
        path: rule.path,
        mode: rule.mode,
        script: rule.script,
      },
    ]
  })
}

export function replaceHookScriptFields(
  raw: string,
  scripts: { index: number; script: string }[]
): string {
  const parsed: unknown = JSON.parse(raw)
  if (typeof parsed !== 'object' || parsed === null || Array.isArray(parsed)) {
    return raw
  }
  const fields = (parsed as { fields?: unknown }).fields
  if (!Array.isArray(fields)) {
    return raw
  }
  const nextFields = fields.map((rule, index) => {
    const change = scripts.find((entry) => entry.index === index)
    if (!change) {
      return rule
    }
    return { ...(rule as object), script: change.script }
  })
  return JSON.stringify({ ...parsed, fields: nextFields }, null, 2)
}
