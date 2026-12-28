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
import { api } from '@/lib/api'

import { channelActionConfig } from './channel-api-config'

type CodexUsageResponse = {
  success: boolean
  message?: string
  upstream_status?: number
  data?: Record<string, unknown>
}

export type CodexResetCreditsResponse = CodexUsageResponse

type CodexUsageResetResponse = CodexUsageResponse

export type AntigravityUsageBucket = {
  bucket_id?: string
  model_id?: string
  display_name?: string
  window?: string
  description?: string
  token_type?: string
  remaining_fraction: number
  reset_time?: string
}

type AntigravityUsageGroup = {
  display_name?: string
  description?: string
  buckets: AntigravityUsageBucket[]
}

type AntigravityUsageResponse = {
  success: boolean
  message?: string
  data?: {
    groups: AntigravityUsageGroup[]
    fetched_at?: number
  }
}

export type MistralUsageBudget = {
  scope: 'api' | 'vibe'
  usage_percentage: number
  remaining_ratio: number
  limit_usd?: number
  remaining_usd?: number
  reset_at?: number
}

export type MistralUsageData = {
  channel_name?: string
  budgets: MistralUsageBudget[]
  payg_enabled?: boolean
  fetched_at?: number
}

type MistralUsageResponse = {
  success: boolean
  message?: string
  data?: MistralUsageData
}

export type CommandCodeUsageWindow = {
  name: string
  used_usd: number
  cap_usd: number
  reset_at?: number
}

export type CommandCodeUsageAccount = {
  remaining_usd?: number
  monthly_credits?: number
  purchased_credits?: number
  free_credits?: number
  windows?: CommandCodeUsageWindow[]
}

type CommandCodeUsageData = {
  accounts: CommandCodeUsageAccount[]
}

type CommandCodeUsageResponse = {
  success: boolean
  message?: string
  data?: CommandCodeUsageData
}

type CodexCredentialRefreshResponse = {
  success: boolean
  message?: string
  data?: {
    expires_at?: string
    last_refresh?: string
    account_id?: string
    email?: string
    channel_id?: number
    channel_type?: number
    channel_name?: string
  }
}

type AntigravityCredentialRefreshResponse = {
  success: boolean
  message?: string
  data?: {
    expires_at?: string
    last_refresh?: string
    project_id?: string
    email?: string
    channel_id?: number
    channel_type?: number
    channel_name?: string
  }
}

// ============================================================================
// Codex Channel Operations
// ============================================================================
export async function refreshCodexCredential(
  channelId: number
): Promise<CodexCredentialRefreshResponse> {
  const res = await api.post(
    `/api/channel/${channelId}/codex/refresh`,
    {},
    channelActionConfig()
  )
  return res.data
}

export async function refreshAntigravityCredential(
  channelId: number
): Promise<AntigravityCredentialRefreshResponse> {
  const res = await api.post(
    `/api/channel/${channelId}/antigravity/refresh`,
    {},
    channelActionConfig()
  )
  return res.data
}

export async function getAntigravityUsage(
  channelId: number,
  signal?: AbortSignal
): Promise<AntigravityUsageResponse> {
  const res = await api.get<AntigravityUsageResponse>(
    `/api/channel/${channelId}/antigravity/usage`,
    { signal, disableDuplicate: true, ...channelActionConfig() }
  )
  return res.data
}

export async function getMistralUsage(
  channelId: number,
  signal?: AbortSignal
): Promise<MistralUsageResponse> {
  const res = await api.get<MistralUsageResponse>(
    `/api/channel/${channelId}/mistral/usage`,
    { signal, disableDuplicate: true, ...channelActionConfig() }
  )
  return res.data
}

export async function getCommandCodeUsage(
  channelId: number,
  signal?: AbortSignal
): Promise<CommandCodeUsageResponse> {
  const res = await api.get<CommandCodeUsageResponse>(
    `/api/channel/${channelId}/commandcode/usage`,
    { signal, disableDuplicate: true, ...channelActionConfig() }
  )
  return res.data
}

export async function getCodexUsage(
  channelId: number
): Promise<CodexUsageResponse> {
  const res = await api.get(
    `/api/channel/${channelId}/codex/usage`,
    channelActionConfig({ disableDuplicate: true })
  )
  return res.data
}

export async function getCodexResetCredits(
  channelId: number
): Promise<CodexResetCreditsResponse> {
  const res = await api.get(
    `/api/channel/${channelId}/codex/usage/reset-credits`,
    channelActionConfig({ disableDuplicate: true })
  )
  return res.data
}

export async function resetCodexUsage(
  channelId: number
): Promise<CodexUsageResetResponse> {
  const res = await api.post(
    `/api/channel/${channelId}/codex/usage/reset`,
    {},
    channelActionConfig({ disableDuplicate: true })
  )
  return res.data
}
