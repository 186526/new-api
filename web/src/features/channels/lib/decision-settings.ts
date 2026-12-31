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
import { z } from 'zod'

export const decisionChannelTypes = new Set([
  1, 20, 24, 27, 39, 41, 58, 60, 62, 65, 66,
])
export const decisionPresets = [
  'inception',
  'liquid',
  'foundry',
  'baseten',
  'subq',
  'fireworks',
  'dynamo',
]
const limits = z.object({
  question_types: z
    .array(z.enum(['noul', 'choice', 'score', 'box', 'predicate']))
    .optional(),
  media: z
    .array(z.enum(['image', 'multipart', 'remote', 'audio', 'video', 'pdf']))
    .optional(),
  max_questions: z.int().nonnegative().optional(),
  max_images: z.int().nonnegative().optional(),
  context: z.int().nonnegative().optional(),
})
export const decisionSettings = limits.extend({
  enabled: z.boolean().optional(),
  provider: z.string().optional(),
  protocol: z.string().optional(),
  path: z
    .string()
    .refine(
      (value) =>
        !value ||
        (value.startsWith('/') &&
          !value.startsWith('//') &&
          !value.includes('..') &&
          !/[?#\\]/.test(value))
    )
    .optional(),
  auth: z.string().optional(),
  region: z.string().optional(),
  store: z.boolean().optional(),
  allow_images: z.boolean().optional(),
  allow_long_context: z.boolean().optional(),
  allow_web: z.boolean().optional(),
  loss: z.array(z.string()).optional(),
})
export function validDecisionModels(value?: string): boolean {
  if (!value?.trim()) return true
  try {
    return z
      .record(z.string().min(1), limits.strict())
      .safeParse(JSON.parse(value)).success
  } catch {
    return false
  }
}
export type DecisionSettings = z.infer<typeof decisionSettings>
