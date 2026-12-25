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
import { Check, ShieldCheck, X } from 'lucide-react'
import { useId, type RefObject } from 'react'
import { useWatch, type UseFormReturn } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import {
  SideDrawerSection,
  SideDrawerSectionHeader,
} from '@/components/drawer-layout'
import type { MonacoEditorHandle } from '@/components/monaco-editor'
import { Field, FieldDescription, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'
import { formatNumber } from '@/lib/format'

import type { UserHookFormValues, UserHookGuardrails } from '../types'
import { HookScriptEditor } from './hook-script-editor'

export function UserHookScriptForm(props: {
  guardrails: UserHookGuardrails
  form: UseFormReturn<UserHookFormValues>
  typesLib?: { path: string; content: string }
  compileLine?: number
  editorModel: { id: number; line: number }
  editorRef: RefObject<MonacoEditorHandle | null>
  typesLibLoading: boolean
}) {
  const { t } = useTranslation()
  const id = useId()
  const script = useWatch({ control: props.form.control, name: 'script' })
  const mode = useWatch({ control: props.form.control, name: 'mode' })
  const enabled = useWatch({ control: props.form.control, name: 'enabled' })
  const errors = props.form.formState.errors
  const scriptBytes = new TextEncoder().encode(script).length

  return (
    <div className='flex min-w-0 flex-col gap-5'>
      <SideDrawerSection>
        <SideDrawerSectionHeader
          title={t('Permissions')}
          description={t('Choose what this script can change')}
          icon={<ShieldCheck className='size-4' />}
          iconTone='info'
        />
        <HookPermissionRow
          label={t('Rewrite the model')}
          description={t('Select another model')}
          enabled={props.guardrails.allow_model_rewrite}
        />
        <HookPermissionRow
          label={t('Reply directly')}
          description={t('Respond without upstream')}
          enabled={props.guardrails.allow_respond}
        />
      </SideDrawerSection>
      <div className='grid gap-4 sm:grid-cols-2'>
        <Field data-invalid={!!errors.name}>
          <FieldLabel htmlFor={`${id}-name`}>{t('Name')}</FieldLabel>
          <Input
            id={`${id}-name`}
            maxLength={128}
            aria-describedby={errors.name ? `${id}-name-error` : undefined}
            aria-invalid={!!errors.name}
            {...props.form.register('name')}
          />
          {errors.name?.message && (
            <FieldDescription
              id={`${id}-name-error`}
              role='alert'
              className='text-destructive'
            >
              {errors.name.message}
            </FieldDescription>
          )}
        </Field>
        <Field>
          <FieldLabel htmlFor={`${id}-mode`}>{t('Script mode')}</FieldLabel>
          <Select
            items={[
              { value: 'gateway', label: t('Gateway') },
              { value: 'redact', label: t('Redaction') },
            ]}
            value={mode}
            onValueChange={(value) =>
              props.form.setValue(
                'mode',
                value === 'redact' ? 'redact' : 'gateway',
                {
                  shouldDirty: true,
                }
              )
            }
          >
            <SelectTrigger id={`${id}-mode`} className='w-full'>
              <SelectValue />
            </SelectTrigger>
            <SelectContent alignItemWithTrigger={false}>
              <SelectItem value='gateway'>{t('Gateway')}</SelectItem>
              <SelectItem value='redact'>{t('Redaction')}</SelectItem>
            </SelectContent>
          </Select>
        </Field>
      </div>
      <Field>
        <FieldLabel htmlFor={`${id}-description`}>
          {t('Description')}
        </FieldLabel>
        <Input
          id={`${id}-description`}
          {...props.form.register('description')}
        />
      </Field>
      {/* Monaco owns the keyboard, so this editor is not part of the form's implicit submission. */}
      <HookScriptEditor
        id={`${id}-script`}
        refreshKey={props.editorModel.id}
        initialLine={props.editorModel.line}
        phase={mode === 'gateway' ? 'request' : 'redact'}
        value={script}
        onChange={(value) =>
          props.form.setValue('script', value, {
            shouldDirty: true,
            shouldValidate: true,
          })
        }
        typesLib={props.typesLib}
        typesLoading={props.typesLibLoading}
        onMount={(editor) => {
          props.editorRef.current = editor
        }}
        invalid={!!errors.script}
      />
      <div className='flex flex-wrap items-center justify-between gap-2 text-xs'>
        <span className='text-muted-foreground'>
          {t('{{used}} / {{limit}} bytes', {
            used: formatNumber(scriptBytes),
            limit: formatNumber(props.guardrails.max_script_bytes),
          })}
        </span>
        <label className='flex items-center gap-2'>
          <Switch
            checked={enabled}
            onCheckedChange={(enabled) =>
              props.form.setValue('enabled', enabled, { shouldDirty: true })
            }
          />
          {t('Enabled')}
        </label>
      </div>
      {errors.script?.message && (
        <p className='text-destructive text-xs' role='alert'>
          {errors.script.message}
        </p>
      )}
      {props.compileLine && (
        <p className='text-muted-foreground text-xs' role='status'>
          {t('Error at line {{line}}', { line: props.compileLine })}
        </p>
      )}
    </div>
  )
}

function HookPermissionRow(props: {
  label: string
  description: string
  enabled: boolean
}) {
  const { t } = useTranslation()
  const Icon = props.enabled ? Check : X
  return (
    <div className='flex items-center justify-between gap-3 text-sm'>
      <div className='flex min-w-0 flex-col gap-0.5'>
        <span>{props.label}</span>
        <span className='text-muted-foreground text-xs'>
          {props.description}
        </span>
      </div>
      <span
        className={
          props.enabled
            ? 'text-success flex items-center gap-1 text-xs'
            : 'text-muted-foreground flex items-center gap-1 text-xs'
        }
      >
        <Icon aria-hidden className='size-3.5' />
        {props.enabled ? t('Allowed') : t('Not allowed')}
      </span>
    </div>
  )
}
