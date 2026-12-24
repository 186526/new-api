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
import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Input } from '@/components/ui/input'
import { Switch } from '@/components/ui/switch'

import { useUpdateOptions } from '../auth/use-update-options'
import { SettingsPageFormActions } from '../components/settings-page-context'
import { SettingsSection } from '../components/settings-section'

export type GatewayCacheValues = {
  'cache_setting.auto_inject': boolean
  'cache_setting.inject_tools': boolean
  'cache_setting.inject_system': boolean
  'cache_setting.inject_turn': boolean
  'cache_setting.minimum_tokens': number
  'cache_setting.max_breakpoints': number
  'gemini_cache_setting.enabled': boolean
  'gemini_cache_setting.ttl_seconds': number
  'gemini_cache_setting.renew_interval_minutes': number
  'gemini_cache_setting.minimum_tokens': number
  'batch_settlement_setting.batch_settle_enabled': boolean
  'batch_settlement_setting.poll_interval_seconds': number
  'batch_settlement_setting.max_track_seconds': number
  'batch_settlement_setting.precharge_per_request': number
}

const toggles = [
  'cache_setting.auto_inject',
  'cache_setting.inject_tools',
  'cache_setting.inject_system',
  'cache_setting.inject_turn',
  'gemini_cache_setting.enabled',
  'batch_settlement_setting.batch_settle_enabled',
] as const

const numbers = [
  'cache_setting.minimum_tokens',
  'gemini_cache_setting.ttl_seconds',
  'gemini_cache_setting.renew_interval_minutes',
  'gemini_cache_setting.minimum_tokens',
  'batch_settlement_setting.poll_interval_seconds',
  'batch_settlement_setting.max_track_seconds',
] as const

const switchLabels: Record<string, { label: string; description: string }> = {
  'cache_setting.auto_inject': {
    label: 'Add cache breakpoints',
    description: 'Marks a Claude prompt a client left unmarked.',
  },
  'cache_setting.inject_tools': {
    label: 'Mark the last tool',
    description: 'Puts a breakpoint on the last tool definition.',
  },
  'cache_setting.inject_system': {
    label: 'Mark the last system block',
    description: 'Puts a breakpoint on the last system block.',
  },
  'cache_setting.inject_turn': {
    label: 'Mark the previous turn',
    description: 'Puts a breakpoint on the second-to-last assistant turn.',
  },
  'gemini_cache_setting.enabled': {
    label: 'Reuse Gemini caches',
    description: 'Names a cachedContents prefix in later requests.',
  },
  'batch_settlement_setting.batch_settle_enabled': {
    label: 'Settle forwarded batches',
    description: 'Charges a batch once its output file is available.',
  },
}

const numberLabels: Record<string, { label: string; step: string }> = {
  'cache_setting.minimum_tokens': {
    label: 'Smallest marked prefix (tokens)',
    step: '1',
  },
  'gemini_cache_setting.ttl_seconds': {
    label: 'Gemini cache lifetime (seconds)',
    step: '60',
  },
  'gemini_cache_setting.renew_interval_minutes': {
    label: 'Renew interval (minutes)',
    step: '1',
  },
  'gemini_cache_setting.minimum_tokens': {
    label: 'Gemini minimum tokens',
    step: '1',
  },
  'batch_settlement_setting.poll_interval_seconds': {
    label: 'Poll interval (seconds)',
    step: '1',
  },
  'batch_settlement_setting.max_track_seconds': {
    label: 'Stop tracking after (seconds)',
    step: '60',
  },
}

// A cleared field reads as an empty string, which counts as zero rather than
// NaN, so the batch never sends "NaN" as a setting.
function numberOrZero(value: string): number {
  const parsed = Number(value)
  return Number.isFinite(parsed) ? parsed : 0
}

export function GatewayCacheSection(props: {
  defaultValues: GatewayCacheValues
}) {
  const { t } = useTranslation()
  const updateOptions = useUpdateOptions()
  const [values, setValues] = useState(props.defaultValues)
  // The options arrive after the first render, so the form takes the stored
  // values when they load while keeping whatever the administrator edited.
  useEffect(() => {
    setValues((current) =>
      JSON.stringify(current) === JSON.stringify(props.defaultValues)
        ? current
        : props.defaultValues
    )
  }, [props.defaultValues])
  const breakpoints = ['1', '2', '3', '4'] as const
  const changed = useMemo(
    () =>
      (Object.keys(values) as (keyof GatewayCacheValues)[]).filter(
        (key) => values[key] !== props.defaultValues[key]
      ),
    [values, props.defaultValues]
  )

  async function save() {
    if (changed.length === 0) {
      toast.info(t('No changes to save'))
      return
    }
    // One batch, so a later key failing leaves no partial save behind and the
    // server validates the group as one set.
    await updateOptions.mutateAsync({
      options: changed.map((key) => ({ key, value: values[key] })),
    })
  }

  return (
    <SettingsSection title={t('Caching and batch settlement')}>
      <p className='text-muted-foreground text-sm'>
        {t(
          'Prompt-cache breakpoints, Gemini cached contents and batch settlement share this page.'
        )}
      </p>
      <SettingsPageFormActions
        onSave={() => void save()}
        isSaving={updateOptions.isPending}
        isSaveDisabled={changed.length === 0}
      />
      <div className='grid gap-2'>
        {(['cache_setting.max_breakpoints'] as const).map((key) => (
          <label key={key} className='flex items-center justify-between gap-4'>
            <span className='text-sm'>{t('Breakpoints per request')}</span>
            <Input
              type='number'
              min={1}
              max={breakpoints.length}
              step={1}
              className='w-24'
              value={values[key]}
              onChange={(event) =>
                setValues((current) => ({
                  ...current,
                  [key]: numberOrZero(event.target.value),
                }))
              }
            />
          </label>
        ))}
        {numbers.map((key) => (
          <label key={key} className='flex items-center justify-between gap-4'>
            <span className='text-sm'>{t(numberLabels[key].label)}</span>
            <Input
              type='number'
              min={0}
              step={numberLabels[key].step}
              className='w-32'
              value={values[key]}
              onChange={(event) =>
                setValues((current) => ({
                  ...current,
                  [key]: numberOrZero(event.target.value),
                }))
              }
            />
          </label>
        ))}
        <label className='flex items-center justify-between gap-4'>
          <span className='text-sm'>{t('Batch precharge per request')}</span>
          <Input
            type='number'
            min={0}
            step='0.001'
            className='w-32'
            value={values['batch_settlement_setting.precharge_per_request']}
            onChange={(event) =>
              setValues((current) => ({
                ...current,
                'batch_settlement_setting.precharge_per_request': numberOrZero(
                  event.target.value
                ),
              }))
            }
          />
        </label>
        {toggles.map((key) => (
          <label key={key} className='flex items-center justify-between gap-4'>
            <span className='flex flex-col'>
              <span className='text-sm'>{t(switchLabels[key].label)}</span>
              <span className='text-muted-foreground text-xs'>
                {t(switchLabels[key].description)}
              </span>
            </span>
            <Switch
              checked={values[key]}
              onCheckedChange={(checked) =>
                setValues((current) => ({
                  ...current,
                  [key]: checked,
                }))
              }
            />
          </label>
        ))}
      </div>
    </SettingsSection>
  )
}
