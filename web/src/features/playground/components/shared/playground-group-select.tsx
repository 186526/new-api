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
import { useId } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Field, FieldDescription, FieldLabel } from '@/components/ui/field'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { requireServerSuccess } from '@/lib/server-error-message'

import { getUserGroups } from '../../api'

const GROUPS_QUERY_KEY = ['playground-groups']

/**
 * Picker for the group a Tools or System One request is billed to. The console
 * session carries the identity, so the list is the caller's own groups; the
 * chosen name travels as the `X-Playground-Group` header (or the `group` search
 * parameter) rather than inside the request body.
 */
export function PlaygroundGroupSelect(props: {
  value: string
  onChange: (group: string) => void
  /** Adds an empty option that leaves the group to the server default. */
  allGroups?: boolean
  disabled?: boolean
  className?: string
  id?: string
}) {
  const { t } = useTranslation()
  const generatedId = useId()
  const id = props.id ?? generatedId
  const statusId = `${id}-status`
  const groups = useQuery({
    queryKey: GROUPS_QUERY_KEY,
    queryFn: async () => requireServerSuccess(await getUserGroups()),
    retry: false,
    meta: { errorToast: false },
  })
  const options = groups.data ?? []
  const unavailable = options.length === 0 && groups.isSuccess

  return (
    <Field data-invalid={groups.isError} className={props.className}>
      <FieldLabel htmlFor={id}>{t('Group')}</FieldLabel>
      <NativeSelect
        id={id}
        className='w-full'
        disabled={props.disabled}
        value={props.value}
        aria-describedby={statusId}
        onChange={(event) => props.onChange(event.currentTarget.value)}
      >
        {props.allGroups && (
          <NativeSelectOption value=''>{t('All groups')}</NativeSelectOption>
        )}
        {props.value !== '' &&
          !options.some((option) => option.value === props.value) && (
            <NativeSelectOption value={props.value}>
              {props.value}
            </NativeSelectOption>
          )}
        {options.map((option) => (
          <NativeSelectOption key={option.value} value={option.value}>
            {option.value}
          </NativeSelectOption>
        ))}
      </NativeSelect>
      <div id={statusId} role='status'>
        {groups.isPending && (
          <FieldDescription>{t('Loading groups...')}</FieldDescription>
        )}
        {groups.isError && (
          <div className='flex flex-wrap items-center gap-2'>
            <FieldDescription>{t('Failed to load groups')}</FieldDescription>
            <Button
              type='button'
              variant='outline'
              size='sm'
              disabled={groups.isFetching}
              onClick={() => void groups.refetch()}
            >
              {t('Retry')}
            </Button>
          </div>
        )}
        {unavailable && (
          <FieldDescription>
            {t('No groups are available to this account.')}
          </FieldDescription>
        )}
      </div>
    </Field>
  )
}
