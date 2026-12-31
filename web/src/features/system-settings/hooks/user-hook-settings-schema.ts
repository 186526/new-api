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

const MAX_SCRIPTS_PER_USER = 100
const MIN_SCRIPT_BYTES = 1024
const MAX_SCRIPT_BYTES = 32768
const MIN_TIMEOUT_MS = 10
const MAX_TIMEOUT_MS = 1000

export function createUserHookSettingsSchema(t: TFunction) {
  return z.object({
    enabled: z.boolean(),
    maxScriptsPerUser: z
      .number()
      .int(t('Enter a whole number'))
      .min(1, t('Must be at least {{value}}', { value: 1 }))
      .max(
        MAX_SCRIPTS_PER_USER,
        t('Must be at most {{value}}', { value: MAX_SCRIPTS_PER_USER })
      ),
    maxScriptBytes: z
      .number()
      .int(t('Enter a whole number'))
      .min(
        MIN_SCRIPT_BYTES,
        t('Must be at least {{value}}', { value: MIN_SCRIPT_BYTES })
      )
      .max(
        MAX_SCRIPT_BYTES,
        t('Must be at most {{value}}', { value: MAX_SCRIPT_BYTES })
      ),
    timeoutMs: z
      .number()
      .int(t('Enter a whole number'))
      .min(
        MIN_TIMEOUT_MS,
        t('Must be at least {{value}}', { value: MIN_TIMEOUT_MS })
      )
      .max(
        MAX_TIMEOUT_MS,
        t('Must be at most {{value}}', { value: MAX_TIMEOUT_MS })
      ),
    allowModelRewrite: z.boolean(),
    allowRespond: z.boolean(),
    allowRoutingHints: z.boolean(),
    allowSearch: z.boolean(),
    allowFetch: z.boolean(),
    allowSafeguard: z.boolean(),
    allowDecide: z.boolean(),
    allowedGroups: z.array(z.string()),
  })
}

export type UserHookSettingsValues = z.infer<
  ReturnType<typeof createUserHookSettingsSchema>
>
