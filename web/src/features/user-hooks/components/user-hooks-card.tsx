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

import type {
  MonacoEditorHandle,
  MonacoEditorTypesLib,
} from '@/components/monaco-editor'
import { handleServerError } from '@/lib/handle-server-error'
import { requireServerSuccess } from '@/lib/server-error-message'

import { getUserHookGuardrails, getUserHookTypes, listUserHooks } from '../api'
import { getUserHookSchema } from '../lib'
import { hookErrorCode, saveNewScript, scriptValues } from '../lib/actions'
import type { UserHookDetail, UserHookFormValues } from '../types'
import { UserHooksView } from './user-hooks-view'

const BLANK_SCRIPT = `function requestHook(input) {
  return { action: 'pass' }
}
`

function newDraft(): UserHookFormValues {
  return {
    name: '',
    description: '',
    mode: 'gateway',
    enabled: true,
    // The save endpoint compiles every source as a request script first.
    // Keep text-to-tool recovery on so a redaction draft can still be saved.
    script: BLANK_SCRIPT,
  }
}

export function UserHooksCard() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const guardrailsQuery = useQuery({
    queryKey: ['user-hook-guardrails'],
    queryFn: async () => requireServerSuccess(await getUserHookGuardrails()),
  })
  const guardrails = guardrailsQuery.data?.data
  const hooksQuery = useQuery({
    queryKey: ['user-hooks'],
    queryFn: async () => requireServerSuccess(await listUserHooks()),
    enabled: !!guardrails?.available,
  })
  const typesQuery = useQuery({
    queryKey: ['user-hook-types'],
    queryFn: getUserHookTypes,
    enabled: !!guardrails?.available,
    staleTime: Infinity,
  })
  const hooks = hooksQuery.data?.data?.hooks ?? []
  const maxScripts = guardrails?.max_scripts ?? 0
  const maxScriptBytes = guardrails?.max_script_bytes ?? 32768
  const [selectedId, setSelectedId] = useState<number | null>(null)
  const [saving, setSaving] = useState(false)
  const [loadRevision, setLoadRevision] = useState(0)
  const requestController = useRef<AbortController | null>(null)
  const mounted = useRef(true)
  const editorRef = useRef<MonacoEditorHandle | null>(null)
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

  if (guardrailsQuery.isPending) return null
  if (!guardrails?.available) return null
  const typesLib: MonacoEditorTypesLib | undefined = typesQuery.data
    ? { path: 'types.user.d.ts', content: typesQuery.data }
    : undefined

  return (
    <UserHooksView
      guardrails={guardrails}
      hooks={hooks}
      hooksLoading={hooksQuery.isPending}
      selectedId={selectedId}
      onSelectedIdChange={setSelectedId}
      form={form}
      onCreateDraft={createDraft}
      typesLib={typesLib}
      typesLibLoading={typesQuery.isPending}
      editorRef={editorRef}
      onSaveNew={save}
      defaults={newDraft()}
      onResetDraft={resetDraft}
      onSaved={(hook) => {
        setSelectedId(hook.id)
        void queryClient.invalidateQueries({ queryKey: ['user-hook-types'] })
        void queryClient.invalidateQueries({ queryKey: ['user-hooks'] })
        void queryClient.invalidateQueries({
          queryKey: ['token-redaction-hook-scripts'],
        })
      }}
      loadRevision={loadRevision}
    />
  )
}
