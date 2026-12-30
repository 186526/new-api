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
import { Download, Loader2, Plus, Trash2 } from 'lucide-react'
import {
  useFormState,
  useWatch,
  type Control,
  type FieldValues,
  type Path,
} from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { JsonCodeEditor } from '@/components/json-code-editor'
import { Button, buttonVariants } from '@/components/ui/button'
import {
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'

import { LifecycleEditor } from './components/lifecycle-editor'
import { RuntimeLimits } from './components/runtime-limits'
import { HookScriptEditor } from './hookjs-script-editor'
import {
  appendHookScriptField,
  hookScriptModes,
  parseHookSetting,
  readHookScriptFields,
  removeHookScriptField,
  replaceHookScriptFields,
  updateHookScriptName,
  type HookScriptRule,
} from './hookjs-setting'
import { isLifecycle } from './lifecycle-examples'
import { type ScriptCheck, useScriptChecks } from './use-script-checks'

export type HookJSEditorProps<T extends FieldValues> = {
  control: Control<T>
  name: Path<T>
  label: string
  description: string
  value?: string
  placeholder?: string
}

function getTypesDescription(t: (key: string) => string): string {
  return t('hooksGuide.types')
}

function HookRuleScriptEditor(props: {
  rule: HookScriptRule
  errorLine?: number
  onScriptChange: (script: string) => void
  onBlur?: () => void
}) {
  const { t } = useTranslation()
  return (
    <HookScriptEditor
      label={props.rule.key || String(props.rule.index + 1)}
      placeholder={t('Write a script or insert a template')}
      value={props.rule.script}
      onChange={props.onScriptChange}
      ariaLabel={props.rule.key || String(props.rule.index + 1)}
      errorLine={props.errorLine}
    />
  )
}

function HookModeSelector(props: {
  mode: string
  onChange: (mode: 'exact' | 'model') => void
}) {
  const { t } = useTranslation()
  return (
    <div className='flex flex-col gap-1 text-xs'>
      <span className='text-muted-foreground'>{t('Match')}</span>
      <Select
        items={hookScriptModes.map((mode) => ({
          value: mode.value,
          label: t(mode.label),
        }))}
        value={props.mode === 'model' ? 'model' : 'exact'}
        onValueChange={(value) => {
          if (value === 'exact' || value === 'model') {
            props.onChange(value)
          }
        }}
      >
        <SelectTrigger aria-label={t('Match')} size='sm' className='w-32'>
          <SelectValue />
        </SelectTrigger>
        <SelectContent alignItemWithTrigger={false}>
          {hookScriptModes.map((mode) => (
            <SelectItem key={mode.value} value={mode.value}>
              {t(mode.label)}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
    </div>
  )
}

function GroupOrModelPicker(props: {
  value: string
  onChange: (value: string) => void
}) {
  const { t } = useTranslation()
  return (
    <label className='flex min-w-40 flex-1 flex-col gap-1 text-xs'>
      <span className='text-muted-foreground'>{t('Group or model')}</span>
      <Input
        className='h-8 text-xs'
        value={props.value}
        aria-label={t('Group or model')}
        onChange={(event) => props.onChange(event.target.value)}
      />
    </label>
  )
}

function PathPicker(props: {
  value: string
  onChange: (value: string) => void
}) {
  const { t } = useTranslation()
  return (
    <label className='flex min-w-40 flex-1 flex-col gap-1 text-xs'>
      <span className='text-muted-foreground'>{t('Path')}</span>
      <Input
        className='h-8 text-xs'
        value={props.value}
        aria-label={t('Path')}
        onChange={(event) => props.onChange(event.target.value)}
      />
    </label>
  )
}

function DeleteRuleButton(props: { onDelete: () => void }) {
  const { t } = useTranslation()
  return (
    <Button
      type='button'
      variant='ghost'
      size='sm'
      aria-label={t('Delete rule')}
      onClick={props.onDelete}
    >
      <Trash2 className='size-4' />
    </Button>
  )
}

// One rule's names and its script. The names keep what React holds, so a
// keystroke reaches the form whole even though the panel around it rebuilds.
function HookRulePanel(props: {
  rule: HookScriptRule
  check?: ScriptCheck
  unsaved: boolean
  onChange: (patch: {
    key?: string
    path?: string
    mode?: 'exact' | 'model'
  }) => void
  onScriptChange: (script: string) => void
  onDelete: () => void
  onBlur?: () => void
}) {
  const { t } = useTranslation()
  const check = props.check
  return (
    <div className='space-y-2'>
      <div
        aria-live='polite'
        className='text-muted-foreground flex flex-wrap gap-2 text-xs'
      >
        {props.unsaved && <span>{t('Unsaved changes')}</span>}
        {check?.status === 'checking' && <span>{t('Checking…')}</span>}
        {check?.status === 'passed' && <span>{t('Passed')}</span>}
        {check?.status === 'failed' && (
          <span role='alert' className='text-destructive'>
            {check.line && `${check.line}: `}
            {check.message}
          </span>
        )}
      </div>
      <div className='flex flex-wrap items-end gap-2'>
        <GroupOrModelPicker
          value={props.rule.key}
          onChange={(key) => props.onChange({ key })}
        />
        <PathPicker
          value={props.rule.path}
          onChange={(path) => props.onChange({ path })}
        />
        <HookModeSelector
          mode={props.rule.mode}
          onChange={(mode) => props.onChange({ mode })}
        />
        <DeleteRuleButton onDelete={props.onDelete} />
      </div>
      <HookRuleScriptEditor
        rule={props.rule}
        onScriptChange={props.onScriptChange}
        onBlur={props.onBlur}
        errorLine={check?.status === 'failed' ? check.line : undefined}
      />
    </div>
  )
}

export function HookJSEditor<T extends FieldValues>(
  props: HookJSEditorProps<T>
) {
  const { t } = useTranslation()
  const raw = useWatch({ control: props.control, name: props.name })
  const draft = typeof raw === 'string' ? raw : (props.value ?? '')
  const { defaultValues } = useFormState({ control: props.control })
  const saved = defaultValues?.[props.name]
  const savedRules = readHookScriptFields(
    typeof saved === 'string' ? saved : ''
  )
  const { checks, error, compiling, compile } = useScriptChecks(draft)

  return (
    <FormField
      control={props.control}
      name={props.name}
      render={({ field, fieldState }) => {
        const parsed = parseHookSetting(draft)
        const rules = readHookScriptFields(draft)
        const scriptRules = rules.filter((rule) => !isLifecycle(rule.mode))
        const updateScript = (index: number, script: string) => {
          field.onChange(replaceHookScriptFields(draft, [{ index, script }]))
        }
        const updateNames = (
          index: number,
          patch: { key?: string; path?: string; mode?: string }
        ) => {
          field.onChange(updateHookScriptName(draft, index, patch))
        }
        const localError = parsed.scriptErrors[0]?.replace(
          /^Field (\d+)/,
          (_, field: string) => t('Field {{field}}', { field })
        )
        return (
          <FormItem data-settings-form-span='full'>
            <div className='flex flex-wrap items-center justify-between gap-2'>
              <FormLabel>{props.label}</FormLabel>
              <div className='flex items-center gap-2'>
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  disabled={!parsed.valid}
                  onClick={() => {
                    const next = appendHookScriptField(draft, {
                      key: '',
                      path: '',
                      mode: 'exact',
                      script: '',
                    })
                    field.onChange(next)
                  }}
                >
                  <Plus className='size-4' />
                  {t('Add rule')}
                </Button>
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  disabled={compiling}
                  onClick={() => void compile()}
                >
                  {compiling ? (
                    <Loader2 className='size-4 animate-spin' />
                  ) : null}
                  {t('Check scripts')}
                </Button>
                <a
                  href='/hookjs/types.global.d.ts'
                  download='types.global.d.ts'
                  className={buttonVariants({ variant: 'outline', size: 'sm' })}
                >
                  <Download className='size-4' />
                  {t('Download type declaration')}
                </a>
                <a
                  href='/hookjs/types.user.d.ts'
                  download='types.user.d.ts'
                  className={buttonVariants({ variant: 'outline', size: 'sm' })}
                >
                  <Download className='size-4' />
                  {t('Download user types')}
                </a>
              </div>
            </div>
            {parsed.valid && (
              <>
                <RuntimeLimits raw={draft} onChange={field.onChange} />
                <LifecycleEditor raw={draft} onChange={field.onChange} />
                {rules.map((rule) => {
                  const check = checks[rule.index]
                  if (!isLifecycle(rule.mode) || check?.status !== 'failed') {
                    return null
                  }
                  return (
                    <p
                      key={rule.index}
                      role='alert'
                      className='text-destructive text-sm'
                    >
                      {rule.mode} · {rule.key} {check.line && `(${check.line})`}{' '}
                      {check.message}
                    </p>
                  )
                })}
              </>
            )}
            <FormControl>
              <JsonCodeEditor
                name={field.name}
                value={draft}
                onChange={field.onChange}
                onBlur={field.onBlur}
                ariaLabel={props.label}
                placeholder={props.placeholder}
                allowMultiple
                className='min-h-56'
              />
            </FormControl>
            {rules.length > 0 ? (
              <div className='space-y-3'>
                {scriptRules.map((rule) => (
                  <HookRulePanel
                    key={rule.index}
                    rule={rule}
                    check={checks[rule.index]}
                    unsaved={
                      JSON.stringify(rule) !==
                      JSON.stringify(savedRules[rule.index])
                    }
                    onChange={(patch) => updateNames(rule.index, patch)}
                    onScriptChange={(script) =>
                      updateScript(rule.index, script)
                    }
                    onDelete={() =>
                      field.onChange(removeHookScriptField(draft, rule.index))
                    }
                    onBlur={field.onBlur}
                  />
                ))}
              </div>
            ) : (
              <p className='text-muted-foreground text-xs'>
                {t('Add a rule, then write or insert a script.')}
              </p>
            )}
            <FormDescription>{props.description}</FormDescription>
            <p className='text-muted-foreground text-xs'>
              {getTypesDescription(t)}
            </p>
            <FormMessage />
            {localError ? (
              <p role='alert' className='text-destructive text-xs'>
                {localError}
              </p>
            ) : null}
            {error && (
              <p role='alert' className='text-destructive text-xs'>
                {error}
              </p>
            )}
            {fieldState.error?.message ? (
              <p role='alert' className='text-destructive text-xs'>
                {fieldState.error.message}
              </p>
            ) : null}
          </FormItem>
        )
      }}
    />
  )
}
