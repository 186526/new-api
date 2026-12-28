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

import type { ApiResponse } from '@/features/profile/types'
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

const endpoint = '/api/audit/batch-reconciliation'
export type BatchReview = {
  operation_id: string
  batch_id: string | null
  user_id: number
  token_id: number
  channel_id: number
  reserved: number
  step: string
  legacy: boolean
}

export type ReviewAction = 'link' | 'settle' | 'refund'

export const reviewInputs = z.object({
  reason: z
    .string()
    .trim()
    .min(1)
    .refine((value) => new TextEncoder().encode(value).length <= 2000),
  batch_id: z
    .string()
    .trim()
    .regex(/^[a-zA-Z0-9_-]{1,255}$/)
    .optional(),
  actual: z
    .string()
    .trim()
    .regex(/^\d+$/)
    .refine((value) => Number(value) <= 2147483647)
    .optional(),
})

export async function listBatchReviews(
  offset: number,
  signal: AbortSignal
): Promise<BatchReview[]> {
  const { data } = await api.get<ApiResponse<BatchReview[]>>(endpoint, {
    params: { offset },
    signal,
    disableDuplicate: true,
  })
  return requireServerSuccess(data).data ?? []
}

export async function reviewBatch(change: {
  operation_id: string
  action: ReviewAction
  reason: string
  batch_id?: string
  actual?: number
}): Promise<void> {
  const { data } = await api.post<ApiResponse>(endpoint, change, {
    timeout: 20000,
    singleUseAuthorization: true,
  })
  requireServerSuccess(data)
}
