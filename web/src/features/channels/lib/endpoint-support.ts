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

// The endpoint capability table lives on the server: the relay handlers reject
// an inbound protocol the channel type cannot convert, and this schema is only
// the console's view of the same cells. Never recompute it here.
export const channelEndpointSupportSchema = z.object({
  channel_id: z.number(),
  channel_type: z.number(),
  chat: z.boolean(),
  responses: z.boolean(),
  claude: z.boolean(),
  gemini: z.boolean(),
})

export type ChannelEndpointSupport = z.infer<
  typeof channelEndpointSupportSchema
>

export const chatResponsesCoverageSchema = z.object({
  total_channels: z.number(),
  upgrade_channels: z.number(),
  policy_only_channels: z.number(),
  skipped_channels: z.number(),
})

export type ChatResponsesCoverage = z.infer<typeof chatResponsesCoverageSchema>

// chatResponsesPolicyDraft is the policy a settings form is editing. Every
// field is optional: an absent field keeps the saved value on the server.
export type ChatResponsesPolicyDraft = {
  enabled?: boolean
  all_channels?: boolean
  channel_ids?: number[]
  channel_types?: number[]
  model_patterns?: string[]
}

export const PROTOCOL_LABELS = {
  chat: 'Chat',
  responses: 'Responses',
  claude: 'Claude',
  gemini: 'Gemini',
} as const
