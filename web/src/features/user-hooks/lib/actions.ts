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
import { isAxiosError } from 'axios'

import { requireServerSuccess } from '@/lib/server-error-message'

import {
  createUserHook,
  deleteUserHookRequest,
  getUserHook,
  updateUserHook,
} from '../api'
import type {
  UserHookDetail,
  UserHookErrorBody,
  UserHookFormValues,
  UserHookSummary,
  UserHookTestResult,
} from '../types'

export function scriptValues(hook: UserHookDetail): UserHookFormValues {
  return {
    name: hook.name,
    description: hook.description,
    mode: hook.mode,
    enabled: hook.enabled,
    script: hook.script,
  }
}

export function hookErrorLine(error: unknown): number | undefined {
  if (!isAxiosError<UserHookErrorBody>(error)) return undefined
  const line = error.response?.data.data?.line
  return typeof line === 'number' && line > 0 ? line : undefined
}

export function hookErrorCode(error: unknown): string | undefined {
  if (!isAxiosError<UserHookErrorBody>(error)) return undefined
  return error.response?.data.code
}

export function hookErrorText(error: unknown, fallback: string): string {
  if (!isAxiosError<UserHookErrorBody>(error)) return fallback
  return error.response?.data.message ?? fallback
}

export function hookConflictRevision(error: unknown): number | undefined {
  if (hookErrorCode(error) !== 'user_hook_revision_conflict') return undefined
  if (!isAxiosError<UserHookErrorBody>(error)) return undefined
  return error.response?.data.data?.revision
}

export async function loadScript(
  id: number,
  signal?: AbortSignal
): Promise<UserHookDetail> {
  const hook = requireServerSuccess(await getUserHook(id, signal)).data
  if (!hook) throw new Error('Script not found')
  return hook
}

export async function saveNewScript(
  values: UserHookFormValues,
  signal: AbortSignal
): Promise<UserHookDetail> {
  const hook = requireServerSuccess(
    await createUserHook(values, { signal })
  ).data
  if (!hook) throw new Error('Script not saved')
  return hook
}

export async function saveChangedScript(
  id: number,
  values: UserHookFormValues,
  revision: number,
  signal: AbortSignal
): Promise<UserHookDetail> {
  const hook = requireServerSuccess(
    await updateUserHook(id, { ...values, revision }, { signal })
  ).data
  if (!hook) throw new Error('Script not saved')
  return hook
}

export async function setScriptEnabled(
  hook: UserHookSummary,
  enabled: boolean,
  signal: AbortSignal
): Promise<UserHookDetail> {
  const current = await loadScript(hook.id, signal)
  const saved = requireServerSuccess(
    await updateUserHook(
      hook.id,
      {
        ...scriptValues(current),
        enabled,
        revision: current.revision,
      },
      { signal }
    )
  ).data
  if (!saved) throw new Error('Script not saved')
  return saved
}

export async function removeScript(id: number, force: boolean): Promise<void> {
  await deleteUserHookRequest(id, force)
}

export function deleteConflictTokens(
  error: unknown
): Array<{ id: number; name: string }> | null {
  if (
    !isAxiosError<UserHookErrorBody>(error) ||
    error.response?.status !== 409
  ) {
    return null
  }
  return error.response.data.data?.tokens ?? []
}

export function testFailure(
  error: unknown,
  fallback: string
): { message: string; line?: number } {
  return { message: hookErrorText(error, fallback), line: hookErrorLine(error) }
}

export function testResponseLine(
  result: UserHookTestResult
): number | undefined {
  return typeof result.line === 'number' && result.line > 0
    ? result.line
    : undefined
}

export function testDuration(result: UserHookTestResult): number {
  return result.elapsed_ms ?? result.elapsed ?? 0
}
