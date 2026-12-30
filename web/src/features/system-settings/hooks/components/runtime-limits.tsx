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

import { SettingsControlGroup } from '../../components/settings-form-layout'
import { readDocument } from '../hookjs-setting'
import { defaultLimits } from '../lifecycle-settings'

export function RuntimeLimits(props: {
  raw: string
  onChange: (raw: string) => void
}) {
  const { t } = useTranslation()
  const doc = readDocument(props.raw)
  if (!doc) return null
  const limits = { ...defaultLimits, ...doc.runtime }
  const update = (key: keyof typeof defaultLimits, value: number | string) => {
    props.onChange(
      JSON.stringify(
        { ...doc, runtime: { ...doc.runtime, [key]: value } },
        null,
        2
      )
    )
  }
  const numbers = [
    ['admin_timeout_ms', t('Admin timeout (ms)'), 1, 2000],
    ['user_timeout_ms', t('User timeout (ms)'), 1, 100],
    ['input_bytes', t('Input limit (bytes)'), 1024, 1048576],
    ['max_actions', t('Action limit'), 1, 32],
  ] as const
  const memory = [
    ['admin_memory_mib', t('Admin memory (MiB)'), [8, 16, 32, 64]],
    ['user_memory_mib', t('User memory (MiB)'), [8, 16]],
  ] as const
  return (
    <SettingsControlGroup className='space-y-3'>
      <h3 className='text-sm font-medium'>{t('Runtime')}</h3>
      <div className='grid gap-3 sm:grid-cols-2 xl:grid-cols-4'>
        {numbers.map(([key, label, min, max]) => (
          <label key={key} className='grid min-w-0 gap-1 text-sm'>
            {label}
            <Input
              type='number'
              min={min}
              max={max}
              step={1}
              value={limits[key] || ''}
              aria-invalid={
                limits[key] < min ||
                limits[key] > max ||
                !Number.isInteger(limits[key])
              }
              onChange={(event) => update(key, Number(event.target.value))}
            />
          </label>
        ))}
        {memory.map(([key, label, options]) => (
          <label key={key} className='grid min-w-0 gap-1 text-sm'>
            {label}
            <NativeSelect
              className='w-full'
              value={limits[key]}
              onChange={(event) => update(key, Number(event.target.value))}
            >
              {options.map((option) => (
                <NativeSelectOption key={option} value={option}>
                  {option}
                </NativeSelectOption>
              ))}
            </NativeSelect>
          </label>
        ))}
        <label className='grid min-w-0 gap-1 text-sm'>
          {t('Plugin runtime')}
          <NativeSelect
            className='w-full'
            value={limits.plugin_engine}
            onChange={(event) => update('plugin_engine', event.target.value)}
          >
            <NativeSelectOption value='quickjs_worker'>
              QuickJS Worker
            </NativeSelectOption>
            <NativeSelectOption value='moejs'>MoeJS</NativeSelectOption>
          </NativeSelect>
        </label>
      </div>
    </SettingsControlGroup>
  )
}
