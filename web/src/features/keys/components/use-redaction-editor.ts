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
import { useQuery } from '@tanstack/react-query'
import { useId, useRef, useState, type ReactNode } from 'react'
import { useFormContext, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

import {
  DEFAULT_REDACTION_CONFIG,
  type ApiKeyFormValues,
} from '../lib/api-key-form'
import {
  attachRedactionError,
  redactionErrorMessage,
} from '../lib/redaction-feedback'
import {
  redactionRuleIDs,
  type ApiResponse,
  type RedactionConfig,
} from '../types'

export type PreviewSegment = { text: string; rule?: string }

type RedactionHookScripts = {
  scripts: string[]
  global: string[]
  user: Array<{ id: number; name: string; mode: string }>
}
const EMPTY_HOOK_SCRIPTS: RedactionHookScripts = {
  scripts: [],
  global: [],
  user: [],
}
export function useRedactionEditor(props: {
  open: boolean
  children?: ReactNode
}) {
  const { t } = useTranslation()
  const id = useId()
  const form = useFormContext<ApiKeyFormValues>()
  const enabled =
    useWatch({ control: form.control, name: 'redaction_enabled' }) ?? false
  const config =
    useWatch({ control: form.control, name: 'redaction_config' }) ??
    DEFAULT_REDACTION_CONFIG
  const [text, setText] = useState('')
  const [result, setResult] = useState('')
  const [hits, setHits] = useState<number | null>(null)
  const [counts, setCounts] = useState<Record<string, number>>({})
  const [segments, setSegments] = useState<PreviewSegment[]>([])
  const [expanded, setExpanded] = useState<boolean | undefined>(undefined)
  const ruleLabels = {
    email: t('Email addresses'),
    phone: t('Phone numbers'),
    cn_id: t('Chinese ID numbers'),
    credit_card: t('Payment card numbers'),
    private_ip: t('Private IPv4 addresses'),
    all_ip: t('All IPv4 addresses'),
    api_keys: t('API keys and access tokens'),
    cloud_tokens: t('Cloud credentials'),
    dsn_secret: t('Database connection passwords'),
    jwt_bearer: t('Bearer tokens and JWTs'),
    pem_private_key: t('PEM private keys'),
  }
  const [pending, setPending] = useState(false)
  const [advancedOpen, setAdvancedOpen] = useState(false)
  const piiRules = redactionRuleIDs.slice(0, 6)
  const secretRules = redactionRuleIDs.slice(6)
  const activeRuleCount =
    config.builtin_rules.length + config.custom_rules.length
  const guardrails = useQuery({
    queryKey: ['token-redaction-guardrails'],
    enabled: props.open,
    retry: false,
    queryFn: async () =>
      requireServerSuccess(
        (
          await api.get<
            ApiResponse<{
              available: boolean
              max_custom_rules_per_key: number
              allow_response_restore: boolean
            }>
          >('/api/token/redaction/guardrails')
        ).data
      ),
  }).data?.data
  const hookScriptCatalog = useQuery({
    queryKey: ['token-redaction-hook-scripts'],
    enabled: props.open,
    retry: false,
    queryFn: async () =>
      requireServerSuccess(
        (
          await api.get<
            ApiResponse<{
              scripts: string[]
              global: string[]
              user: Array<{ id: number; name: string; mode: string }>
            }>
          >('/api/token/redaction/hook-scripts')
        ).data
      ),
  }).data?.data
  const hookScripts = hookScriptCatalog ?? EMPTY_HOOK_SCRIPTS
  const previewGeneration = useRef(0)
  const errors = form.formState.errors.redaction_config
  const invalidatePreview = () => {
    previewGeneration.current++
    setResult('')
    setHits(null)
  }
  const update = (patch: Partial<RedactionConfig>) => {
    form.clearErrors('redaction_config')
    form.setValue(
      'redaction_config',
      { ...config, ...patch },
      { shouldDirty: true }
    )
    invalidatePreview()
  }

  async function preview() {
    if (pending) return
    invalidatePreview()
    const generation = previewGeneration.current
    form.clearErrors('redaction_config')
    setPending(true)
    const fallback = t('Could not preview request redaction')
    try {
      const { data } = await api.post<
        ApiResponse<{
          text: string
          counts: Record<string, number>
          segments?: PreviewSegment[]
        }>
      >('/api/token/redaction/preview', { config, text })
      if (generation !== previewGeneration.current) return
      if (data.success && data.data) {
        setResult(data.data.text)
        setSegments(data.data.segments ?? [])
        setCounts(data.data.counts)
        setHits(
          Object.values(data.data.counts).reduce((sum, count) => sum + count, 0)
        )
      } else {
        const message = redactionErrorMessage(t, data, fallback)
        attachRedactionError(form.setError, data, message)
        setResult(message)
      }
    } catch {
      if (generation === previewGeneration.current) setResult(fallback)
    } finally {
      setPending(false)
    }
  }

  const isOpen = !!errors || (expanded ?? enabled)
  return {
    isOpen,
    setExpanded,
    enabled,
    activeRuleCount,
    props,
    id,
    guardrails,
    form,
    update,
    errors,
    config,
    secretRules,
    piiRules,
    ruleLabels,
    advancedOpen,
    setAdvancedOpen,
    hookScripts,
    setText,
    invalidatePreview,
    text,
    pending,
    preview,
    hits,
    counts,
    segments,
    result,
  }
}
