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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Dialog } from '@/components/dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import type { ApiResponse } from '@/features/profile/types'
import { toIntlLocale } from '@/i18n/languages'
import { api } from '@/lib/api'
import { formatNumber } from '@/lib/format'
import { requireServerSuccess } from '@/lib/server-error-message'

import { parseModelsList } from '../../lib/channel-utils'
import type { Channel } from '../../types'

type Props = {
  channel: Pick<Channel, 'id' | 'models' | 'name'>
  canClear: boolean
  close: () => void
}
type Parameter = { model: string; parameter: string; ttl_seconds: number }

export function ParamLearningDialog(props: Props) {
  const { t } = useTranslation()
  const models = parseModelsList(props.channel.models)
  const [model, setModel] = useState(models[0] ?? '')
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) props.close()
      }}
      title={t('Learned parameters')}
      description={props.channel.name}
    >
      {models.length ? (
        <div className='grid gap-3'>
          <NativeSelect
            aria-label={t('Model')}
            className='w-full min-w-0'
            value={model}
            onChange={(event) => setModel(event.target.value)}
          >
            {models.map((name) => (
              <NativeSelectOption key={name} value={name}>
                {name}
              </NativeSelectOption>
            ))}
          </NativeSelect>
          <LearnedParameters
            key={model}
            channelId={props.channel.id}
            model={model}
            canClear={props.canClear}
          />
        </div>
      ) : (
        <EmptyState />
      )}
    </Dialog>
  )
}

function LearnedParameters(props: {
  channelId: number
  model: string
  canClear: boolean
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [confirm, setConfirm] = useState(false)
  const url = `/api/channel/${props.channelId}/param-learning`
  const params = { model: props.model }
  const query = useQuery({
    queryKey: ['channels', props.channelId, 'param-learning', props.model],
    queryFn: async ({ signal }) => {
      const response = await api.get<ApiResponse<Parameter[]>>(url, {
        params,
        signal,
        disableDuplicate: true,
      })
      return requireServerSuccess(response.data).data ?? []
    },
    gcTime: 0,
    retry: false,
    refetchInterval: 30000,
  })
  const clear = useMutation({
    mutationFn: async () => {
      const response = await api.delete<ApiResponse<number>>(url, {
        params,
        timeout: 5000,
      })
      requireServerSuccess(response.data)
    },
    retry: false,
    onSuccess: () => {
      setConfirm(false)
      void query.refetch()
    },
  })
  if (query.isPending) return <LoadingState />
  if (query.isError) return <ErrorState onRetry={() => void query.refetch()} />
  return (
    <>
      {query.data.length ? (
        <ul>
          {query.data.map((row) => (
            <li
              key={row.parameter}
              className='flex flex-wrap justify-between gap-2 border-b py-2 text-sm'
            >
              <code>{row.parameter}</code>
              <span>
                {t('Seconds remaining')} ·{' '}
                {formatNumber(row.ttl_seconds, locale)}
              </span>
            </li>
          ))}
        </ul>
      ) : (
        <EmptyState title={t('No learned parameters')} />
      )}
      <div className='flex justify-end gap-2'>
        <Button
          variant='outline'
          disabled={query.isFetching || clear.isPending}
          onClick={() => void query.refetch()}
        >
          {t('Refresh')}
        </Button>
        {props.canClear && (
          <Button
            variant='destructive'
            disabled={!query.data.length || clear.isPending}
            onClick={() => setConfirm(true)}
          >
            {t('Clear')}
          </Button>
        )}
      </div>
      {props.canClear && (
        <ConfirmDialog
          open={confirm}
          onOpenChange={setConfirm}
          title={t('Clear learned parameters?')}
          desc={props.model}
          confirmText={t('Confirm')}
          destructive
          isLoading={clear.isPending}
          handleConfirm={() => clear.mutate()}
        />
      )}
    </>
  )
}
