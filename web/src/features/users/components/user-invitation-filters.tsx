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

import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'

import { claimStatusSchema, type InvitationFilters } from '../types'

interface UserInvitationFiltersProps {
  filters: InvitationFilters
  onChange: (patch: InvitationFilters) => void
}

export function UserInvitationFilters(props: UserInvitationFiltersProps) {
  const { t } = useTranslation()
  const fields = [
    { field: 'template_id', label: t('Template ID') },
    { field: 'batch_id', label: t('Batch ID') },
  ] as const
  return (
    <>
      {fields.map(({ field, label }) => (
        <Input
          key={field}
          aria-label={label}
          className='w-full sm:w-36'
          placeholder={label}
          inputMode='numeric'
          value={props.filters[field] ?? ''}
          onChange={(event) => {
            const raw = event.target.value
            if (!raw) {
              props.onChange({ [field]: undefined })
            } else if (
              /^[1-9]\d*$/.test(raw) &&
              Number.isSafeInteger(Number(raw))
            ) {
              props.onChange({ [field]: Number(raw) })
            }
          }}
        />
      ))}
      <NativeSelect
        aria-label={t('Claim status')}
        value={props.filters.claim_status ?? ''}
        onChange={(event) => {
          const status = claimStatusSchema.safeParse(event.target.value)
          props.onChange({ claim_status: status.data })
        }}
      >
        <NativeSelectOption value=''>{t('Claim status')}</NativeSelectOption>
        <NativeSelectOption value='unclaimed'>
          {t('Unclaimed')}
        </NativeSelectOption>
        <NativeSelectOption value='pending'>
          {t('Pending approval')}
        </NativeSelectOption>
        <NativeSelectOption value='claimed'>{t('Claimed')}</NativeSelectOption>
      </NativeSelect>
    </>
  )
}
