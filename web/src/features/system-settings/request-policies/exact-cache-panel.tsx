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
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Button } from '@/components/ui/button'
import { api } from '@/lib/api'
import { formatQuotaWithCurrency } from '@/lib/currency'
import { handleServerError } from '@/lib/handle-server-error'
import { requireServerSuccess } from '@/lib/server-error-message'

import { OperationResults } from './operation-results'
import { useMetricFormat } from './use-metric-format'

const usage = z.object({
  hits: z.int(),
  misses: z.int(),
  saved_quota: z.int(),
  bytes: z.int(),
  count: z.int(),
  max_bytes: z.int(),
})

function ClearExactCache() {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const client = useQueryClient()
  const mutation = useMutation({
    mutationFn: async () => {
      const response = await api.delete<{ success: boolean }>(
        '/api/option/exact_cache',
        { timeout: 10000 }
      )
      requireServerSuccess(response.data)
    },
    onSuccess: async () => {
      setOpen(false)
      await client.invalidateQueries({
        queryKey: ['gateway-operations', 'exact_cache'],
      })
    },
    onError: (error) => handleServerError(error),
    meta: { errorToast: false },
  })
  return (
    <>
      <Button
        type='button'
        className='justify-self-end'
        variant='destructive'
        size='sm'
        disabled={mutation.isPending}
        onClick={() => setOpen(true)}
      >
        {t('Clear cache')}
      </Button>
      <ConfirmDialog
        open={open}
        onOpenChange={setOpen}
        title={t('Clear cache')}
        desc={t('Delete cached responses and reset hit statistics?')}
        confirmText={t('Confirm')}
        destructive
        isLoading={mutation.isPending}
        handleConfirm={() => mutation.mutate()}
      />
    </>
  )
}

export default function ExactCachePanel() {
  const { t } = useTranslation()
  const { number, ratio } = useMetricFormat()
  return (
    <OperationResults resource='exact_cache' schema={usage}>
      {(result) => (
        <>
          <dl className='grid grid-cols-2 gap-3 sm:grid-cols-3'>
            {[
              [
                t('Hit Rate'),
                ratio(result.hits * 100, result.hits + result.misses, '%'),
              ],
              [t('Cache hits'), number(result.hits)],
              [t('Cache misses'), number(result.misses)],
              [t('Net savings'), formatQuotaWithCurrency(result.saved_quota)],
              [t('Count'), number(result.count)],
              [
                t('Storage'),
                `${number(result.bytes)} / ${number(result.max_bytes)} B`,
              ],
            ].map(([name, value]) => (
              <div key={name}>
                <dt className='text-muted-foreground'>{name}</dt>
                <dd className='font-medium tabular-nums'>{value}</dd>
              </div>
            ))}
          </dl>
          <ClearExactCache />
        </>
      )}
    </OperationResults>
  )
}
