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
import { AlertCircle, FileCode2, RefreshCw } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import type { UseFormReturn } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Button } from '@/components/ui/button'
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from '@/components/ui/card'
import {
  Empty,
  EmptyContent,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from '@/components/ui/empty'
import { IconBadge } from '@/components/ui/icon-badge'
import { handleServerError } from '@/lib/handle-server-error'

import {
  deleteConflictTokens,
  hookErrorLine,
  hookErrorCode,
  saveNewScript,
  loadScript,
  removeScript,
  scriptValues,
  saveChangedScript,
  setScriptEnabled,
} from '../lib/actions'
import type {
  UserHookDetail,
  UserHookFormValues,
  UserHookGuardrails,
  UserHookSummary,
} from '../types'
import { UserHookScriptForm } from './hook-script-form'
import { UserHookScriptList } from './hook-script-list'
import { UserHooksTestPanel } from './user-hooks-test-panel'

// The script's runtime limit does not include storing and reloading the row.
const HOOK_SERVICE_TIMEOUT_MS = 15_000

export interface UserHooksViewProps {
  guardrails: UserHookGuardrails
  hooks: UserHookSummary[]
  hooksLoading: boolean
  hooksError: boolean
  onRetryHooks: () => void
  form: UseFormReturn<UserHookFormValues>
  defaults: UserHookFormValues
  onScriptsChanged: () => Promise<void>
}

function ScriptLoadError(props: { onRetry: () => void }) {
  const { t } = useTranslation()
  return (
    <Empty>
      <EmptyHeader>
        <EmptyMedia variant='icon'>
          <AlertCircle />
        </EmptyMedia>
        <EmptyTitle>{t('hooks.user.listUnavailable')}</EmptyTitle>
        <EmptyDescription>
          {t('hooks.user.listUnavailableHelp')}
        </EmptyDescription>
      </EmptyHeader>
      <EmptyContent>
        <Button variant='outline' onClick={props.onRetry}>
          <RefreshCw data-icon='inline-start' />
          {t('Retry')}
        </Button>
      </EmptyContent>
    </Empty>
  )
}

export function UserHooksView(props: UserHooksViewProps) {
  const { t } = useTranslation()
  const [busy, setBusy] = useState(false)
  const [deleteTarget, setDeleteTarget] = useState<UserHookDetail | null>(null)
  const [boundTokens, setBoundTokens] = useState<
    Array<{ id: number; name: string }>
  >([])
  const [deleting, setDeleting] = useState(false)
  const [scriptErrorLine, setScriptErrorLine] = useState<number>()
  const [savePending, setSavePending] = useState(false)
  const [selectedId, setSelectedId] = useState<number | null>(null)
  const [draftVersion, setDraftVersion] = useState(0)
  const baselineRef = useRef(props.defaults)
  const [revision, setRevision] = useState<number>()
  const unsaved =
    JSON.stringify(props.form.watch()) !== JSON.stringify(baselineRef.current)
  const saveFallback = t('Could not save the script')

  useEffect(() => {
    const script = props.form.watch('script')
    if (scriptErrorLine && scriptErrorLine > script.split('\n').length) {
      setScriptErrorLine(undefined)
    }
  }, [props.form, scriptErrorLine])

  useEffect(() => {
    if (draftVersion > 0) props.form.setFocus('name')
  }, [draftVersion, props.form])

  function resetEditor(hook?: UserHookDetail) {
    const values = hook ? scriptValues(hook) : props.defaults
    props.form.reset(values)
    baselineRef.current = values
    setSelectedId(hook?.id ?? null)
    setRevision(hook?.revision)
    setScriptErrorLine(undefined)
    setDraftVersion(0)
  }

  function createDraft(values = props.defaults) {
    props.form.reset(values)
    baselineRef.current = props.defaults
    setSelectedId(null)
    setRevision(undefined)
    setScriptErrorLine(undefined)
    setDraftVersion((version) => version + 1)
  }

  function resetDraft() {
    if (busy || savePending || deleting) return
    if (selectedId === null) createDraft()
    else void selectScript(selectedId)
  }

  async function selectScript(id: number) {
    setBusy(true)
    try {
      resetEditor(
        await loadScript(id, AbortSignal.timeout(HOOK_SERVICE_TIMEOUT_MS))
      )
    } catch (error) {
      handleServerError(error, t('Could not load the script'))
    } finally {
      setBusy(false)
    }
  }

  async function copyScript() {
    if (selectedId === null) return
    setBusy(true)
    try {
      const hook = await loadScript(
        selectedId,
        AbortSignal.timeout(HOOK_SERVICE_TIMEOUT_MS)
      )
      const values: UserHookFormValues = {
        ...scriptValues(hook),
        name: `${hook.name} ${t('Copy')}`,
      }
      createDraft(values)
    } catch (error) {
      handleServerError(error, t('Could not copy the script'))
    } finally {
      setBusy(false)
    }
  }

  async function toggleScript(hook: UserHookSummary, enabled: boolean) {
    setBusy(true)
    try {
      const signal = AbortSignal.timeout(HOOK_SERVICE_TIMEOUT_MS)
      const saved =
        selectedId === hook.id && revision !== undefined
          ? await saveChangedScript(
              hook.id,
              { ...baselineRef.current, enabled },
              revision,
              signal
            )
          : await setScriptEnabled(hook, enabled, signal)
      const values = scriptValues(saved)
      if (selectedId === saved.id) {
        props.form.setValue('enabled', saved.enabled)
        baselineRef.current = values
        setRevision(saved.revision)
      }
      await props.onScriptsChanged()
      toast.success(t('Script updated'))
    } catch (error) {
      handleServerError(error, t('Could not update the script'))
    } finally {
      setBusy(false)
    }
  }

  function renderList() {
    const hasScripts = props.hooks.length > 0
    return (
      <div
        className={
          hasScripts
            ? 'grid gap-6 xl:grid-cols-[300px_minmax(0,1fr)]'
            : 'min-w-0'
        }
      >
        {hasScripts && (
          <UserHookScriptList
            hooks={props.hooks}
            selectedId={selectedId}
            count={props.hooks.length}
            limit={props.guardrails.max_scripts}
            loading={props.hooksLoading}
            busy={busy || deleting || savePending}
            onSelect={(id) => void selectScript(id)}
            onCreate={() => createDraft()}
            onCopy={() => void copyScript()}
            onDelete={() => void requestDelete()}
            onToggle={(hook, enabled) => void toggleScript(hook, enabled)}
          />
        )}
        <form
          className={
            hasScripts
              ? 'min-w-0 border-t pt-5 xl:border-t-0 xl:border-l xl:pt-0 xl:pl-6'
              : 'min-w-0'
          }
          onSubmit={(event) => {
            event.preventDefault()
            void saveScript()
          }}
          noValidate
          onKeyDown={(event) => {
            if (
              event.key === 'Enter' &&
              event.target instanceof HTMLInputElement
            ) {
              event.preventDefault()
            }
          }}
        >
          <UserHookScriptForm
            guardrails={props.guardrails}
            idPrefix='user-hook'
            form={props.form}
            compileLine={scriptErrorLine}
          />
          <Button
            type='button'
            disabled={savePending || busy}
            className='mt-4'
            onClick={() => void saveScript()}
          >
            {savePending ? t('Saving...') : t('Save script')}
          </Button>
          <UserHooksTestPanel
            form={props.form}
            onErrorLine={setScriptErrorLine}
            onReset={resetDraft}
            dirty={unsaved}
            timeoutMs={HOOK_SERVICE_TIMEOUT_MS}
          />
        </form>
      </div>
    )
  }

  function renderEmpty() {
    return (
      <Empty>
        <EmptyHeader>
          <EmptyMedia variant='icon'>
            <FileCode2 />
          </EmptyMedia>
          <EmptyTitle>{t('hooks.user.empty.title')}</EmptyTitle>
          <EmptyDescription>
            {t('hooks.user.empty.description')}
          </EmptyDescription>
        </EmptyHeader>
        <EmptyContent className='flex-row flex-wrap justify-center'>
          <Button
            onClick={() => createDraft()}
            disabled={props.guardrails.max_scripts <= 0}
          >
            <FileCode2 data-icon='inline-start' />
            {t('New script')}
          </Button>
          <Button
            variant='outline'
            onClick={() => {
              window.location.assign('/keys')
            }}
          >
            {t('Go to API Keys')}
          </Button>
        </EmptyContent>
      </Empty>
    )
  }

  function renderScriptArea() {
    if (props.hooksError) {
      return <ScriptLoadError onRetry={props.onRetryHooks} />
    }
    if (props.hooksLoading) {
      return <p role='status'>{t('Loading scripts...')}</p>
    }
    if (props.hooks.length || draftVersion || selectedId !== null) {
      return renderList()
    }
    return renderEmpty()
  }

  async function requestDelete() {
    if (selectedId === null) return
    setBusy(true)
    try {
      const hook = await loadScript(
        selectedId,
        AbortSignal.timeout(HOOK_SERVICE_TIMEOUT_MS)
      )
      setBoundTokens([])
      setDeleteTarget(hook)
    } catch (error) {
      handleServerError(error, t('Could not load the script'))
    } finally {
      setBusy(false)
    }
  }

  // One request answers whether keys still point at the script: the delete
  // alone refuses with them named, and the dialog stays open so the next
  // confirm clears the keys as well. Its `open` must not follow
  // `deleteTarget`, which finishing a delete clears.
  async function deleteScript(force: boolean) {
    if (!deleteTarget) return
    setDeleting(true)
    try {
      await removeScript(deleteTarget.id, force)
      closeDelete()
      resetEditor()
      await props.onScriptsChanged()
      toast.success(t('Script deleted'))
    } catch (error) {
      const remaining = deleteConflictTokens(error)
      if (remaining) {
        setBoundTokens(remaining)
        return
      }
      handleServerError(error, t('Could not delete the script'))
      closeDelete()
    } finally {
      setDeleting(false)
    }
  }

  function closeDelete(): void {
    setDeleteTarget(null)
    setBoundTokens([])
  }

  async function saveScript(): Promise<void> {
    if (savePending || busy || deleting) return
    setScriptErrorLine(undefined)
    setSavePending(true)
    try {
      await props.form.handleSubmit(async (values) => {
        if (selectedId !== null && revision === undefined) {
          toast.error(t('Reload the script and try again.'))
          return
        }
        const signal = AbortSignal.timeout(HOOK_SERVICE_TIMEOUT_MS)
        const hook =
          selectedId === null
            ? await saveNewScript(values, signal)
            : await saveChangedScript(selectedId, values, revision ?? 0, signal)
        resetEditor(hook)
        await props.onScriptsChanged()
        toast.success(t('Script saved'))
      })()
    } catch (error) {
      if (hookErrorCode(error) === 'user_hook_revision_conflict') {
        toast.error(t('Script was changed elsewhere. Reload it and try again.'))
        return
      }
      setScriptErrorLine(hookErrorLine(error))
      handleServerError(error, saveFallback)
    } finally {
      setSavePending(false)
    }
  }

  return (
    <Card data-card-hover='false'>
      <CardHeader>
        <div className='flex items-start gap-3'>
          <IconBadge tone='primary' size='title'>
            <FileCode2 />
          </IconBadge>
          <div className='flex min-w-0 flex-col gap-1'>
            <CardTitle>{t('Hook scripts')}</CardTitle>
            <CardDescription>
              {t('Manage scripts used by your gateway and redaction')}
            </CardDescription>
          </div>
        </div>
      </CardHeader>
      <CardContent>{renderScriptArea()}</CardContent>
      <ConfirmDialog
        open={!!deleteTarget}
        onOpenChange={(open) => {
          if (!open) closeDelete()
        }}
        title={t('Delete script?')}
        desc={
          boundTokens.length > 0
            ? t(
                'This script is bound to {{names}}. Delete it and clear the bindings?',
                {
                  names: boundTokens.map((token) => token.name).join(', '),
                }
              )
            : t('This action cannot be undone.')
        }
        destructive
        isLoading={deleting}
        confirmText={
          boundTokens.length > 0 ? t('Delete and unbind') : t('Delete')
        }
        handleConfirm={() => void deleteScript(boundTokens.length > 0)}
      />
    </Card>
  )
}
