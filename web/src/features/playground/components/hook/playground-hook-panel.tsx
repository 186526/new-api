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
import type { TFunction } from 'i18next'
import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { HookCodeEditor } from '@/components/hook-code-editor'
import { Button } from '@/components/ui/button'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import { Textarea } from '@/components/ui/textarea'
import { getServerErrorMessage } from '@/lib/server-error-message'

import {
  testPlaygroundHook,
  type PlaygroundHookMode,
  type PlaygroundHookTestResponse,
} from '../../lib/playground-hook'
import {
  defaultRedactSample,
  defaultResponseSample,
  playgroundHookSamples,
  type PlaygroundHookSample,
} from '../../lib/playground-hook-samples'
import { PlaygroundHookResultView } from './playground-hook-result'

type PlaygroundHookRunError = {
  message: string
  line?: number
}

export function PlaygroundHookPanel(props: {
  open: boolean
  onOpenChange: (open: boolean) => void
  requestBody: string
  model: string
  group: string
}) {
  const { t } = useTranslation()

  return (
    <Sheet open={props.open} onOpenChange={props.onOpenChange}>
      <SheetContent className='w-full sm:!max-w-[560px]'>
        <SheetHeader>
          <SheetTitle>{t('Temporary hook')}</SheetTitle>
          <SheetDescription>
            {t('Try a script on this request only')}
          </SheetDescription>
        </SheetHeader>
        {props.open && (
          <PlaygroundHookDraft
            requestBody={props.requestBody}
            responseBody={defaultResponseSample}
            redactText={defaultRedactSample}
            model={props.model}
            group={props.group}
          />
        )}
      </SheetContent>
    </Sheet>
  )
}

function PlaygroundHookDraft(props: {
  requestBody: string
  responseBody: string
  redactText: string
  model: string
  group: string
}) {
  const { t } = useTranslation()
  const [mode, setMode] = useState<PlaygroundHookMode>('request')
  const [script, setScript] = useState(playgroundHookSamples[0].script)
  const [bodies, setBodies] = useState({
    request: props.requestBody,
    response: props.responseBody,
    redact: props.redactText,
  })
  const [result, setResult] = useState<PlaygroundHookTestResponse | null>(null)
  const [error, setError] = useState<PlaygroundHookRunError | null>(null)
  const [running, setRunning] = useState(false)

  const draftVersion = useRef(0)
  const clearRun = () => {
    draftVersion.current++
    setResult(null)
    setError(null)
  }

  const body = bodies[mode]
  const activeText = mode === 'redact' ? bodies.redact : ''

  const run = async () => {
    setRunning(true)
    clearRun()
    const version = draftVersion.current
    try {
      const next = await testPlaygroundHook({
        mode,
        script,
        body,
        model: props.model,
        group: props.group,
      })
      if (draftVersion.current === version) setResult(next)
    } catch (cause) {
      if (draftVersion.current === version) {
        setError(readRunError(cause, t('The script did not run')))
      }
    } finally {
      setRunning(false)
    }
  }

  const insertSample = (sample: PlaygroundHookSample) => {
    clearRun()
    setMode(sample.mode)
    setScript(sample.script)
  }

  return (
    <div className='flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto px-4 pb-4'>
      <div className='flex flex-wrap items-center gap-2'>
        <Select
          value={mode}
          onValueChange={(value) => {
            setMode(value as PlaygroundHookMode)
            clearRun()
          }}
        >
          <SelectTrigger aria-label={t('Mode')} className='w-36'>
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value='request'>{t('Request')}</SelectItem>
            <SelectItem value='response'>{t('Response')}</SelectItem>
            <SelectItem value='redact'>{t('Redaction')}</SelectItem>
          </SelectContent>
        </Select>
        {playgroundHookSamples.map((sample) => (
          <Button
            key={sample.label}
            type='button'
            variant='outline'
            size='sm'
            onClick={() => insertSample(sample)}
          >
            {t(sample.label)}
          </Button>
        ))}
      </div>

      <HookCodeEditor
        value={script}

        hookScope='user'
        errorLine={error?.line}
        onChange={(value) => {
          clearRun()
          setScript(value)
        }}
        ariaLabel={t('Hook script')}
        minHeight='14rem'
        height='20rem'
      />

      <BodyField
        mode={mode}
        value={body}
        onChange={(value) => {
          clearRun()
          setBodies((current) => ({ ...current, [mode]: value }))
        }}
      />

      <div className='flex justify-end'>
        <Button type='button' onClick={() => void run()} disabled={running}>
          {running ? t('Running...') : t('Run')}
        </Button>
      </div>

      {error && (
        <p role='alert' className='text-destructive text-sm'>
          {error.message}
          {error.line != null &&
            ` (${t('Line {{line}}', { line: error.line })})`}
        </p>
      )}
      {result && (
        <PlaygroundHookResultView
          mode={mode}
          result={result.result}
          durationMs={result.duration_ms}
          redactText={activeText}
        />
      )}
    </div>
  )
}

function BodyField(props: {
  mode: PlaygroundHookMode
  value: string
  onChange: (value: string) => void
}) {
  const { t } = useTranslation()
  const label = modeLabel(props.mode, t)
  const description =
    props.mode === 'redact'
      ? t(
          'Positions count UTF-16 units: one Han character is 1, one emoji is 2.'
        )
      : undefined
  return (
    <div className='flex flex-col gap-1'>
      <label className='text-sm font-medium'>{label}</label>
      <Textarea
        value={props.value}
        onChange={(event) => props.onChange(event.target.value)}
        className='min-h-24 font-mono text-xs'
      />
      {description && (
        <p className='text-muted-foreground text-xs'>{description}</p>
      )}
    </div>
  )
}

function modeLabel(mode: PlaygroundHookMode, t: TFunction) {
  if (mode === 'redact') return t('Sample text')
  if (mode === 'response') return t('Response body')
  return t('Request body')
}

function readRunError(
  cause: unknown,
  fallback: string
): PlaygroundHookRunError {
  const line = readErrorLine(cause)
  return { message: getServerErrorMessage(cause, fallback), line }
}

function readErrorLine(cause: unknown): number | undefined {
  if (typeof cause !== 'object' || cause === null) return undefined
  const record = cause as {
    line?: unknown
    response?: { data?: { line?: unknown } }
  }
  const line = record.response?.data?.line ?? record.line
  return typeof line === 'number' ? line : undefined
}
