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
import { ChevronDown } from 'lucide-react'
import { useEffect, useId, useRef, useState } from 'react'
import type { UseFormReturn } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { Field, FieldLabel } from '@/components/ui/field'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Textarea } from '@/components/ui/textarea'
import { translateServerText } from '@/lib/server-error-message'

import { testUserHook } from '../api'
import {
  buildHookTestRequest,
  formatHookTestResult,
  SAMPLE_HOOK_BODY,
  SAMPLE_TEXT,
  testBodyError,
} from '../lib'
import { testDuration, testFailure, testResponseLine } from '../lib/actions'
import type { UserHookFormValues, UserHookTestMode } from '../types'

const SAMPLE_RESPONSE = JSON.stringify(
  {
    id: 'chatcmpl-sample',
    object: 'chat.completion',
    model: 'gpt-4o-mini',
    choices: [
      {
        index: 0,
        message: { role: 'assistant', content: 'pong' },
        finish_reason: 'stop',
      },
    ],
  },
  null,
  2
)

export function UserHooksTestPanel(props: {
  form: UseFormReturn<UserHookFormValues>
  onErrorLine: (line: number | undefined) => void
  onReset: () => void
  dirty: boolean
  timeoutMs: number
}) {
  const { t } = useTranslation()
  const id = useId()
  const [open, setOpen] = useState(false)
  const [mode, setMode] = useState<UserHookTestMode>('request')
  const sample = mode === 'response' ? SAMPLE_RESPONSE : SAMPLE_TEXT
  const [body, setBody] = useState(SAMPLE_HOOK_BODY)
  const [pending, setPending] = useState(false)
  const [result, setResult] = useState<string>()
  const [duration, setDuration] = useState<number>()
  const [error, setError] = useState<string>()
  const [errorLine, setErrorLine] = useState<number>()
  const [bodyError, setBodyError] = useState<string>()
  const mounted = useRef(false)
  const requestController = useRef<AbortController | null>(null)
  const modes: UserHookTestMode[] = ['request', 'response', 'redact']

  useEffect(() => {
    mounted.current = true
    return () => {
      mounted.current = false
      requestController.current?.abort()
    }
  }, [])

  function clearTest() {
    setError(undefined)
    setErrorLine(undefined)
    setBodyError(undefined)
    props.onErrorLine(undefined)
    setResult(undefined)
  }

  async function runTest() {
    clearTest()
    const script = props.form.getValues('script')
    if (!script.trim()) {
      setError(t('Required'))
      return
    }
    const invalid = testBodyError(body, mode, t)
    if (invalid) {
      setBodyError(invalid)
      return
    }
    setPending(true)
    const controller = new AbortController()
    requestController.current = controller
    const timeout = window.setTimeout(() => controller.abort(), props.timeoutMs)
    try {
      const request = buildHookTestRequest(script, mode, body)
      const response = await testUserHook(request, {
        signal: controller.signal,
      })
      window.clearTimeout(timeout)
      if (!response.success || !response.data) {
        if (!mounted.current) return
        setError(
          translateServerText(t, response.message ?? '') || t('Test failed')
        )
        setErrorLine(undefined)
        props.onErrorLine(undefined)
        return
      }
      if (!mounted.current) return
      setResult(formatHookTestResult(response.data))
      setDuration(testDuration(response.data))
      const line = testResponseLine(response.data)
      setErrorLine(line)
      props.onErrorLine(line)
      if (line) {
        setError(response.data.message ?? t('Script failed'))
        return
      }
      if (response.data.status !== 'ok') {
        setError(response.data.message ?? t('Script failed'))
      }
    } catch (caught) {
      window.clearTimeout(timeout)
      if (!mounted.current) return
      if (caught instanceof SyntaxError) {
        setBodyError(t('Enter valid JSON'))
        return
      }
      if (controller.signal.aborted) {
        setError(t('Test failed'))
        return
      }
      const failure = testFailure(caught, t('Test failed'))
      setError(failure.message)
      setErrorLine(failure.line)
      props.onErrorLine(failure.line)
    } finally {
      if (requestController.current === controller) {
        requestController.current = null
      }
      if (mounted.current) setPending(false)
    }
  }

  return (
    <Collapsible open={open} onOpenChange={setOpen}>
      <div className='mt-5 rounded-lg border'>
        <CollapsibleTrigger
          render={
            <button
              type='button'
              className='flex w-full items-center justify-between p-3 text-left'
            />
          }
        >
          <span className='text-sm font-medium'>{t('Test script')}</span>
          <ChevronDown
            aria-hidden
            className={`size-4 transition-transform ${open ? 'rotate-180' : ''}`}
          />
        </CollapsibleTrigger>
        <CollapsibleContent>
          <div className='flex flex-col gap-3 border-t p-3'>
            {props.dirty && (
              <div className='bg-muted/40 flex flex-wrap items-center justify-between gap-2 rounded-md p-2 text-xs'>
                <span>{t('Unsaved changes')}</span>
                <div className='flex gap-2'>
                  <Button
                    type='button'
                    size='sm'
                    variant='outline'
                    onClick={props.onReset}
                  >
                    {t('Discard')}
                  </Button>
                </div>
              </div>
            )}
            <div className='grid gap-3 sm:grid-cols-[160px_minmax(0,1fr)]'>
              <Field>
                <FieldLabel htmlFor={`${id}-mode`}>{t('Test mode')}</FieldLabel>
                <Select
                  items={modes.map((value) => ({
                    value,
                    label: t(modeLabel(value)),
                  }))}
                  value={mode}
                  disabled={pending}
                  onValueChange={(value) => {
                    if (value) {
                      setMode(value as UserHookTestMode)
                      clearTest()
                    }
                  }}
                >
                  <SelectTrigger id={`${id}-mode`} className='w-full'>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent alignItemWithTrigger={false}>
                    {modes.map((value) => (
                      <SelectItem key={value} value={value}>
                        {t(modeLabel(value))}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </Field>
              <Field>
                <FieldLabel htmlFor={`${id}-body`}>
                  {t(bodyLabel(mode))}
                </FieldLabel>
                <Textarea
                  id={`${id}-body`}
                  value={mode === 'request' ? body : sample}
                  readOnly={mode !== 'request'}
                  className='min-h-36 font-mono text-xs'
                  aria-invalid={!!bodyError}
                  aria-describedby={
                    mode !== 'request' ? `${id}-sample` : undefined
                  }
                  onChange={(event) => {
                    setBody(event.target.value)
                    if (bodyError) setBodyError(undefined)
                  }}
                />
                {mode !== 'request' && (
                  <p
                    id={`${id}-sample`}
                    className='text-muted-foreground text-xs'
                  >
                    {t('Uses the built-in sample.')}
                  </p>
                )}
                {bodyError && (
                  <p role='alert' className='text-destructive text-xs'>
                    {bodyError}
                  </p>
                )}
              </Field>
            </div>
            <Button
              type='button'
              variant='outline'
              size='sm'
              className='self-start'
              disabled={pending}
              onClick={() => void runTest()}
            >
              {pending ? t('Running...') : t('Run test')}
            </Button>
            {error && (
              <p role='alert' className='text-destructive text-xs'>
                {error}
              </p>
            )}
            {errorLine && (
              <Button
                type='button'
                variant='link'
                size='xs'
                className='self-start px-0'
                onClick={() => props.onErrorLine(errorLine)}
              >
                {t('Error at line {{line}}', { line: errorLine })}
              </Button>
            )}
            {result && (
              <div className='flex flex-col gap-1'>
                <p className='text-muted-foreground text-xs'>
                  {t('Completed in {{ms}} ms', { ms: duration ?? 0 })}
                </p>
                <pre className='bg-muted/30 max-h-72 overflow-auto rounded-md border p-2 text-xs whitespace-pre-wrap'>
                  {result}
                </pre>
              </div>
            )}
          </div>
        </CollapsibleContent>
      </div>
    </Collapsible>
  )
}

function modeLabel(mode: UserHookTestMode): string {
  if (mode === 'request') return 'Request'
  if (mode === 'response') return 'Response'
  if (mode === 'observe') return 'Observe'
  return 'Redact'
}

function bodyLabel(mode: UserHookTestMode): string {
  if (mode === 'request') return 'Request JSON'
  if (mode === 'response') return 'Response JSON'
  if (mode === 'observe') return 'Observation'
  return 'Sample text'
}
