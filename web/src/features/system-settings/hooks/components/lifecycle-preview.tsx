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
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { JsonCodeEditor } from '@/components/json-code-editor'
import { Button } from '@/components/ui/button'
import { api } from '@/lib/api'
import {
  getServerErrorMessage,
  requireServerSuccess,
} from '@/lib/server-error-message'

import { lifecycleExamples, type Lifecycle } from '../lifecycle-examples'

type PreviewResponse = {
  success: boolean
  message?: string
  data?: { status: string; body?: unknown; message?: string; line?: number }
}

export function LifecyclePreview(props: {
  name: Lifecycle
  scriptKey: string
  raw: string
}) {
  const { t } = useTranslation()
  const [input, setInput] = useState(() =>
    JSON.stringify(lifecycleExamples[props.name].input, null, 2)
  )
  const [result, setResult] = useState<PreviewResponse['data']>()
  const [running, setRunning] = useState(false)
  const active = useRef<AbortController | null>(null)
  useEffect(() => {
    setResult(undefined)
    setRunning(false)
    return () => active.current?.abort()
  }, [props.raw, input])

  async function run(): Promise<void> {
    const controller = new AbortController()
    active.current = controller
    setRunning(true)
    setResult(undefined)
    try {
      const response = await api.post<PreviewResponse>(
        '/api/option/hookjs/test',
        {
          hookjs: JSON.parse(props.raw),
          key: props.scriptKey,
          mode: props.name,
          body: JSON.parse(input),
        },
        { signal: controller.signal, timeout: 15000 }
      )
      const value = requireServerSuccess(response.data).data
      if (!controller.signal.aborted) setResult(value ?? { status: 'error' })
    } catch (error) {
      if (!controller.signal.aborted) {
        setResult({
          status: 'error',
          message:
            error instanceof SyntaxError
              ? t('Invalid JSON')
              : getServerErrorMessage(error, t('Compilation failed')),
        })
      }
    } finally {
      if (!controller.signal.aborted) setRunning(false)
    }
  }

  return (
    <div className='space-y-2'>
      <div className='flex items-center justify-between gap-2'>
        <span className='text-sm font-medium'>{t('Input')}</span>
        <Button
          type='button'
          size='sm'
          variant='outline'
          disabled={running || !props.scriptKey.trim()}
          onClick={() => void run()}
        >
          {running ? t('Checking…') : t('Run test')}
        </Button>
      </div>
      <JsonCodeEditor
        value={input}
        onChange={setInput}
        ariaLabel={t('Input')}
        heightClassName='h-44'
      />
      {result?.status === 'ok' && (
        <pre
          role='status'
          className='bg-muted max-h-80 overflow-auto rounded-lg p-3 text-xs'
        >
          {JSON.stringify(result.body, null, 2)}
        </pre>
      )}
      {result && result.status !== 'ok' && (
        <p role='alert' className='text-destructive text-sm'>
          {result.line && `${result.line}: `}
          {result.message || t('Compilation failed')}
        </p>
      )}
    </div>
  )
}
