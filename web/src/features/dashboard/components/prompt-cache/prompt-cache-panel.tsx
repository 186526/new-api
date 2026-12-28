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
import { zodResolver } from '@hookform/resolvers/zod'
import { useQuery } from '@tanstack/react-query'
import { useId, useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Field, FieldError, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { TIME_RANGE_PRESETS } from '@/features/dashboard/constants'
import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { type PromptCacheHour, PromptCacheTable } from './prompt-cache-table'

const identifier = z
  .string()
  .trim()
  .refine(
    (value) =>
      !value ||
      (/^[1-9]\d*$/.test(value) && Number.isSafeInteger(Number(value)))
  )
  .optional()

const filtersSchema = z.object({
  days: z.string(),
  user_id: identifier,
  token_id: identifier,
  channel_id: identifier,
  group: z.string().trim(),
  model: z.string().trim(),
})
type Filters = z.infer<typeof filtersSchema>
const initialFilters: Filters = { days: '1', model: '', group: '' }

export default function PromptCachePanel() {
  const user = useAuthStore((state) => state.auth.user)
  if (!user || user.id <= 0) return null
  return (
    <CacheUsage
      key={`${user.id}-${user.role}`}
      viewer={user.id}
      admin={user.role >= ROLE.ADMIN}
    />
  )
}

function CacheUsage(props: { viewer: number; admin: boolean }) {
  const [filters, setFilters] = useState(initialFilters)
  const query = useQuery({
    queryKey: ['dashboard', 'prompt-cache', props.viewer, props.admin, filters],
    queryFn: async ({ signal }) => {
      const end = (Math.floor(Date.now() / 3600000) + 1) * 3600
      const response = await api.get<{
        success: boolean
        data: PromptCacheHour[]
      }>('/api/data/prompt-cache', {
        signal,
        // A reopened panel must not inherit the last panel's aborted request.
        disableDuplicate: true,
        timeout: 10000,
        params: {
          start_timestamp: end - Number(filters.days) * 86400,
          end_timestamp: end,
          user_id: props.admin
            ? Number(filters.user_id) || undefined
            : props.viewer,
          token_id: Number(filters.token_id) || undefined,
          channel_id: Number(filters.channel_id) || undefined,
          group: filters.group || undefined,
          model: filters.model || undefined,
        },
      })
      return requireServerSuccess(response.data).data
    },
    meta: { errorToast: false },
  })
  return (
    <div className='flex flex-col gap-4'>
      <CacheFilters admin={props.admin} onApply={setFilters} />
      {query.isPending && <LoadingState />}
      {query.isError && <ErrorState onRetry={() => void query.refetch()} />}
      {query.isSuccess &&
        (query.data.length === 0 ? (
          <EmptyState />
        ) : (
          <PromptCacheTable hours={query.data} />
        ))}
    </div>
  )
}

function CacheFilters(props: {
  admin: boolean
  onApply: (filters: Filters) => void
}) {
  const { t } = useTranslation()
  const prefix = useId()
  const form = useForm<Filters>({
    resolver: zodResolver(filtersSchema),
    defaultValues: initialFilters,
  })
  const fields = {
    user_id: t('User ID'),
    token_id: t('Token ID'),
    channel_id: t('Channel ID'),
    group: t('Group'),
    model: t('Model'),
  }
  function renderField(name: keyof typeof fields) {
    const id = prefix + name
    const invalid = !!form.formState.errors[name]
    return (
      <Field key={name} data-invalid={invalid}>
        <FieldLabel htmlFor={id}>{fields[name]}</FieldLabel>
        <Input
          id={id}
          {...form.register(name)}
          inputMode={name.endsWith('_id') ? 'numeric' : 'text'}
          aria-invalid={invalid}
          aria-describedby={invalid ? `${id}-error` : undefined}
          placeholder={name === 'user_id' ? t('All users') : undefined}
        />
        {invalid && (
          <FieldError id={`${id}-error`}>{t('Invalid ID')}</FieldError>
        )}
      </Field>
    )
  }
  return (
    <form
      className='flex flex-col gap-3'
      onSubmit={form.handleSubmit(props.onApply)}
    >
      <div className='grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-6'>
        <Field>
          <FieldLabel htmlFor={`${prefix}days`}>{t('Time range')}</FieldLabel>
          <NativeSelect
            id={`${prefix}days`}
            className='w-full'
            {...form.register('days')}
          >
            {TIME_RANGE_PRESETS.map((range) => (
              <NativeSelectOption key={range.days} value={range.days}>
                {t(range.label)}
              </NativeSelectOption>
            ))}
          </NativeSelect>
        </Field>
        {props.admin && renderField('user_id')}
        {renderField('token_id')}
        {renderField('channel_id')}
        {renderField('group')}
        {renderField('model')}
      </div>
      <div className='flex justify-end gap-2'>
        <Button
          type='button'
          variant='outline'
          onClick={() => {
            form.reset(initialFilters)
            props.onApply(initialFilters)
          }}
        >
          {t('Reset')}
        </Button>
        <Button type='submit'>{t('Apply')}</Button>
      </div>
    </form>
  )
}
