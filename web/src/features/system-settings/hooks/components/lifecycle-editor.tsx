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
import { useState, useEffect } from 'react'
import { useTranslation } from 'react-i18next'

import { HookCodeEditor } from '@/components/hook-code-editor'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'

import { SettingsControlGroup } from '../../components/settings-form-layout'
import {
  readHookScriptFields,
  removeHookScriptField,
  replaceHookScriptFields,
  type HookScriptRule,
} from '../hookjs-setting'
import {
  isLifecycle,
  lifecycleNames,
  type Lifecycle,
} from '../lifecycle-examples'
import {
  bindHook,
  bindingFor,
  addLifecycleScript,
  renameLifecycleScript,
  type Binding,
} from '../lifecycle-settings'
import { LifecyclePreview } from './lifecycle-preview'

export type LifecycleProps = {
  raw: string
  onChange: (raw: string) => void
  events?: readonly Lifecycle[]
}

function BindingOptions(props: {
  binding: Binding
  update: (patch: Partial<Binding>) => void
}) {
  const { t } = useTranslation()
  return (
    <>
      <label className='grid min-w-32 gap-1 text-sm'>
        {t('Mode')}
        <NativeSelect
          className='w-full'
          value={props.binding.hook_mode}
          onChange={(event) =>
            props.update({
              hook_mode:
                event.target.value === 'observe' ? 'observe' : 'enforce',
            })
          }
        >
          <NativeSelectOption value='enforce'>{t('Apply')}</NativeSelectOption>
          <NativeSelectOption value='observe'>
            {t('Observe')}
          </NativeSelectOption>
        </NativeSelect>
      </label>
      <label className='grid min-w-32 gap-1 text-sm'>
        {t('On script error')}
        <NativeSelect
          className='w-full'
          value={props.binding.hook_on_error}
          onChange={(event) =>
            props.update({
              hook_on_error:
                event.target.value === 'reject' ? 'reject' : 'fallback_go',
            })
          }
        >
          <NativeSelectOption value='fallback_go'>
            {t('Use default')}
          </NativeSelectOption>
          <NativeSelectOption value='reject'>
            {t('Reject request')}
          </NativeSelectOption>
        </NativeSelect>
      </label>
    </>
  )
}

function ScriptFields(
  props: LifecycleProps & { name: Lifecycle; rule: HookScriptRule }
) {
  const { t } = useTranslation()
  const rule = props.rule
  const [key, setKey] = useState(rule.key)
  useEffect(() => setKey(rule.key), [rule.key])
  const otherKeys = new Set(
    readHookScriptFields(props.raw)
      .filter((other) => other.index !== rule.index)
      .map((other) => other.key.trim())
  )
  const invalid = otherKeys.has(key.trim()) || !key.trim()
  function rename(value: string): void {
    setKey(value)
    if (!value.trim() || otherKeys.has(value.trim())) return
    props.onChange(
      renameLifecycleScript(props.raw, props.name, rule.index, value.trim())
    )
  }
  const remove = () => {
    const raw = removeHookScriptField(props.raw, rule.index)
    props.onChange(bindHook(raw, props.name, { hook_script_key: '' }))
  }
  return (
    <div className='grid min-w-0 gap-3'>
      <div className='flex flex-wrap items-end gap-2'>
        <label className='grid min-w-40 flex-1 gap-1 text-sm'>
          {t('Script name')}
          <Input
            value={key}
            aria-invalid={invalid}
            onChange={(event) => rename(event.target.value)}
            onBlur={() => setKey(rule.key)}
          />
        </label>
        <Button type='button' variant='outline' onClick={remove}>
          {t('Delete rule')}
        </Button>
      </div>
      {invalid && (
        <span role='alert' className='text-destructive text-xs'>
          {t('Enter a unique script name')}
        </span>
      )}
      <HookCodeEditor
        hookScope={`lifecycle-${props.name}`}
        value={rule.script}
        onChange={(script) =>
          props.onChange(
            replaceHookScriptFields(props.raw, [{ index: rule.index, script }])
          )
        }
        ariaLabel={t('Script')}
        height='15rem'
      />
      <LifecyclePreview
        name={props.name}
        scriptKey={rule.key}
        raw={props.raw}
      />
    </div>
  )
}

export function LifecycleEditor(props: LifecycleProps) {
  const { t } = useTranslation()
  const events = props.events ?? lifecycleNames
  const [name, setName] = useState<Lifecycle>(events[0])
  const binding = bindingFor(props.raw, name)
  const rules = readHookScriptFields(props.raw).filter(
    (rule) => rule.mode === name
  )
  const selected = rules.find((rule) => rule.key === binding.hook_script_key)
  const update = (patch: Partial<Binding>) =>
    props.onChange(bindHook(props.raw, name, patch))
  return (
    <SettingsControlGroup className='grid min-w-0 gap-4'>
      <div className='flex flex-wrap items-end gap-3'>
        <label className='grid min-w-40 gap-1 text-sm'>
          {t('Hook lifecycle')}
          <NativeSelect
            value={name}
            className='w-full'
            disabled={events.length === 1}
            onChange={(event) => {
              if (isLifecycle(event.target.value)) setName(event.target.value)
            }}
          >
            {events.map((event) => (
              <NativeSelectOption key={event} value={event}>
                {event}
              </NativeSelectOption>
            ))}
          </NativeSelect>
        </label>
        <label className='grid min-w-40 flex-1 gap-1 text-sm'>
          {t('Hook script')}
          <NativeSelect
            value={binding.hook_script_key}
            className='w-full min-w-0'
            onChange={(event) =>
              update({ hook_script_key: event.target.value })
            }
          >
            <NativeSelectOption value=''>{t('Use default')}</NativeSelectOption>
            {rules.map((rule) => (
              <NativeSelectOption key={rule.index} value={rule.key}>
                {rule.key}
              </NativeSelectOption>
            ))}
          </NativeSelect>
        </label>
        {selected && <BindingOptions binding={binding} update={update} />}
        <Button
          type='button'
          variant='outline'
          onClick={() => props.onChange(addLifecycleScript(props.raw, name))}
        >
          {t('New script')}
        </Button>
      </div>
      {selected && (
        <ScriptFields
          key={selected.index}
          {...props}
          name={name}
          rule={selected}
        />
      )}
    </SettingsControlGroup>
  )
}
