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
import { RefreshCw } from 'lucide-react'
import { useMemo, type ReactElement, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { toIntlLocale } from '@/i18n/languages'
import {
  createServerError,
  getServerErrorMessage,
} from '@/lib/server-error-message'

export type ChannelUsageDialogProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
  channelId: number
  channelName: string
}

type UsageDialogProps<Usage> = ChannelUsageDialogProps & {
  title: string
  queryKey: string
  contentClassName?: string
  load: (
    channelId: number,
    signal: AbortSignal
  ) => Promise<{
    success: boolean
    data?: Usage
    message?: string
  }>
  children: (usage: Usage, percent: Intl.NumberFormat) => ReactNode
}

export function UsageRow(props: { label: string; value: string }) {
  return (
    <div className='flex items-baseline justify-between gap-2 text-sm'>
      <span className='text-muted-foreground'>{props.label}</span>
      <span className='font-medium'>{props.value}</span>
    </div>
  )
}

export function UsageEmptyState(): ReactElement {
  const { t } = useTranslation()
  return <EmptyState className='min-h-0 py-4' title={t('No usage data')} />
}

export function ChannelUsageDialog<Usage>(
  props: UsageDialogProps<Usage>
): ReactElement {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const percent = useMemo(
    () =>
      new Intl.NumberFormat(locale, {
        style: 'percent',
        maximumFractionDigits: 1,
      }),
    [locale]
  )
  const query = useQuery({
    queryKey: ['channels', props.channelId, props.queryKey],
    queryFn: async ({ signal }) => {
      const response = await props.load(props.channelId, signal)
      signal.throwIfAborted()
      if (!response.success) {
        throw createServerError(response, t('Failed to fetch usage'))
      }
      return response.data ?? null
    },
    enabled: props.open,
    refetchInterval: false,
    refetchOnWindowFocus: false,
    retry: false,
    gcTime: 0,
    meta: { errorToast: false },
  })

  const refresh = (): void => {
    void query.refetch()
  }
  const content = (): ReactNode => {
    if (query.isLoading) return <LoadingState />
    if (query.isError) {
      return (
        <ErrorState
          description={getServerErrorMessage(
            query.error,
            t('Failed to fetch usage')
          )}
          onRetry={refresh}
        />
      )
    }
    if (query.data == null) return <UsageEmptyState />
    return props.children(query.data, percent)
  }

  return (
    <Dialog
      open={props.open}
      onOpenChange={props.onOpenChange}
      title={props.title}
      description={props.channelName}
      contentClassName={props.contentClassName ?? 'sm:max-w-lg'}
      bodyClassName='space-y-5'
      footer={
        <Button variant='outline' onClick={() => props.onOpenChange(false)}>
          {t('Close')}
        </Button>
      }
    >
      <div className='flex justify-end'>
        <Button
          variant='outline'
          size='sm'
          disabled={query.isFetching}
          onClick={refresh}
        >
          <RefreshCw
            className={
              query.isFetching ? 'mr-2 h-4 w-4 animate-spin' : 'mr-2 h-4 w-4'
            }
          />
          {t('Refresh')}
        </Button>
      </div>
      {content()}
    </Dialog>
  )
}
