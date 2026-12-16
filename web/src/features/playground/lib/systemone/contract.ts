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
/** Limits and header names the relay and the upstream publish. */

/** Limits the upstream publishes, mirrored from `relay/systemone_validate.go`. */
export const SYSTEM_ONE_LIMITS = {
  choiceOptions: 255,
  scoreLevels: 10,
  nestingDepth: 64,
  requestContextTokens: 64_000,
  perQuestionContextTokens: 32_000,
  longContextTokens: 262_000,
} as const

export const SYSTEM_ONE_IMAGES_HEADER = 'TypeSafe-Danger-Zone-Images'
export const SYSTEM_ONE_LONG_CONTEXT_HEADER =
  'TypeSafe-Danger-Zone-Long-Context'

/** The multipart part that holds the document; no image may use this name. */
export const SYSTEM_ONE_REQUEST_PART = 'request'
