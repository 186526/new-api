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
import {
  CHANNEL_TYPE_ADVANCED_CUSTOM,
  CHANNEL_TYPE_MISTRAL,
  CHANNEL_TYPE_SGLANG,
  CHANNEL_TYPE_VLLM,
} from '../constants'

/**
 * Channel types whose upstream has no native /v1/responses/compact endpoint, so
 * the compaction selector applies. A channel outside this list always serves the
 * native endpoint and the selector is not rendered.
 */
const CHAT_COMPACTION_CHANNEL_TYPES: ReadonlySet<number> = new Set([
  8,
  CHANNEL_TYPE_MISTRAL,
  CHANNEL_TYPE_ADVANCED_CUSTOM,
  CHANNEL_TYPE_VLLM,
  CHANNEL_TYPE_SGLANG,
])

export function supportsResponsesCompactionMode(channelType: number): boolean {
  return CHAT_COMPACTION_CHANNEL_TYPES.has(channelType)
}
