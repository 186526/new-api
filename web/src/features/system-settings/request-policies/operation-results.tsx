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
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import type { z } from 'zod'

import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

type ResultProps<Result> = {
  resource: 'traffic_experiments' | 'rolling_budget' | 'exact_cache'
  schema: z.ZodType<Result>
  children: (result: Result) => ReactNode
}

export function OperationResults<Result>(props: ResultProps<Result>) {
  const { t } = useTranslation()
  const query = useQuery({
    queryKey: ['gateway-operations', props.resource],
    queryFn: async ({ signal }) => {
      const response = await api.get<{ success: boolean; data: unknown }>(
        `/api/option/${props.resource}`,
        { signal }
      )
      return props.schema.parse(requireServerSuccess(response.data).data)
    },
    retry: false,
    meta: { errorToast: false },
  })
  if (query.isPending) return <LoadingState inline />
  if (query.isError) {
    return (
      <ErrorState
        title={t('Request failed')}
        onRetry={() => void query.refetch()}
      />
    )
  }
  return (
    <div className='grid min-w-0 gap-3 text-sm'>
      <Button
        type='button'
        size='sm'
        variant='outline'
        className='justify-self-end'
        disabled={query.isFetching}
        onClick={() => void query.refetch()}
      >
        {t('Refresh')}
      </Button>
      {props.children(query.data)}
    </div>
  )
}
