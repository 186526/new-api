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

import {
  TOOL_CONTRACTS,
  TOOL_ENDPOINTS,
} from '@/features/tools-api/lib/group-policies'

import { replayId } from './replay-api'

export const PLAYGROUND_MODES = [
  'chat',
  'tools',
  'systemone',
  'replay',
] as const

export type PlaygroundMode = (typeof PLAYGROUND_MODES)[number]

/**
 * Accepts either the contract name (`tools/search`) or the public path
 * (`/v1/tools/search`) so links written before the split keep working.
 */
const endpointSchema = z
  .string()
  .optional()
  .catch(undefined)
  .transform((value) =>
    TOOL_CONTRACTS.find(
      (contract) => contract === value || TOOL_ENDPOINTS[contract] === value
    )
  )

export const playgroundSearchSchema = z
  .object({
    mode: z.enum(PLAYGROUND_MODES).optional().catch(undefined),
    replay_id: replayId.optional().catch(undefined),
    endpoint: endpointSchema,
    group: z.string().trim().max(255).optional().catch(undefined),
    model: z.string().trim().min(1).max(255).optional().catch(undefined),
  })
  .transform((search) => ({
    ...search,
    model: search.endpoint === 'alpha/search' ? search.model : undefined,
  }))

export type PlaygroundSearch = z.infer<typeof playgroundSearchSchema>
