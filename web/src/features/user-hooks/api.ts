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
import type { AxiosRequestConfig } from 'axios'

import { api } from '@/lib/api'

import type {
  UserHookApiResponse,
  UserHookGuardrailsResponse,
  UserHookSaveRequest,
  UserHooksApiResponse,
  UserHookTestApiResponse,
  UserHookTestRequest,
} from './types'

export async function getUserHookGuardrails(): Promise<UserHookGuardrailsResponse> {
  const response = await api.get<UserHookGuardrailsResponse>(
    '/api/user/hooks/guardrails'
  )
  return response.data
}

export async function listUserHooks(): Promise<UserHooksApiResponse> {
  const response = await api.get<UserHooksApiResponse>('/api/user/hooks')
  return response.data
}

export async function getUserHook(
  id: number,
  signal?: AbortSignal
): Promise<UserHookApiResponse> {
  const response = await api.get<UserHookApiResponse>(`/api/user/hooks/${id}`, {
    signal,
  })
  return response.data
}

export async function createUserHook(
  request: UserHookSaveRequest,
  config?: AxiosRequestConfig
): Promise<UserHookApiResponse> {
  const response = await api.post<UserHookApiResponse>(
    '/api/user/hooks',
    request,
    config
  )
  return response.data
}

export async function updateUserHook(
  id: number,
  request: UserHookSaveRequest & { revision: number },
  config?: AxiosRequestConfig
): Promise<UserHookApiResponse> {
  const response = await api.put<UserHookApiResponse>(
    `/api/user/hooks/${id}`,
    request,
    config
  )
  return response.data
}

export function deleteUserHookRequest(
  id: number,
  force: boolean
): Promise<unknown> {
  const query = force ? '?force=true' : ''
  return api.delete(`/api/user/hooks/${id}${query}`, {
    skipErrorHandler: true,
  })
}

export async function testUserHook(
  request: UserHookTestRequest,
  config?: AxiosRequestConfig
): Promise<UserHookTestApiResponse> {
  const response = await api.post<UserHookTestApiResponse>(
    '/api/user/hooks/test',
    request,
    { skipErrorHandler: true, ...config }
  )
  return response.data
}

export async function getUserHookTypes(): Promise<string> {
  const response = await api.get<string>('/api/user/hooks/types', {
    responseType: 'text',
    transformResponse: (value: string) => value,
  })
  return response.data
}
