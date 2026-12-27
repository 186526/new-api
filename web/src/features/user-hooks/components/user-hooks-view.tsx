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
  selectedId: number | null
  onSelectedIdChange: (id: number | null) => void
  form: UseFormReturn<UserHookFormValues>
  onCreateDraft: () => void
  onResetDraft: () => void
  onSaveNew: (values: UserHookFormValues) => Promise<UserHookDetail>
  onSaved: (hook: UserHookDetail) => void
  loadHookList: () => Promise<void>
  defaults: UserHookFormValues
  loadRevision: number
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
  const selectedId = props.selectedId
  const baselineRef = useRef(JSON.stringify(props.defaults))
  const lastLoadRevision = useRef(props.loadRevision)
  const [revision, setRevision] = useState<number>()
  const unsaved = JSON.stringify(props.form.watch()) !== baselineRef.current
  const saveFallback = t('Could not save the script')

  useEffect(() => {
    const script = props.form.watch('script')
    if (scriptErrorLine && scriptErrorLine > script.split('\n').length) {
      setScriptErrorLine(undefined)
    }
  }, [props.form, scriptErrorLine])

  useEffect(() => {
    if (props.loadRevision === lastLoadRevision.current) return
    lastLoadRevision.current = props.loadRevision
    if (selectedId === null) {
      if (deleteTarget) return
      props.form.reset(props.defaults)
      baselineRef.current = JSON.stringify(props.defaults)
      setRevision(undefined)
      return
    }
    let active = true
    void loadScript(selectedId)
      .then((hook) => {
        if (!active) return
        props.form.reset(scriptValues(hook))
        baselineRef.current = JSON.stringify(scriptValues(hook))
        setRevision(hook.revision)
        setScriptErrorLine(undefined)
      })
      .catch((error) => {
        if (active) handleServerError(error, t('Could not load the script'))
      })
    return () => {
      active = false
    }
  }, [
    props.loadRevision,
    props.form,
    props.defaults,
    selectedId,
    deleteTarget,
    t,
  ])

  async function selectScript(id: number) {
    setBusy(true)
    try {
      const hook = await loadScript(id)
      const values = scriptValues(hook)
      props.form.reset(values)
      baselineRef.current = JSON.stringify(values)
      setRevision(hook.revision)
      props.onSelectedIdChange(hook.id)
      setScriptErrorLine(undefined)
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
      const hook = await loadScript(selectedId)
      const values: UserHookFormValues = {
        ...scriptValues(hook),
        name: `${hook.name} ${t('Copy')}`,
      }
      props.form.reset(values)
      baselineRef.current = JSON.stringify(values)
      setRevision(undefined)
      props.onSelectedIdChange(null)
    } catch (error) {
      handleServerError(error, t('Could not copy the script'))
    } finally {
      setBusy(false)
    }
  }

  async function toggleScript(hook: UserHookSummary, enabled: boolean) {
    setBusy(true)
    try {
      const saved = await setScriptEnabled(
        hook,
        enabled,
        AbortSignal.timeout(HOOK_SERVICE_TIMEOUT_MS)
      )
      const values = scriptValues(saved)
      if (selectedId === saved.id) {
        props.form.reset(values)
        baselineRef.current = JSON.stringify(values)
        setRevision(saved.revision)
      }
      toast.success(t('Script updated'))
    } catch (error) {
      handleServerError(error, t('Could not update the script'))
    } finally {
      setBusy(false)
    }
  }

  function renderList() {
    return (
      <div className='grid gap-6 xl:grid-cols-[300px_minmax(0,1fr)]'>
        <UserHookScriptList
          hooks={props.hooks}
          selectedId={selectedId}
          count={props.hooks.length}
          limit={props.guardrails.max_scripts}
          loading={props.hooksLoading}
          busy={busy || deleting}
          onSelect={(id) => void selectScript(id)}
          onCreate={props.onCreateDraft}
          onCopy={() => void copyScript()}
          onDelete={() => void requestDelete()}
          onToggle={(hook, enabled) => void toggleScript(hook, enabled)}
        />
        <form
          className='min-w-0 border-t pt-5 xl:border-t-0 xl:border-l xl:pt-0 xl:pl-6'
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
            onSave={() => void saveScript()}
            onReset={props.onResetDraft}
            dirty={unsaved}
            timeoutMs={props.guardrails.timeout_ms}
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
          <Button onClick={createFirstScript}>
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
    if (props.hooks.length > 0) return renderList()
    return renderEmpty()
  }

  function createFirstScript() {
    props.onCreateDraft()
    document.querySelector<HTMLInputElement>('#user-hook-name')?.focus()
  }

  async function requestDelete() {
    if (selectedId === null) return
    setBusy(true)
    try {
      const hook = await loadScript(selectedId)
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
      finishDelete()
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

  function finishDelete(): void {
    toast.success(t('Script deleted'))
    closeDelete()
    props.onSelectedIdChange(null)
    setRevision(undefined)
    const values: UserHookFormValues = {
      name: '',
      description: '',
      mode: 'gateway',
      enabled: true,
      script: props.defaults.script,
    }
    props.form.reset(values)
    baselineRef.current = JSON.stringify(values)
  }

  async function saveScript(forceNew = false): Promise<boolean> {
    if (savePending) return false
    let saved = false
    setScriptErrorLine(undefined)
    setSavePending(true)
    try {
      await props.form.handleSubmit(async (values) => {
        if (selectedId !== null && revision === undefined) {
          toast.error(t('Reload the script and try again.'))
          return
        }
        try {
          const hook =
            forceNew || selectedId === null
              ? await props.onSaveNew(values)
              : await saveChangedScript(
                  selectedId,
                  values,
                  revision ?? 0,
                  AbortSignal.timeout(HOOK_SERVICE_TIMEOUT_MS)
                )
          props.form.reset(scriptValues(hook))
          baselineRef.current = JSON.stringify(scriptValues(hook))
          setRevision(hook.revision)
          props.onSelectedIdChange(hook.id)
          props.onSaved(hook)
          void props.loadHookList()
          saved = true
        } catch (error) {
          const line = hookErrorLine(error)
          if (line) {
            setScriptErrorLine(line)
            return
          }
          handleServerError(error, saveFallback)
        }
      })()
    } finally {
      setSavePending(false)
    }
    return saved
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
