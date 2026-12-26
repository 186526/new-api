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
import { useMutation, useQuery } from '@tanstack/react-query'
import { useEffect, useId, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { EmptyState } from '@/components/empty-state'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Field, FieldLabel, FieldDescription } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Switch } from '@/components/ui/switch'
import { formatTimestamp } from '@/lib/format'
import { getServerErrorMessage } from '@/lib/server-error-message'

import {
  snapshotQuery,
  snapshotSummary,
  startRun,
  type ReplaySummary,
  type RunRequest,
} from '../../lib/replay-api'
import { liveRequest } from '../../lib/replay-request'
import { WorkbenchLayout } from '../shared/workbench-layout'
import { RunReports } from './run-report'

function SnapshotList(props: {
  items: ReplaySummary[]
  ids: string[]
  change: (item: ReplaySummary, checked: boolean) => void
}) {
  const { t } = useTranslation()
  return (
    <fieldset className='min-w-0 space-y-2'>
      <legend className='text-sm font-medium'>
        {t('Snapshots')} · {props.ids.length}/8
      </legend>
      <div className='max-h-60 divide-y overflow-y-auto rounded-md border'>
        {!props.items.length && <EmptyState />}
        {props.items.map((item) => {
          const checked = props.ids.includes(item.id)
          return (
            <FieldLabel
              key={item.id}
              className='flex cursor-pointer items-center gap-3 p-2'
            >
              <Checkbox
                checked={checked}
                aria-label={item.id}
                disabled={
                  item.metadata_only || (!checked && props.ids.length >= 8)
                }
                onCheckedChange={(value) => props.change(item, value)}
              />
              <span className='min-w-0 text-xs break-all'>
                {item.model} · {formatTimestamp(item.created_at)}
                {item.metadata_only && ` · ${t('Metadata only')}`}
                <span className='text-muted-foreground block font-mono'>
                  {item.id} {item.session?.slice(0, 8)}
                </span>
                <span className='text-muted-foreground block'>{item.path}</span>
              </span>
            </FieldLabel>
          )
        })}
      </div>
    </fieldset>
  )
}

function LiveOptions(props: {
  ids: string[]
  canWarm: boolean
  pending: boolean
  launch: (request: RunRequest) => void
}) {
  const { t } = useTranslation()
  const id = useId()
  const [channels, setChannels] = useState('')
  const [quota, setQuota] = useState('')
  const [warmup, setWarmup] = useState(false)
  const [confirm, setConfirm] = useState(false)
  const request = liveRequest({
    ids: props.ids,
    channels,
    quota,
    warmup: warmup && props.canWarm,
  })
  return (
    <div className='flex flex-col gap-3 border-t pt-4'>
      <Field>
        <FieldLabel htmlFor={id}>
          {t('Channel IDs (comma separated)')}
        </FieldLabel>
        <Input
          id={id}
          value={channels}
          placeholder='1, 2'
          onChange={(event) => setChannels(event.currentTarget.value)}
        />
        <FieldDescription>
          {t('Up to 4 channels and 16 requests per run.')}
        </FieldDescription>
      </Field>
      <Field>
        <FieldLabel htmlFor={`${id}-quota`}>{t('Maximum quota')}</FieldLabel>
        <Input
          id={`${id}-quota`}
          inputMode='numeric'
          value={quota}
          onChange={(event) => setQuota(event.currentTarget.value)}
        />
      </Field>
      <Field orientation='horizontal'>
        <Switch
          id={`${id}-warm`}
          checked={props.canWarm && warmup}
          disabled={!props.canWarm}
          onCheckedChange={setWarmup}
        />
        <FieldLabel htmlFor={`${id}-warm`}>
          {t('Warm up with earlier turns in the same session')}
        </FieldLabel>
      </Field>
      <Button
        type='button'
        disabled={props.pending || !request}
        onClick={() => setConfirm(true)}
      >
        {t('Start live replay')}
      </Button>
      <ConfirmDialog
        open={confirm}
        onOpenChange={setConfirm}
        title={t('Start live replay')}
        desc={t(
          'Send sanitized snapshots to channels {{channels}} with a quota limit of {{quota}}?',
          { channels, quota }
        )}
        confirmText={t('Confirm')}
        disabled={!request || props.pending}
        handleConfirm={() => {
          if (request) props.launch(request)
          setConfirm(false)
        }}
      />
    </div>
  )
}

function useSnapshotChoices(selected: string, recent: ReplaySummary[]) {
  const [imports, setImports] = useState<ReplaySummary[]>([])
  const [choices, setChoices] = useState<ReplaySummary[]>()
  // Observe the manual import without fetching a second copy or retaining its body.
  const { data: imported } = useQuery({
    ...snapshotQuery(selected),
    enabled: false,
    select: snapshotSummary,
  })
  useEffect(() => {
    if (!imported) return
    setImports((previous) => [
      imported,
      ...previous.filter((item) => item.id !== imported.id),
    ])
  }, [imported])

  const byId = new Map<string, ReplaySummary>()
  for (const item of [...imports, ...(choices ?? []), ...recent]) {
    byId.set(item.id, item)
  }
  const ordered = choices?.map((item) => item.id) ?? [selected]
  const checked = ordered.flatMap((id) => {
    const item = byId.get(id)
    return item && !item.metadata_only ? [item] : []
  })
  function change(item: ReplaySummary, value: boolean): void {
    setChoices(
      value ? [...checked, item] : checked.filter((row) => row.id !== item.id)
    )
  }
  const ids = checked.map((item) => item.id)
  const session = checked[0]?.session
  const canWarm =
    !!session &&
    ids.length > 1 &&
    checked.every((item) => item.session === session)
  return { items: [...byId.values()], ids, change, canWarm }
}

export function ShadowRunner(props: {
  selected: string
  items: ReplaySummary[]
}) {
  const { t } = useTranslation()
  const { items, ids, change, canWarm } = useSnapshotChoices(
    props.selected,
    props.items
  )
  const [runs, setRuns] = useState<string[]>([])
  const [report, setReport] = useState('')
  const start = useMutation({
    mutationFn: startRun,
    retry: false,
    meta: { errorToast: false },
    onSuccess: (run) => {
      setRuns((previous) => [run.id, ...previous])
      setReport(run.id)
    },
  })
  return (
    <WorkbenchLayout
      request={
        <>
          <SnapshotList ids={ids} change={change} items={items} />
          <Button
            type='button'
            variant='outline'
            disabled={start.isPending || !ids.length}
            onClick={() => start.mutate({ mode: 'offline', snapshot_ids: ids })}
          >
            {t('Compare offline')}
          </Button>
          <LiveOptions
            ids={ids}
            canWarm={canWarm}
            pending={start.isPending}
            launch={(request) => start.mutate(request)}
          />
          {start.isError && (
            <p role='alert' className='text-destructive text-sm'>
              {getServerErrorMessage(start.error, t('Request failed'))}
            </p>
          )}
        </>
      }
      response={<RunReports runs={runs} id={report} open={setReport} />}
    />
  )
}
