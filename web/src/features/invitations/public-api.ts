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
import { createServerError } from '@/lib/server-error-message'

export type Resolution = {
  ticket: string
  mode: 'open' | 'single' | 'key' | 'code' | 'email'
  label: string
  approval: boolean
  email_required: boolean
}
export type Status = {
  status: 'pending' | 'approved' | 'rejected' | 'expired' | 'revoked'
  reason?: string
}

// The dashboard client attaches an access token and retries unauthorized requests.
// These anonymous, single-use credentials must never go through that interceptor.
export async function inviteRequest<T>(
  path: string,
  body: unknown,
  turnstile = ''
): Promise<T> {
  const query = turnstile ? `?${new URLSearchParams({ turnstile })}` : ''
  const response = await fetch(`/api/invite/${path}${query}`, {
    method: 'POST',
    credentials: 'omit',
    cache: 'no-store',
    redirect: 'error',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
    signal: AbortSignal.timeout(30000),
  })
  const result: { success: boolean; data: T; message?: string } =
    await response.json()
  if (!response.ok || !result.success) throw createServerError(result)
  return result.data
}

export function needsProof(invite: Resolution): boolean {
  return (
    invite.email_required || invite.mode === 'key' || invite.mode === 'code'
  )
}
