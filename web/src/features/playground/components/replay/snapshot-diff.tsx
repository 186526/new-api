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
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'

import { snapshotQuery, type ReplaySnapshot } from '../../lib/replay-api'

type Change = { path: string; before: unknown; after: unknown }
const limit = 150

function fields(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === 'object'
}

// Compare JSON by path so reordered object keys do not become changes. Bound DOM work for large requests.
function differences(before: unknown, after: unknown): Change[] {
  const result: Change[] = []
  function visit(left: unknown, right: unknown, path: string): void {
    if (left === right || result.length > limit) return
    if (
      fields(left) &&
      fields(right) &&
      Array.isArray(left) === Array.isArray(right)
    ) {
      for (const key of new Set([
        ...Object.keys(left),
        ...Object.keys(right),
      ])) {
        const pointer = key.replaceAll('~', '~0').replaceAll('/', '~1')
        visit(
          Object.hasOwn(left, key) ? left[key] : undefined,
          Object.hasOwn(right, key) ? right[key] : undefined,
          `${path}/${pointer}`
        )
        if (result.length > limit) break
      }
      return
    }
    result.push({ path, before: left, after: right })
  }
  visit(before, after, '')
  return result
}

function Changes(props: { title: string; before: unknown; after: unknown }) {
  const { t } = useTranslation()
  if (props.before == null || props.after == null) return null
  const rows = differences(props.before, props.after)
  return (
    <div className='min-w-0 space-y-1'>
      <h4 className='text-xs font-medium'>{props.title}</h4>
      {!rows.length && (
        <p className='text-muted-foreground text-xs'>{t('No changes')}</p>
      )}
      {rows.slice(0, limit).map((item) => (
        <div key={item.path} className='font-mono text-xs break-all'>
          <p>{item.path}</p>
          {item.before !== undefined && (
            <p className='bg-destructive/10 px-1'>
              − {JSON.stringify(item.before)}
            </p>
          )}
          {item.after !== undefined && (
            <p className='bg-emerald-500/10 px-1'>
              + {JSON.stringify(item.after)}
            </p>
          )}
        </div>
      ))}
      {rows.length > limit && <p>{t('Showing the first 150 changes.')}</p>}
    </div>
  )
}

export function SnapshotDiff({ snapshot }: { snapshot: ReplaySnapshot }) {
  const { t } = useTranslation()
  if (snapshot.metadata_only || !snapshot.input) {
    return <p>{t('Metadata only')}</p>
  }
  if (!snapshot.attempts?.length) {
    return <EmptyState title={t('No comparison available')} />
  }
  return (
    <div className='flex max-h-96 flex-col gap-2 overflow-y-auto'>
      {snapshot.attempts.map((attempt, index) => (
        <details key={attempt.key} open={index === 0} className='space-y-2'>
          <summary className='cursor-pointer text-sm break-all'>
            #{attempt.channel_id} · {attempt.model} · {attempt.protocol} ·{' '}
            {attempt.status}
            {attempt.logical && ` · ${t('Logical request')}`}
          </summary>
          {attempt.converted == null && attempt.outbound == null && (
            <p>{t('No comparison available')}</p>
          )}
          <Changes
            title={t('Input → converted')}
            before={snapshot.input}
            after={attempt.converted}
          />
          <Changes
            title={
              attempt.converted == null
                ? t('Input → outbound')
                : t('Converted → outbound')
            }
            before={attempt.converted ?? snapshot.input}
            after={attempt.outbound}
          />
        </details>
      ))}
    </div>
  )
}

export function LogSnapshotDiff({ id }: { id: string }) {
  const { t } = useTranslation()
  const query = useQuery(snapshotQuery(id))
  if (query.isPending) return <LoadingState inline />
  if (query.isError) {
    return (
      <ErrorState
        title={t('Snapshot unavailable')}
        onRetry={() => void query.refetch()}
      />
    )
  }
  return <SnapshotDiff snapshot={query.data} />
}
