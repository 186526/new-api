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
import { toast } from 'sonner'

import { api } from '@/lib/api'
import {
  getServerErrorMessage,
  requireServerSuccess,
} from '@/lib/server-error-message'

import {
  parseHookSetting,
  readHookScriptFields,
  type HookScriptRule,
} from './hookjs-setting'
import { isLifecycle, lifecycleExamples } from './lifecycle-examples'

const HOOK_TYPES_SCRIPTS = {
  request: 'requestHook',
  response: 'responseHook',
  redact: 'redactHook',
  upstream: 'upstreamRequestHook',
  upstream_error: 'upstreamErrorHook',
} as const

// A script that reads a member of the request it never gets throws, so the
// check hands it the smallest request every relay route accepts.
const syntheticBody = {
  model: 'gpt-4o-mini',
  stream: false,
  messages: [{ role: 'user', content: 'ping' }],
}

export type ScriptCheck =
  | { status: 'checking' }
  | { status: 'passed' }
  | { status: 'failed'; line?: number; message: string }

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

// The check runs the sample of the entry function the script defines. The
// current test endpoint supports the request, response and redact samples.
function hookModeFor(
  script: string
):
  | 'request'
  | 'response'
  | 'observe'
  | 'redact'
  | 'upstream'
  | 'upstream_error' {
  if (/\brequest\.on\s*\(/.test(script)) return 'request'
  if (/\bredaction\.on\s*\(/.test(script)) return 'redact'
  if (/\bresponse\.on\s*\(/.test(script)) return 'response'
  if (/\bstream\.on\s*\(/.test(script)) return 'observe'
  const mode = (
    Object.entries(HOOK_TYPES_SCRIPTS) as Array<
      [keyof typeof HOOK_TYPES_SCRIPTS, string]
    >
  ).find(([, entry]) => new RegExp(`\\b${entry}\\b`).test(script))?.[0]
  if (mode === 'response' || mode === 'redact') {
    return mode
  }
  return 'request'
}

const checkLimit = 4

async function checkRule(
  rule: HookScriptRule,
  signal: AbortSignal
): Promise<CompileResponse | undefined> {
  const { key, mode, path, script } = rule
  const response = await api.post<HookJSTestEnvelope>(
    '/api/option/hookjs/test',
    {
      hookjs: { fields: [{ key, mode, path, script }], size: 1 },
      key,
      model: mode === 'model' ? key : '',
      path,
      mode: isLifecycle(mode) ? mode : hookModeFor(script),
      body: isLifecycle(mode) ? lifecycleExamples[mode].input : syntheticBody,
    },
    { signal, timeout: 15000 }
  )
  return requireServerSuccess(response.data).data
}

export function useScriptChecks(draft: string) {
  const { t } = useTranslation()
  const active = useRef<AbortController | null>(null)
  const [checks, setChecks] = useState<Record<number, ScriptCheck>>({})
  const [error, setError] = useState('')
  const [compiling, setCompiling] = useState(false)

  useEffect(() => {
    setChecks({})
    setError('')
    setCompiling(false)
    return () => active.current?.abort()
  }, [draft])

  function resultOf(
    result: PromiseSettledResult<CompileResponse | undefined>
  ): ScriptCheck {
    const failure = t('Compilation failed')
    if (result.status === 'rejected') {
      return {
        status: 'failed',
        message: getServerErrorMessage(result.reason, failure),
      }
    }
    const value = result.value
    if (value?.status === 'ok') return { status: 'passed' }
    return {
      status: 'failed',
      line: value?.line,
      message:
        value?.status === 'skipped'
          ? t('No script matches this rule.')
          : value?.message || failure,
    }
  }

  async function compile() {
    const setting = parseHookSetting(draft)
    const rules = readHookScriptFields(draft)
    if (!setting.valid || !rules.length) {
      setError(
        setting.valid
          ? t('Add a script before you check it.')
          : t('The Hook setting is not valid JSON.')
      )
      return
    }
    active.current?.abort()
    const controller = new AbortController()
    active.current = controller
    setError('')
    setCompiling(true)
    const states: Record<number, ScriptCheck> = {}
    const scripts = rules.filter((rule) => rule.script.trim())
    for (const rule of rules) {
      states[rule.index] = rule.script.trim()
        ? { status: 'checking' }
        : { status: 'failed', message: t('Add a script before you check it.') }
    }
    setChecks({ ...states })
    for (let offset = 0; offset < scripts.length; offset += checkLimit) {
      const chunk = scripts.slice(offset, offset + checkLimit)
      const results = await Promise.allSettled(
        chunk.map((rule) => checkRule(rule, controller.signal))
      )
      if (controller.signal.aborted) return
      results.forEach((result, index) => {
        states[chunk[index].index] = resultOf(result)
      })
      setChecks({ ...states })
    }
    setCompiling(false)
    if (Object.values(states).every((state) => state.status === 'passed')) {
      toast.success(t('The Hook scripts compile'))
    }
  }
  return { checks, error, compiling, compile }
}
