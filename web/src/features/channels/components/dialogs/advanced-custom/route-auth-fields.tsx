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
import { Separator } from '@/components/ui/separator'
import { cn } from '@/lib/utils'

import type { AdvancedCustomAuthMode } from '../../../lib/advanced-custom'
import type { AdvancedCustomRoute } from '../../../types'
import { routeEditorGridClassName } from './constants'
import { FieldBlock } from './field-block'

type RouteAuthFieldsProps = {
  route: AdvancedCustomRoute
  authMode: AdvancedCustomAuthMode
  onChange: (patch: Partial<AdvancedCustomRoute>) => void
}

export function RouteAuthFields(props: RouteAuthFieldsProps) {
  const { t } = useTranslation()
  const authMode = props.authMode

  const updateAuth = (field: 'name' | 'value', value: string) => {
    const currentAuth = props.route.auth
    if (!currentAuth || currentAuth.type === 'none') return
    props.onChange({
      auth: {
        type: currentAuth.type,
        name: currentAuth.name || '',
        value: currentAuth.value || '',
        [field]: value,
      },
    })
  }

  return (
    <>
      <Separator className='lg:hidden' />
      <div
        className={cn(
          'grid gap-4 md:grid-cols-2 lg:items-end lg:gap-2 lg:border-t lg:pt-2',
          routeEditorGridClassName
        )}
      >
        <span className='hidden lg:block' aria-hidden='true' />
        <FieldBlock
          label={t('Auth name')}
          className='lg:gap-1'
          labelClassName='lg:text-xs'
        >
          <Input
            value={props.route.auth?.name || ''}
            onChange={(event) => updateAuth('name', event.target.value)}
            placeholder={authMode === 'header' ? 'Authorization' : 'api_key'}
          />
        </FieldBlock>
        <FieldBlock
          label={t('Auth value')}
          className='lg:gap-1'
          labelClassName='lg:text-xs'
        >
          <Input
            value={props.route.auth?.value || ''}
            onChange={(event) => updateAuth('value', event.target.value)}
            placeholder={
              authMode === 'header' ? 'Bearer {api_key}' : '{api_key}'
            }
          />
        </FieldBlock>
        <span className='hidden lg:block' aria-hidden='true' />
        <span className='hidden lg:block' aria-hidden='true' />
        <span className='hidden lg:block' aria-hidden='true' />
        <span className='hidden lg:block' aria-hidden='true' />
      </div>
    </>
  )
}
