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
import type { ApiResponse } from '@/features/keys/types'

type UserHookMode = 'gateway' | 'redact'

export interface UserHookGuardrails {
  available: boolean
  enabled?: boolean
  max_scripts: number
  max_script_bytes: number
  timeout_ms: number
  allow_model_rewrite: boolean
  allow_respond: boolean
  allow_search?: boolean
  allow_fetch?: boolean
  allow_safeguard?: boolean
  allow_decide?: boolean
  allow_routing_hints: boolean
  runtime_bundled: boolean
}

export interface UserHookSummary {
  id: number
  name: string
  description: string
  mode: UserHookMode
  enabled: boolean
  revision: number
  bound_tokens: number
  created_time: number
  updated_time: number
}

export interface UserHookDetail extends UserHookSummary {
  script: string
}

interface UserHooksResponse {
  hooks: UserHookSummary[]
}

export interface UserHookSaveRequest {
  name: string
  description: string
  mode: UserHookMode
  enabled: boolean
  script: string
  revision?: number
}

export interface UserHookErrorBody {
  success?: false
  code?: string
  message?: string
  data?: {
    line?: number
    revision?: number
    tokens?: Array<{ id: number; name: string }>
  }
}

export type UserHookFormValues = UserHookSaveRequest

export type UserHookTestMode = 'request' | 'response' | 'observe' | 'redact'

export interface UserHookTestRequest {
  mode: UserHookTestMode
  script: string
  body: unknown
  model?: string
  group?: string
  headers?: Record<string, string[]>
  status?: number
  terminal?: boolean
  stream?: boolean
}

interface UserHookRedactMatch {
  id?: number
  scope?: string
  path?: string
  start?: number
  end?: number
  label?: string
  text?: string
}

export interface UserHookTestResult {
  status: string
  key?: string
  field?: string
  line?: number
  action?: string
  message?: string
  body?: unknown
  model?: string
  headers?: Record<string, string[]>
  mode?: string
  matches?: UserHookRedactMatch[]
  started_at?: string
  elapsed_ms?: number
  elapsed?: number
}

export type UserHookGuardrailsResponse = ApiResponse<UserHookGuardrails>
export type UserHooksApiResponse = ApiResponse<UserHooksResponse>
export type UserHookApiResponse = ApiResponse<UserHookDetail>
export type UserHookTestApiResponse = ApiResponse<UserHookTestResult>
