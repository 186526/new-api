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

import { Button } from '@/components/ui/button'
import { Field, FieldDescription, FieldLabel } from '@/components/ui/field'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'
import type { UserHookSummary } from '@/features/user-hooks/types'

export type ApiKeyGatewayHookProps = {
  open: boolean
  hooks: UserHookSummary[]
  scriptId: number
  enabled: boolean
  onScriptChange: (id: number) => void
  onEnabledChange: (enabled: boolean) => void
}

export function ApiKeyGatewayHook(props: ApiKeyGatewayHookProps) {
  const { t } = useTranslation()
  return (
    <Field className='gap-3 rounded-lg border p-3'>
      <div className='flex flex-wrap items-start justify-between gap-2'>
        <div className='flex min-w-0 flex-col gap-1'>
          <FieldLabel>{t('Gateway Hook')}</FieldLabel>
          <FieldDescription className='text-xs'>
            {t('Run a script before forwarding')}
          </FieldDescription>
        </div>
        <Button
          variant='link'
          size='sm'
          render={
            <a href={new URL('/user-hooks', window.location.origin).href} />
          }
        >
          {t('Manage scripts')}
        </Button>
      </div>
      <ApiKeyGatewayHookSelect
        hooks={props.hooks}
        scriptId={props.scriptId}
        enabled={props.enabled}
        onScriptChange={props.onScriptChange}
        onEnabledChange={props.onEnabledChange}
      />
    </Field>
  )
}

function ApiKeyGatewayHookSelect(props: {
  hooks: UserHookSummary[]
  scriptId: number
  enabled: boolean
  onScriptChange: (id: number) => void
  onEnabledChange: (enabled: boolean) => void
}) {
  const { t } = useTranslation()
  const gatewayHooks = props.hooks.filter((hook) => hook.mode === 'gateway')
  const selectedHook = gatewayHooks.find((hook) => hook.id === props.scriptId)
  const value = selectedHook ? String(selectedHook.id) : 'none'

  return (
    <>
      <Select
        items={[
          { value: 'none', label: t('None') },
          ...gatewayHooks.map((hook) => ({
            value: String(hook.id),
            label: hook.name,
          })),
        ]}
        value={value}
        onValueChange={(next) =>
          props.onScriptChange(next === 'none' ? 0 : Number(next))
        }
      >
        <SelectTrigger
          id='api-key-gateway-hook'
          className='w-full'
          aria-label={t('keys.role.gatewayHook')}
        >
          <SelectValue placeholder={t('Select a script')} />
        </SelectTrigger>
        <SelectContent alignItemWithTrigger={false}>
          <SelectItem value='none'>{t('None')}</SelectItem>
          {gatewayHooks.map((hook) => (
            <SelectItem key={hook.id} value={String(hook.id)}>
              {hook.name}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
      <div className='flex items-center justify-between gap-3 border-t pt-3'>
        <span className='text-sm'>{t('Enable script')}</span>
        <Switch
          aria-label={t('keys.role.gatewayHookSwitch')}
          checked={props.enabled}
          disabled={props.scriptId === 0}
          onCheckedChange={props.onEnabledChange}
        />
      </div>
    </>
  )
}
