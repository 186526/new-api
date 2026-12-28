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
import { t } from 'i18next'

import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

import { channelActionConfig } from './channel-api-config'
import type { PriorityMove, PriorityOrder } from './lib/channel-priority-order'
import {
  CustomToolRequestError,
  customToolStatusSchema,
  customToolsSchema,
  type CustomToolChange,
  type CustomTools,
  type CustomToolStatus,
} from './lib/custom-tools'
import {
  channelEndpointSupportSchema,
  chatResponsesCoverageSchema,
  type ChannelEndpointSupport,
  type ChatResponsesCoverage,
  type ChatResponsesPolicyDraft,
} from './lib/endpoint-support'
import type { InferenceStatus } from './lib/inference-status'
import {
  channelToolCatalogSchema,
  type ChannelToolCatalog,
} from './lib/websearch-setting'

export async function getChannelToolCapabilities(
  signal: AbortSignal
): Promise<ChannelToolCatalog> {
  const response = await api.get<{ success: boolean; data: unknown }>(
    '/api/channel/tool_capabilities',
    channelActionConfig({ signal, disableDuplicate: true })
  )
  return channelToolCatalogSchema.parse(
    requireServerSuccess(response.data).data
  )
}

export async function getChannelEndpointSupport(
  channelId: number,
  signal: AbortSignal
): Promise<ChannelEndpointSupport> {
  const response = await api.get<{ success: boolean; data: unknown }>(
    '/api/channel/endpoint-support',
    channelActionConfig({
      signal,
      disableDuplicate: true,
      params: { channelId },
    })
  )
  return channelEndpointSupportSchema.parse(
    requireServerSuccess(response.data).data
  )
}

export async function countChatResponsesCoverage(
  draft: ChatResponsesPolicyDraft,
  signal?: AbortSignal
): Promise<ChatResponsesCoverage> {
  const response = await api.post<{ success: boolean; data: unknown }>(
    '/api/channel/chat-responses-coverage',
    draft,
    channelActionConfig({ signal, disableDuplicate: true })
  )
  return chatResponsesCoverageSchema.parse(
    requireServerSuccess(response.data).data
  )
}

export async function getChannelCustomTools(
  channelId: number,
  signal: AbortSignal
): Promise<CustomTools> {
  try {
    const { data } = await api.get<{ success: boolean; data: unknown }>(
      `/api/channel/${channelId}/custom_tools`,
      channelActionConfig({ signal, disableDuplicate: true })
    )
    return customToolsSchema.parse(requireServerSuccess(data).data)
  } catch (error) {
    throw new CustomToolRequestError(
      error,
      t('Failed to load tool configuration.')
    )
  }
}

export async function changeChannelCustomTool(
  channelId: number,
  change: CustomToolChange,
  signal: AbortSignal
): Promise<CustomToolStatus> {
  const url = `/api/channel/${channelId}/custom_tools/${change.operation}`
  const config = channelActionConfig({ signal, singleUseAuthorization: true })
  try {
    const response =
      change.action === 'verify'
        ? await api.post(`${url}/verify`, undefined, config)
        : await api.put(
            url,
            change.action === 'save'
              ? {
                  enabled: true,
                  path: change.path,
                  ...(change.apiKey && { api_key: change.apiKey }),
                }
              : { enabled: false },
            config
          )
    return customToolStatusSchema.parse(
      requireServerSuccess(response.data).data
    )
  } catch (error) {
    throw new CustomToolRequestError(
      error,
      change.action === 'verify'
        ? t('Verification failed. Please try again.')
        : t('Request failed')
    )
  }
}

export async function getChannelPriorityOrder(): Promise<PriorityOrder> {
  const response = await api.get<{ success: boolean; data: PriorityOrder }>(
    '/api/channel/priority/order',
    { disableDuplicate: true }
  )
  return requireServerSuccess(response.data).data
}

export async function reorderChannelPriority(
  move: PriorityMove
): Promise<PriorityOrder> {
  const response = await api.post<{ success: boolean; data: PriorityOrder }>(
    '/api/channel/priority/reorder',
    move
  )
  return requireServerSuccess(response.data).data
}

export async function getInferenceStatus(
  channelId: number,
  provider: 'vllm' | 'sglang',
  signal?: AbortSignal
): Promise<InferenceStatus> {
  const response = await api.get<{ success: boolean; data: InferenceStatus }>(
    `/api/channel/${channelId}/${provider}/status`,
    { signal, disableDuplicate: true }
  )
  return requireServerSuccess(response.data).data
}

export type TaskPluginOption = {
  sortPriority?: number
  website?: string
  key: string
  name: string
  description?: Record<string, string> | null
  icon?: string
  hasIcon?: boolean
  baseUrl?: string
  models: string[]
  channelTypes?: number[] | null
  upstreams?: string[] | null
}

export async function getTaskPluginOptions(): Promise<TaskPluginOption[]> {
  const response = await api.get<{
    success: boolean
    data: TaskPluginOption[]
  }>('/api/task_plugin_options')
  return requireServerSuccess(response.data).data
}
