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
import { useQuery } from '@tanstack/react-query'
import { useId, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Tabs, TabsList, TabsContent, TabsTrigger } from '@/components/ui/tabs'
import { formatTimestamp } from '@/lib/format'

import {
  listSnapshots,
  snapshotQuery,
  type ReplaySummary,
} from '../../lib/replay-api'
import { importBody, replayPath } from '../../lib/replay-request'
import { ManualReplay } from './manual-replay'
import { ShadowRunner } from './shadow-runner'

function ImportedSnapshot({ id }: { id: string }) {
  const { t } = useTranslation()
  const query = useQuery(snapshotQuery(id))
  if (query.isPending) return <LoadingState />
  if (query.isError) {
    return (
      <ErrorState
        title={t('Snapshot unavailable')}
        onRetry={() => void query.refetch()}
      />
    )
  }
  const snapshot = query.data
  const path = replayPath(snapshot.path)
  const body = importBody(snapshot)
  if (!body || !path) {
    return (
      <EmptyState
        title={
          snapshot.metadata_only
            ? t('Metadata only')
            : t('No request available')
        }
      />
    )
  }
  return <ManualReplay key={id} snapshot={snapshot} path={path} body={body} />
}

function SnapshotPicker(props: {
  items: ReplaySummary[]
  value: string
  onChange: (value: string) => void
}) {
  const { t } = useTranslation()
  const id = useId()
  return (
    <>
      <Label htmlFor={id}>{t('Snapshot')}</Label>
      <NativeSelect
        id={id}
        className='min-w-0 flex-1'
        value={props.value}
        onChange={(event) => props.onChange(event.currentTarget.value)}
      >
        <NativeSelectOption value=''>
          {t('Select a snapshot')}
        </NativeSelectOption>
        {!!props.value &&
          !props.items.some((row) => row.id === props.value) && (
            <NativeSelectOption value={props.value}>
              {props.value}
            </NativeSelectOption>
          )}
        {props.items.map((row) => (
          <NativeSelectOption key={row.id} value={row.id}>
            {formatTimestamp(row.created_at)} · {row.model} · {row.id}{' '}
            {row.metadata_only && t('Metadata only')}
          </NativeSelectOption>
        ))}
      </NativeSelect>
    </>
  )
}

export function ReplayWorkbench(props: { snapshotId?: string }) {
  const { t } = useTranslation()
  const [selected, setSelected] = useState(props.snapshotId ?? '')
  const [manual, setManual] = useState(true)
  const list = useQuery({
    queryKey: ['replay-snapshots'],
    queryFn: ({ signal }) => listSnapshots(signal),
    retry: false,
    gcTime: 0,
    meta: { errorToast: false },
    refetchOnWindowFocus: false,
  })
  return (
    <Tabs
      value={manual ? 'manual' : 'shadow'}
      onValueChange={(mode) => setManual(mode === 'manual')}
      className='size-full min-h-0'
    >
      <div className='flex min-w-0 flex-wrap items-center gap-2 border-b px-4 py-2'>
        <TabsList aria-label={t('Replay mode')}>
          <TabsTrigger value='manual'>{t('Manual')}</TabsTrigger>
          <TabsTrigger value='shadow'>{t('Shadow replay')}</TabsTrigger>
        </TabsList>
        {manual && (
          <SnapshotPicker
            value={selected}
            items={list.data ?? []}
            onChange={setSelected}
          />
        )}
        <Button
          size='sm'
          variant='outline'
          disabled={list.isFetching}
          onClick={() => void list.refetch()}
        >
          {list.isError ? t('Retry') : t('Refresh')}
        </Button>
      </div>
      {list.isError && (
        <p className='text-destructive px-4 text-sm' role='alert'>
          {t('Failed to load snapshots')}
        </p>
      )}
      <TabsContent
        value='manual'
        keepMounted
        className='min-h-0 overflow-y-auto'
      >
        {selected ? (
          <ImportedSnapshot id={selected} />
        ) : (
          <EmptyState title={t('Select a snapshot')} />
        )}
      </TabsContent>
      <TabsContent
        value='shadow'
        keepMounted
        className='min-h-0 overflow-y-auto'
      >
        <ShadowRunner selected={selected} items={list.data ?? []} />
      </TabsContent>
    </Tabs>
  )
}
