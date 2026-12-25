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
import { useState } from 'react'
import type { Control, FieldValues, Path } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import type { Highlighter } from 'yace'
import { code } from 'yace/highlighters/code'

import { JsonCodeEditor } from '@/components/json-code-editor'
import { Button } from '@/components/ui/button'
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
import { api } from '@/lib/api'
import {
  getServerErrorMessage,
  requireServerSuccess,
} from '@/lib/server-error-message'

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

const HOOK_TYPES_URL = '/api/option/hookjs/types'

// Rules are keyed by their position, so a keystroke in one rule's name does
// not remount the input it was typed into and drop the character.
function scriptRuleKey(rule: HookScriptRule): string {
  return String(rule.index)
}

// A script that reads a member of the request it never gets throws, so the
// check hands it the smallest request every relay route accepts.
const syntheticBody = {
  model: 'gpt-4o-mini',
  stream: false,
  messages: [{ role: 'user', content: 'ping' }],
}

// The setting is one JSON document of script rules. The highlighter reads the
// escaped text the editor holds and colours the rule text, so the two editors
// share one component.
const scriptHighlighter: Highlighter = code([
  {
    type: 'fn',
    pattern:
      /\b(?:requestHook|responseHook|redactHook|hook|JSON|Object|Array|String|Number)\b/,
  },
  {
    type: 'prop',
    pattern:
      /\b(?:action|body|model|headers|status|message|note|matches|tags|observe|kind|info|terminal|items|scope|path|text|start|end|label|restorable)\b/,
  },
])

type CompileError = {
  field?: string
  line?: number
  message: string
}

type CompileResponse = {
  status?: string
  action?: string
  message?: string
  line?: number
  field?: string
}

type HookJSTestEnvelope = {
  success: boolean
  message?: string
  data?: CompileResponse
}

export type HookJSEditorProps<T extends FieldValues> = {
  control: Control<T>
  name: Path<T>
  label: string
  description: string
  value?: string
  placeholder?: string
}

// The check runs the sample of the entry function the script defines, so a
// redact-only or response-only rule is exercised by its own call.
function hookModeFor(script: string): 'request' | 'response' | 'redact' {
  if (/\brequestHook\b/.test(script)) {
    return 'request'
  }
  if (/\bresponseHook\b/.test(script)) {
    return 'response'
  }
  if (/\bredactHook\b/.test(script)) {
    return 'redact'
  }
  return 'request'
}

// One rule's names and its script. The names keep what React holds, so a
// keystroke reaches the form whole even though the panel around it rebuilds.
function HookRulePanel(props: {
  rule: HookScriptRule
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
  const ariaName = props.rule.key || String(props.rule.index + 1)
  return (
    <div className='space-y-2'>
      <div className='flex flex-wrap items-end gap-2'>
        <label className='flex min-w-40 flex-1 flex-col gap-1 text-xs'>
          <span className='text-muted-foreground'>{t('Group or model')}</span>
          <Input
            className='h-8 text-xs'
            value={props.rule.key}
            aria-label={t('Group or model')}
            onChange={(event) => props.onChange({ key: event.target.value })}
          />
        </label>
        <label className='flex min-w-40 flex-1 flex-col gap-1 text-xs'>
          <span className='text-muted-foreground'>{t('Path')}</span>
          <Input
            className='h-8 text-xs'
            value={props.rule.path}
            aria-label={t('Path')}
            onChange={(event) => props.onChange({ path: event.target.value })}
          />
        </label>
        <div className='flex flex-col gap-1 text-xs'>
          <span className='text-muted-foreground'>{t('Match')}</span>
          <Select
            items={hookScriptModes.map((mode) => ({
              value: mode.value,
              label: t(mode.label),
            }))}
            value={props.rule.mode === 'model' ? 'model' : 'exact'}
            onValueChange={(value) => {
              if (value === 'exact' || value === 'model') {
                props.onChange({ mode: value })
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
        <Button
          type='button'
          variant='ghost'
          size='sm'
          aria-label={t('Delete rule')}
          onClick={props.onDelete}
        >
          <Trash2 className='size-4' />
        </Button>
      </div>
      <HookScriptEditor
        label={ariaName}
        placeholder={t('Write a script or insert a template')}
        value={props.rule.script}
        onChange={props.onScriptChange}
        onBlur={props.onBlur}
        ariaLabel={ariaName}
      />
    </div>
  )
}

export function HookJSEditor<T extends FieldValues>(
  props: HookJSEditorProps<T>
) {
  const { t } = useTranslation()
  const [compileError, setCompileError] = useState<CompileError | null>(null)
  const [compiling, setCompiling] = useState(false)

  const compile = async (draft: string) => {
    let document: unknown
    try {
      document = JSON.parse(draft.trim())
    } catch {
      setCompileError({ message: t('The Hook setting is not valid JSON.') })
      return
    }
    const setting = parseHookSetting(draft)
    const rules = readHookScriptFields(draft).filter(
      (rule) => rule.script.trim() !== ''
    )
    if (!setting.valid || rules.length === 0) {
      setCompileError({
        message: t('Add a script before you check it.'),
      })
      return
    }
    setCompiling(true)
    try {
      for (const rule of rules) {
        const response = await api.post<HookJSTestEnvelope>(
          '/api/option/hookjs/test',
          {
            hookjs: document,
            key: rule.key,
            model: rule.mode === 'model' ? rule.key : '',
            path: rule.path,
            mode: hookModeFor(rule.script),
            body: syntheticBody,
          }
        )
        const result = requireServerSuccess(response.data).data
        if (result?.status === 'invalid' || result?.status === 'error') {
          setCompileError({
            field: result.field || rule.key || String(rule.index + 1),
            line: result.line,
            message: result.message ?? t('Compilation failed'),
          })
          return
        }
        if (result?.status === 'skipped') {
          setCompileError({
            field: rule.key || String(rule.index + 1),
            message: t('No script matches this rule.'),
          })
          return
        }
      }
      setCompileError(null)
      toast.success(t('The Hook scripts compile'))
    } catch (cause) {
      setCompileError({
        message: getServerErrorMessage(cause, t('Compilation failed')),
      })
    } finally {
      setCompiling(false)
    }
  }

  return (
    <FormField
      control={props.control}
      name={props.name}
      render={({ field, fieldState }) => {
        const draft =
          typeof field.value === 'string' ? field.value : (props.value ?? '')
        const parsed = parseHookSetting(draft)
        const scriptRules = readHookScriptFields(draft)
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
                    setCompileError(null)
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
                  onClick={() => void compile(draft)}
                >
                  {compiling ? (
                    <Loader2 className='size-4 animate-spin' />
                  ) : null}
                  {t('Check scripts')}
                </Button>
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  render={
                    <a
                      href={HOOK_TYPES_URL}
                      download='types.d.ts'
                      target='_blank'
                      rel='noreferrer'
                    />
                  }
                >
                  <Download className='size-4' />
                  {t('Download type declaration')}
                </Button>
              </div>
            </div>
            <FormControl>
              <JsonCodeEditor
                name={field.name}
                value={draft}
                onChange={field.onChange}
                onBlur={field.onBlur}
                ariaLabel={props.label}
                placeholder={props.placeholder}
                highlighter={scriptHighlighter}
                allowMultiple
                className='min-h-56'
              />
            </FormControl>
            {scriptRules.length > 0 ? (
              <div className='space-y-3'>
                {scriptRules.map((rule) => (
                  <HookRulePanel
                    key={scriptRuleKey(rule)}
                    rule={rule}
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
              {t(
                'Download types.d.ts next to your scripts for completion of requestHook, responseHook, redactHook, hook and __hookInput in TypeScript. A save compiles with the same QuickJS build a request runs.'
              )}
            </p>
            <FormMessage />
            {localError ? (
              <p role='alert' className='text-destructive text-xs'>
                {localError}
              </p>
            ) : null}
            {compileError ? (
              <p role='alert' className='text-destructive text-xs'>
                {compileError.field ? `${compileError.field}: ` : ''}
                {compileError.line ? `${compileError.line}: ` : ''}
                {compileError.message}
              </p>
            ) : null}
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
