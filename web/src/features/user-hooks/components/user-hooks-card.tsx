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
import { zodResolver } from '@hookform/resolvers/zod'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useMemo } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { requireServerSuccess } from '@/lib/server-error-message'

import { getUserHookGuardrails, listUserHooks } from '../api'
import { getUserHookSchema } from '../lib'
import type { UserHookFormValues, UserHookGuardrails } from '../types'
import { UserHooksView } from './user-hooks-view'

const BLANK_SCRIPT = `request.on().addHook(() => ({ action: 'pass' }))`

function newDraft(): UserHookFormValues {
  return {
    name: '',
    description: '',
    mode: 'gateway',
    enabled: true,
    script: BLANK_SCRIPT,
  }
}

export function UserHooksCard(props: { guardrails?: UserHookGuardrails }) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const ownedGuardrailsQuery = useQuery({
    queryKey: ['user-hook-guardrails'],
    queryFn: async () =>
      requireServerSuccess(await getUserHookGuardrails()).data,
    enabled: props.guardrails === undefined,
  })
  const guardrails = props.guardrails ?? ownedGuardrailsQuery.data
  const hooksQuery = useQuery({
    queryKey: ['user-hooks'],
    queryFn: async () => requireServerSuccess(await listUserHooks()).data,
    enabled: !!guardrails?.available,
    retry: false,
    meta: { errorToast: false, redirectOnServerError: false },
  })
  const hooks = hooksQuery.data?.hooks ?? []
  const maxScriptBytes = guardrails?.max_script_bytes ?? 32768
  const schema = useMemo(
    () => getUserHookSchema(t, maxScriptBytes),
    [t, maxScriptBytes]
  )
  const form = useForm<UserHookFormValues>({
    resolver: zodResolver(schema),
    defaultValues: newDraft(),
  })

  async function refreshScripts(): Promise<void> {
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: ['user-hooks'] }),
      queryClient.invalidateQueries({
        queryKey: ['token-redaction-hook-scripts'],
      }),
    ])
  }

  if (!guardrails?.available) return null
  return (
    <UserHooksView
      guardrails={guardrails}
      hooks={hooks}
      hooksLoading={hooksQuery.isPending}
      hooksError={hooksQuery.isError}
      onRetryHooks={() => void hooksQuery.refetch()}
      form={form}
      defaults={newDraft()}
      onScriptsChanged={refreshScripts}
    />
  )
}
