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
import { useTranslation } from 'react-i18next'

import { StaticDataTable } from '@/components/data-table'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'

import { getSyncLocaleOptions } from '../../constants'
import type { SyncLocale } from '../../types'
import {
  type useMetadataSync,
  isMetadataSyncable,
  REASON_LABELS,
} from './use-metadata-sync'

export function ModelSelectionStep({
  editor,
}: {
  editor: ReturnType<typeof useMetadataSync>
}) {
  const { t } = useTranslation()
  const {
    locale,
    busy,
    setLocale,
    setPreview,
    setSelection,
    setPage,
    load,
    preview,
    scope,
    setScope,
    search,
    setSearch,
    onlySyncable,
    setOnlySyncable,
    filteredCandidates,
    syncableCandidates,
    chooseModels,
    selected,
    candidates,
    pageCandidates,
    pageSyncable,
    pageSelectedCount,
    selection,
    currentPage,
    pageCount,
  } = editor
  return (
    <div className='space-y-4'>
      <div className='flex flex-wrap items-end gap-3'>
        <div className='space-y-1'>
          <Label>{t('Metadata language')}</Label>
          <Select
            value={locale}
            disabled={busy}
            items={getSyncLocaleOptions(t)}
            onValueChange={(value) => {
              if (value) setLocale(value as SyncLocale)
              setPreview(null)
              setSelection({})
              setPage(0)
              load.reset()
            }}
          >
            <SelectTrigger className='w-44' aria-label={t('Metadata language')}>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {getSyncLocaleOptions(t).map((option) => (
                <SelectItem key={option.value} value={option.value}>
                  {option.label}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </div>
        <Button variant='outline' disabled={busy} onClick={() => load.mutate()}>
          {t('Load metadata preview')}
        </Button>
      </div>
      {load.isPending && <LoadingState />}
      {load.isError && (
        <ErrorState
          description={
            load.error instanceof Error
              ? load.error.message
              : t('Failed to preview metadata')
          }
          onRetry={() => load.mutate()}
        />
      )}
      {preview && (
        <>
          <div className='text-muted-foreground space-y-1 text-xs break-all'>
            <p>
              {t('Models source')}: {preview.source.models_url}
            </p>
            <p>
              {t('Vendors source')}: {preview.source.vendors_url}
            </p>
            <p>
              {t('Metadata language')}: {preview.source.locale}
            </p>
          </div>
          <div className='flex flex-wrap gap-3'>
            <Select
              value={scope}
              onValueChange={(value) => {
                setScope(value ?? 'site')
                setPage(0)
              }}
              items={[
                { value: 'site', label: t('Models used on this site') },
                { value: 'catalog', label: t('Upstream model list') },
              ]}
            >
              <SelectTrigger
                aria-label={t('Sync scope')}
                className='w-full sm:w-64'
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectGroup>
                  <SelectItem value='site'>
                    {t('Models used on this site')}
                  </SelectItem>
                  <SelectItem value='catalog'>
                    {t('Upstream model list')}
                  </SelectItem>
                </SelectGroup>
              </SelectContent>
            </Select>
            <Input
              className='w-full sm:w-64'
              placeholder={t('Search models...')}
              aria-label={t('Search models')}
              value={search}
              onChange={(event) => {
                setSearch(event.target.value)
                setPage(0)
              }}
            />
          </div>
          <div className='space-y-3'>
            <div className='flex flex-wrap items-center gap-3'>
              <label className='flex cursor-pointer items-center gap-2 text-sm'>
                <Checkbox
                  checked={onlySyncable}
                  onCheckedChange={(checked) => {
                    setOnlySyncable(Boolean(checked))
                    setPage(0)
                  }}
                />
                {t('Only show syncable models')}
              </label>
              <p className='text-muted-foreground text-xs' role='status'>
                {t(
                  '{{total}} models · {{syncable}} syncable · {{skipped}} skipped this time',
                  {
                    total: filteredCandidates.length,
                    syncable: syncableCandidates.length,
                    skipped:
                      filteredCandidates.length - syncableCandidates.length,
                  }
                )}
              </p>
            </div>
            <div className='flex flex-wrap gap-2'>
              <Button
                variant='outline'
                size='sm'
                className='h-auto min-h-7 max-w-full py-1.5 whitespace-normal'
                disabled={busy || syncableCandidates.length === 0}
                onClick={() => chooseModels(syncableCandidates, true)}
              >
                {t('Select all syncable models (all pages, {{count}})', {
                  count: syncableCandidates.length,
                })}
              </Button>
              <Button
                variant='ghost'
                size='sm'
                disabled={busy || selected.length === 0}
                onClick={() => setSelection({})}
              >
                {t('Clear selection')}
              </Button>
            </div>
            {syncableCandidates.length === 0 && candidates.length > 0 && (
              <p className='text-muted-foreground text-sm'>
                {t(
                  'No models can be synced with the current filters. Adjust the search or sync scope.'
                )}
              </p>
            )}
          </div>
          <StaticDataTable
            data={pageCandidates}
            getRowKey={(item) => item.model_name}
            emptyContent={
              <EmptyState
                className='min-h-36 p-4'
                title={
                  onlySyncable
                    ? t('No syncable models')
                    : t('No models match these filters')
                }
                description={t(
                  'No models can be synced with the current filters. Adjust the search or sync scope.'
                )}
              />
            }
            columns={[
              {
                id: 'select',
                header: (
                  <Checkbox
                    checked={
                      pageSyncable.length > 0 &&
                      pageSelectedCount === pageSyncable.length
                    }
                    indeterminate={
                      pageSelectedCount > 0 &&
                      pageSelectedCount < pageSyncable.length
                    }
                    disabled={busy || pageSyncable.length === 0}
                    aria-label={t('Select syncable models on this page')}
                    onCheckedChange={(checked) =>
                      chooseModels(pageSyncable, Boolean(checked))
                    }
                  />
                ),
                cell: (item) =>
                  isMetadataSyncable(item) ? (
                    <Checkbox
                      checked={Object.hasOwn(selection, item.model_name)}
                      disabled={busy}
                      aria-label={t('Select {{name}}', {
                        name: item.model_name,
                      })}
                      onCheckedChange={(checked) =>
                        chooseModels([item], Boolean(checked))
                      }
                    />
                  ) : (
                    <span className='text-muted-foreground'>—</span>
                  ),
              },
              {
                id: 'name',
                header: t('Model'),
                cell: (item) => (
                  <span className='block max-w-64 font-mono text-sm break-all whitespace-normal'>
                    {item.model_name}
                  </span>
                ),
              },
              {
                id: 'kind',
                header: t('Planned action'),
                cell: (item) => t(REASON_LABELS[item.kind]),
              },
              {
                id: 'vendor',
                header: t('Vendor'),
                cell: (item) => item.upstream?.vendor || '—',
              },
            ]}
          />
          <div className='flex items-center justify-end gap-3 text-sm'>
            <span>{t('{{count}} models', { count: candidates.length })}</span>
            <Button
              variant='outline'
              size='sm'
              disabled={currentPage === 0}
              onClick={() => setPage(currentPage - 1)}
            >
              {t('Previous')}
            </Button>
            <span>
              {currentPage + 1} / {pageCount}
            </span>
            <Button
              variant='outline'
              size='sm'
              disabled={currentPage + 1 >= pageCount}
              onClick={() => setPage(currentPage + 1)}
            >
              {t('Next')}
            </Button>
          </div>
        </>
      )}
    </div>
  )
}
