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
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'

import { listBatchReviews } from '../lib/batch-review'
import { ReviewConfirmation, type Selection } from './batch-review-confirmation'

function ReviewQueue(props: { canConfirm: boolean; userId: number }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const labels = {
    link: t('Link batch'),
    refund: t('Refund reservation'),
    settle: t('Settle batch'),
  }
  const client = useQueryClient()
  const [offset, setOffset] = useState(0)
  const [selection, setSelection] = useState<Selection>()
  const query = useQuery({
    queryKey: ['audit', props.userId, 'all', 'batch-review', offset],
    queryFn: ({ signal }) => listBatchReviews(offset, signal),
    retry: false,
    gcTime: 0,
    refetchOnWindowFocus: false,
  })
  if (query.isError) return <ErrorState onRetry={() => void query.refetch()} />
  if (query.isPending) return <LoadingState />
  const rows = query.data
  return (
    <div className='space-y-3'>
      {!rows.length && <EmptyState title={t('No batches pending review')} />}
      {rows.map((row) => (
        <article
          className='space-y-2 rounded-lg border p-3 text-sm'
          key={row.operation_id}
        >
          <code className='block break-all'>{row.operation_id}</code>
          {row.batch_id && (
            <p className='break-all'>
              {t('Batch ID')} · {row.batch_id}
            </p>
          )}
          <p>
            {t('User ID')} {row.user_id} · {t('Token ID')} {row.token_id} ·{' '}
            {t('Channel ID')} {row.channel_id}
          </p>
          <p>
            {t('Reserved quota')} · {formatNumber(row.reserved, locale)}
          </p>
          {row.legacy && <p>{t('Legacy batch')}</p>}
          {['ledger_uncertain', 'budget'].includes(row.step) ? (
            <p>{t('Ledger verification required')}</p>
          ) : (
            props.canConfirm && (
              <div className='flex flex-wrap gap-2'>
                {(['link', 'settle', 'refund'] as const).map((action) =>
                  action === 'link' && row.batch_id ? null : (
                    <Button
                      key={action}
                      size='sm'
                      variant='outline'
                      disabled={query.isFetching}
                      onClick={() => setSelection({ row, action })}
                    >
                      {labels[action]}
                    </Button>
                  )
                )}
              </div>
            )
          )}
        </article>
      ))}
      <div className='flex flex-wrap gap-2'>
        <Button
          variant='outline'
          disabled={!offset}
          onClick={() => setOffset(offset - 100)}
        >
          {t('Previous')}
        </Button>
        <Button
          variant='outline'
          disabled={rows.length < 100}
          onClick={() => setOffset(offset + 100)}
        >
          {t('Next')}
        </Button>
        <Button
          variant='outline'
          disabled={query.isFetching}
          onClick={() => void query.refetch()}
        >
          {t('Refresh')}
        </Button>
      </div>
      {selection && props.canConfirm && (
        <ReviewConfirmation
          selection={selection}
          title={labels[selection.action]}
          close={() => setSelection(undefined)}
          complete={() => {
            setSelection(undefined)
            void client.invalidateQueries({
              queryKey: ['audit', props.userId, 'all'],
            })
          }}
        />
      )}
    </div>
  )
}

export function BatchReviewDialog(props: {
  canConfirm: boolean
  userId: number
}) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  return (
    <Dialog
      open={open}
      onOpenChange={setOpen}
      title={t('Batch reconciliation')}
      trigger={<Button variant='outline'>{t('Review batches')}</Button>}
    >
      {open && <ReviewQueue {...props} />}
    </Dialog>
  )
}
