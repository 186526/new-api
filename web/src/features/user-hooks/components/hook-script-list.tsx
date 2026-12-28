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
import { Copy, FileCode2, Plus, Search, Trash2 } from 'lucide-react'
import { useDeferredValue, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Switch } from '@/components/ui/switch'
import { cn } from '@/lib/utils'

import type { UserHookSummary } from '../types'

function HookScriptListStatus(props: {
  loading: boolean
  empty: boolean
  filtered: boolean
}) {
  const { t } = useTranslation()
  if (props.loading) {
    return (
      <p
        role='status'
        className='text-muted-foreground py-8 text-center text-sm'
      >
        {t('Loading scripts...')}
      </p>
    )
  }
  if (!props.empty) return null
  return (
    <EmptyState
      icon={FileCode2}
      title={props.filtered ? t('No scripts match') : t('No scripts')}
      description={
        props.filtered
          ? t('Try another name')
          : t('Create a script to get started')
      }
      className='min-h-44 border'
    />
  )
}

function HookScriptListBody(props: {
  hooks: UserHookSummary[]
  selectedId: number | null
  busy: boolean
  onSelect: (id: number) => void
  onToggle: (hook: UserHookSummary, enabled: boolean) => void
}) {
  const { t } = useTranslation()
  return (
    <ul className='flex flex-col gap-2' aria-label={t('Script list')}>
      {props.hooks.map((hook) => {
        const selected = hook.id === props.selectedId
        return (
          <li key={hook.id}>
            <div
              className={cn(
                'rounded-lg border p-3 transition-colors',
                selected ? 'border-primary bg-primary/5' : 'bg-background'
              )}
            >
              <button
                type='button'
                className='focus-visible:ring-ring flex w-full min-w-0 flex-col gap-2 text-left outline-none focus-visible:ring-2'
                aria-pressed={selected}
                disabled={props.busy}
                onClick={() => props.onSelect(hook.id)}
              >
                <span className='flex min-w-0 items-center gap-2'>
                  <span className='truncate text-sm font-medium'>
                    {hook.name}
                  </span>
                  <Badge variant='secondary' className='shrink-0 text-[11px]'>
                    {hook.mode === 'gateway' ? t('Gateway') : t('Redaction')}
                  </Badge>
                </span>
                {hook.description && (
                  <span className='text-muted-foreground line-clamp-2 text-xs'>
                    {hook.description}
                  </span>
                )}
                <span className='text-muted-foreground text-xs'>
                  {t('{{count}} API keys', { count: hook.bound_tokens })}
                </span>
              </button>
              <div className='mt-2 flex items-center justify-between gap-2 border-t pt-2'>
                <span className='text-xs'>
                  {hook.enabled ? t('Enabled') : t('Disabled')}
                </span>
                <Switch
                  aria-label={t('Enable {{name}}', { name: hook.name })}
                  checked={hook.enabled}
                  disabled={props.busy}
                  onCheckedChange={(enabled) => props.onToggle(hook, enabled)}
                />
              </div>
            </div>
          </li>
        )
      })}
    </ul>
  )
}

export function UserHookScriptList(props: {
  hooks: UserHookSummary[]
  selectedId: number | null
  count: number
  limit: number
  loading: boolean
  busy: boolean
  onSelect: (id: number) => void
  onCreate: () => void
  onCopy: () => void
  onDelete: () => void
  onToggle: (hook: UserHookSummary, enabled: boolean) => void
}) {
  const { t } = useTranslation()
  const canCreate = props.count < props.limit
  const [query, setQuery] = useState('')
  const deferredQuery = useDeferredValue(query.trim().toLocaleLowerCase())
  const visibleHooks = deferredQuery
    ? props.hooks.filter((hook) =>
        hook.name.toLocaleLowerCase().includes(deferredQuery)
      )
    : props.hooks
  return (
    <div className='flex min-w-0 flex-col gap-3'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <h3 className='text-sm font-medium'>{t('My scripts')}</h3>
        <span className='text-muted-foreground text-xs' aria-live='polite'>
          {t('{{used}} / {{limit}}', {
            used: props.count,
            limit: props.limit,
          })}
        </span>
      </div>
      <div className='flex flex-wrap gap-2'>
        <label className='relative min-w-0 flex-1 basis-44'>
          <span className='sr-only'>{t('Search scripts')}</span>
          <Search
            aria-hidden
            className='text-muted-foreground pointer-events-none absolute top-1/2 left-2 size-3.5 -translate-y-1/2'
          />
          <Input
            type='search'
            value={query}
            aria-label={t('Search by name')}
            placeholder={t('Search scripts')}
            className='h-7 pl-7 text-xs'
            onChange={(event) => setQuery(event.target.value)}
          />
        </label>
        <Button
          type='button'
          size='sm'
          disabled={props.busy || !canCreate || props.loading}
          title={canCreate ? undefined : t('Script limit reached')}
          onClick={props.onCreate}
        >
          <Plus aria-hidden />
          {t('New script')}
        </Button>
        <Button
          type='button'
          size='sm'
          variant='outline'
          disabled={props.busy || !canCreate || props.selectedId === null}
          onClick={props.onCopy}
        >
          <Copy aria-hidden />
          {t('Duplicate')}
        </Button>
        <Button
          type='button'
          size='sm'
          variant='outline'
          disabled={props.busy || props.selectedId === null}
          onClick={props.onDelete}
        >
          <Trash2 aria-hidden />
          {t('Delete')}
        </Button>
      </div>
      <HookScriptListStatus
        loading={props.loading}
        empty={visibleHooks.length === 0}
        filtered={deferredQuery.length > 0}
      />
      {!props.loading && visibleHooks.length > 0 && (
        <HookScriptListBody
          hooks={visibleHooks}
          selectedId={props.selectedId}
          busy={props.busy}
          onSelect={props.onSelect}
          onToggle={props.onToggle}
        />
      )}
    </div>
  )
}
