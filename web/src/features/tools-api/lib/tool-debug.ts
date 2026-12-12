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
import { fetchTokenKey, getApiKeys } from '@/features/keys/api'
import { API_KEY_STATUS } from '@/features/keys/constants'
import { requireServerSuccess } from '@/lib/server-error-message'

import { TOOL_ENDPOINTS } from './group-policies'
import {
  buildToolPayload,
  formatToolResponse,
  type ToolCallValues,
  type ToolResponseBody,
} from './tool-call'

export type DebugKeyOption = { id: number; name: string; group: string }

export type DebugToolResponse = ToolResponseBody

/** Every enabled key the channel administrator may send a test with. */
export async function listDebugKeys(
  signal: AbortSignal
): Promise<DebugKeyOption[]> {
  const options: DebugKeyOption[] = []
  for (let page = 1; ; page += 1) {
    signal.throwIfAborted()
    const response = requireServerSuccess(
      await getApiKeys({ p: page, size: 100 })
    )
    const data = response.data
    if (!data?.items?.length) return options
    for (const token of data.items) {
      if (token.status === API_KEY_STATUS.ENABLED) {
        options.push({
          id: token.id,
          name: token.name,
          group: token.group ?? '',
        })
      }
    }
    if (data.page_size <= 0 || page * data.page_size >= data.total) {
      return options
    }
  }
}

/**
 * Sends one Tools request straight to the public endpoint with an API key.
 *
 * This is the channel administrator's debugging path, not the console
 * playground's: it uses a real key so a saved channel can be tested exactly as
 * a client would reach it, and the `-<channelId>` suffix pins the request to
 * that channel.
 */
export async function sendDebugToolRequest(
  values: ToolCallValues,
  keyId: number,
  signal: AbortSignal,
  channelId?: number
): Promise<DebugToolResponse> {
  signal.throwIfAborted()
  const key = requireServerSuccess(await fetchTokenKey(keyId)).data?.key
  signal.throwIfAborted()
  if (!key) throw new Error('Missing API key')

  const bearer = key.startsWith('sk-') ? key : `sk-${key}`
  const authorization =
    channelId === undefined ? bearer : `${bearer}-${channelId}`
  const startedAt = performance.now()
  const response = await fetch(TOOL_ENDPOINTS[values.endpoint], {
    method: 'POST',
    headers: {
      Authorization: `Bearer ${authorization}`,
      'Content-Type': 'application/json',
    },
    body: JSON.stringify(buildToolPayload(values)),
    credentials: 'omit',
    redirect: 'error',
    cache: 'no-store',
    signal,
  })
  const body = (await response.text())
    .replaceAll(authorization, '[REDACTED]')
    .replaceAll(bearer, '[REDACTED]')
    .replaceAll(key, '[REDACTED]')
  return formatToolResponse(
    response,
    body,
    values.endpoint,
    performance.now() - startedAt
  )
}
