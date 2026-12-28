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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'

import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

export type Policy = {
  name: string
  description: string
  note: string
  quota: number
  group: string
  plan_ids: number[] | null
  language: string
  sidebar_modules: string
  billing_preference: string
  token?: {
    name: string
    group: string
    models: string
    quota: number
    unlimited: boolean
    days: number
  }
}
export type Version = {
  id: number
  template_id: number
  policy: Policy
  final_group: string
}
export type Catalog = {
  templates: {
    id: number
    version_id: number
    enabled: boolean
    name: string
  }[]
  versions: Version[]
  enabled: boolean
}
export type Registration = {
  user_id: number
  batch_id: number
  version_id: number
  display_name: string
  external_id: string
  name: string
}
export type Preview = {
  batch_id: number
  count: number
  wallet: string
  final_group: string
  subscriptions: number
  errors: Record<string, string>
  accounts: Registration[]
}
export type Invitation = {
  id: number
  version_id: number
  capacity: number
  occupied: number
  used: number
  expires_at: number
  revoked: boolean
  mode: string
}
export type Issue = Invitation & {
  secret: string
  codes?: Record<string, string>
}
export type Application = {
  id: number
  user_id: number
  status: string
  ip: string
  version_id: number
}
type Envelope<T> = { success: boolean; message?: string; data: T }
type Params = Record<string, string | number | undefined>

export async function readAdmin<T>(
  path: string,
  params?: Params,
  signal?: AbortSignal
): Promise<T> {
  const result = await api.get<Envelope<T>>(`/api/${path}`, {
    params,
    signal,
    timeout: 20000,
    disableDuplicate: true,
  })
  return requireServerSuccess(result.data).data
}

export async function writeAdmin<T>(
  path: string,
  body: unknown,
  method: 'post' | 'put' = 'post'
): Promise<T> {
  const result = await api[method]<Envelope<T>>(`/api/${path}`, body, {
    timeout: 60000,
    singleUseAuthorization: true,
  })
  return requireServerSuccess(result.data).data
}

export function useAdminList<T>(path: string, params?: Params) {
  const id = useAuthStore((state) => state.auth.user?.id)
  return useQuery({
    queryKey: ['invitation-admin', id, path, params],
    queryFn: ({ signal }) => readAdmin<T>(path, params, signal),
    retry: false,
    gcTime: 0,
  })
}

export function useAdminAction() {
  const client = useQueryClient()
  return useMutation({
    mutationFn: (run: () => Promise<void>) => run(),
    retry: false,
    gcTime: 0,
    onSettled: () =>
      client.invalidateQueries({ queryKey: ['invitation-admin'] }),
  })
}
