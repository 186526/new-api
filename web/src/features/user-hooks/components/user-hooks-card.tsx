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
import { useEffect, useMemo, useRef, useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { handleServerError } from '@/lib/handle-server-error'
import { requireServerSuccess } from '@/lib/server-error-message'

import { getUserHookGuardrails, listUserHooks } from '../api'
import { getUserHookSchema } from '../lib'
import { hookErrorCode, saveNewScript, scriptValues } from '../lib/actions'
import type {
  UserHookDetail,
  UserHookFormValues,
  UserHookGuardrails,
} from '../types'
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
  })
  const hooks = hooksQuery.data?.hooks ?? []
  const maxScripts = guardrails?.max_scripts ?? 0
  const maxScriptBytes = guardrails?.max_script_bytes ?? 32768
  const [selectedId, setSelectedId] = useState<number | null>(null)
  const [saving, setSaving] = useState(false)
  const [loadRevision, setLoadRevision] = useState(0)
  const requestController = useRef<AbortController | null>(null)
  const mounted = useRef(true)
  const schema = useMemo(
    () => getUserHookSchema(t, maxScriptBytes),
    [t, maxScriptBytes]
  )
  const form = useForm<UserHookFormValues>({
    resolver: zodResolver(schema),
    defaultValues: newDraft(),
  })

  function createDraft() {
    if (hooks.length >= maxScripts || saving) return
    requestController.current?.abort()
    setSelectedId(null)
    form.reset(newDraft())
  }

  function resetDraft() {
    requestController.current?.abort()
    setLoadRevision((revision) => revision + 1)
  }

  async function save(values: UserHookFormValues): Promise<UserHookDetail> {
    setSaving(true)
    const controller = new AbortController()
    requestController.current?.abort()
    requestController.current = controller
    try {
      const saved = await saveNewScript(
        values,
        AbortSignal.any([
          controller.signal,
          AbortSignal.timeout(Math.max(guardrails?.timeout_ms ?? 500, 15_000)),
        ])
      )
      if (!mounted.current) return saved
      setSaving(false)
      setSelectedId(saved.id)
      form.reset(scriptValues(saved))
      await queryClient.invalidateQueries({
        queryKey: ['user-hooks', 'detail', saved.id],
      })
      await queryClient.invalidateQueries({ queryKey: ['user-hooks'] })
      await queryClient.invalidateQueries({
        queryKey: ['token-redaction-hook-scripts'],
      })
      toast.success(t('Script saved'))
      return saved
    } catch (error) {
      if (!mounted.current) throw error
      if (hookErrorCode(error) === 'user_hook_revision_conflict') {
        setLoadRevision((revision) => revision + 1)
        toast.error(t('Script was changed elsewhere. Reload it and try again.'))
        setSelectedId(null)
        await queryClient.invalidateQueries({ queryKey: ['user-hooks'] })
        throw error
      }
      handleServerError(error, t('Could not save the script'))
      throw error
    } finally {
      if (requestController.current === controller) {
        requestController.current = null
      }
      if (mounted.current) setSaving(false)
    }
  }

  useEffect(() => {
    mounted.current = true
    return () => {
      mounted.current = false
      requestController.current?.abort()
    }
  }, [])

  if (!guardrails?.available) return null
  return (
    <UserHooksView
      guardrails={guardrails}
      hooks={hooks}
      hooksLoading={hooksQuery.isPending}
      hooksError={hooksQuery.isError}
      onRetryHooks={() => void hooksQuery.refetch()}
      loadHookList={() => hooksQuery.refetch().then(() => undefined)}
      selectedId={selectedId}
      onSelectedIdChange={setSelectedId}
      form={form}
      onCreateDraft={createDraft}
      onSaveNew={save}
      defaults={newDraft()}
      onResetDraft={resetDraft}
      onSaved={(hook) => {
        setSelectedId(hook.id)
        void queryClient.invalidateQueries({ queryKey: ['user-hooks'] })
        void queryClient.invalidateQueries({
          queryKey: ['token-redaction-hook-scripts'],
        })
      }}
      loadRevision={loadRevision}
    />
  )
}
