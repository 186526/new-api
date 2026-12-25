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
import type { TFunction } from 'i18next'
import { z } from 'zod'

import type { UserHookTestRequest, UserHookTestMode } from '../types'

export const SAMPLE_HOOK_BODY = JSON.stringify(
  {
    model: 'gpt-4o-mini',
    messages: [{ role: 'user', content: 'Hello' }],
  },
  null,
  2
)

export const SAMPLE_TEXT =
  'Contact alice@example.invalid with key sk-abcdefghijklmnopqrstuvwxyz0123'

export function getUserHookSchema(t: TFunction, maxBytes: number) {
  return z.object({
    name: z
      .string()
      .trim()
      .min(1, t('Enter a script name'))
      .max(128, t('Script name must be at most 128 bytes')),
    description: z.string(),
    mode: z.enum(['gateway', 'redact']),
    enabled: z.boolean(),
    script: z
      .string()
      .refine(
        (script) => new TextEncoder().encode(script).length <= maxBytes,
        t('Script exceeds {{size}} bytes', { size: maxBytes })
      ),
  })
}

export function parseHookTestBody(text: string): unknown {
  return JSON.parse(text) as unknown
}

export function testBodyError(
  text: string,
  mode: UserHookTestMode,
  t: TFunction
): string | undefined {
  if (mode === 'redact') return undefined
  try {
    parseHookTestBody(text)
    return undefined
  } catch {
    return t('Enter valid JSON')
  }
}

export function buildHookTestRequest(
  script: string,
  mode: UserHookTestMode,
  text: string
): UserHookTestRequest {
  const parsed = parseHookTestBody(text)
  if (
    mode === 'request' &&
    parsed !== null &&
    typeof parsed === 'object' &&
    'stream' in parsed &&
    typeof parsed.stream === 'boolean'
  ) {
    return { mode, script, body: parsed, stream: parsed.stream }
  }
  return { mode, script, body: parsed }
}

export function formatHookTestResult(result: unknown): string {
  return JSON.stringify(result, null, 2)
}
