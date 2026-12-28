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
import { z } from 'zod'

import type { UpdateOptionRequest } from '../types'
import type { SafeguardClassifierDefaults } from './safeguard-classifier-defaults'

export const SYSTEM_ONE_ENDPOINT = 'systemone'

const OPTION_KEYS = {
  enabled: 'safeguard_setting.enabled',
  backend: 'safeguard_setting.backend',
  fallbackToLlm: 'safeguard_setting.fallback_to_llm',
  sysoneModel: 'safeguard_setting.sysone_model',
  sysoneGroup: 'safeguard_setting.sysone_group',
  llmModel: 'safeguard_setting.llm_model',
  llmGroup: 'safeguard_setting.llm_group',
  model: 'safeguard_setting.model',
  group: 'safeguard_setting.group',
  timeoutSeconds: 'safeguard_setting.timeout_seconds',
  autoTimeoutSeconds: 'safeguard_setting.auto_timeout_seconds',
  autoRatePerMin: 'safeguard_setting.auto_rate_per_min',
  maxTokens: 'safeguard_setting.max_tokens',
  prompt: 'safeguard_setting.prompt',
  transcriptChars: 'safeguard_setting.transcript_chars',
  entryChars: 'safeguard_setting.entry_chars',
  toolResultChars: 'safeguard_setting.tool_result_chars',
  flaggedAction: 'safeguard_setting.flagged_action',
} as const

type OptionKey = (typeof OPTION_KEYS)[keyof typeof OPTION_KEYS]

export type Backend = 'systemone' | 'llm'
type FlaggedAction = 'annotate' | 'block'

export type SafeguardFormValues = {
  enabled: boolean
  backend: Backend
  fallbackToLlm: boolean
  sysoneModel: string
  sysoneGroup: string
  llmModel: string
  llmGroup: string
  /** The pre-split pair, kept so an upgrade needs no migration. */
  model: string
  group: string
  timeoutSeconds: number
  autoTimeoutSeconds: number
  autoRatePerMin: number
  maxTokens: number
  prompt: string
  transcriptChars: number
  entryChars: number
  toolResultChars: number
  flaggedAction: FlaggedAction
}

export type NumberFieldName = Extract<
  keyof SafeguardFormValues,
  | 'timeoutSeconds'
  | 'autoTimeoutSeconds'
  | 'autoRatePerMin'
  | 'maxTokens'
  | 'transcriptChars'
  | 'entryChars'
  | 'toolResultChars'
>

const FIELD_BY_OPTION: Record<OptionKey, keyof SafeguardFormValues> = {
  'safeguard_setting.enabled': 'enabled',
  'safeguard_setting.backend': 'backend',
  'safeguard_setting.fallback_to_llm': 'fallbackToLlm',
  'safeguard_setting.sysone_model': 'sysoneModel',
  'safeguard_setting.sysone_group': 'sysoneGroup',
  'safeguard_setting.llm_model': 'llmModel',
  'safeguard_setting.llm_group': 'llmGroup',
  'safeguard_setting.model': 'model',
  'safeguard_setting.group': 'group',
  'safeguard_setting.timeout_seconds': 'timeoutSeconds',
  'safeguard_setting.auto_timeout_seconds': 'autoTimeoutSeconds',
  'safeguard_setting.auto_rate_per_min': 'autoRatePerMin',
  'safeguard_setting.max_tokens': 'maxTokens',
  'safeguard_setting.prompt': 'prompt',
  'safeguard_setting.transcript_chars': 'transcriptChars',
  'safeguard_setting.entry_chars': 'entryChars',
  'safeguard_setting.tool_result_chars': 'toolResultChars',
  'safeguard_setting.flagged_action': 'flaggedAction',
}

export function createSchema(t: TFunction) {
  const rangeMessage = (min: number, max: number) =>
    t('Enter a value between {{min}} and {{max}}.', { min, max })
  return z
    .object({
      enabled: z.boolean(),
      backend: z.enum(['systemone', 'llm']),
      fallbackToLlm: z.boolean(),
      sysoneModel: z.string(),
      sysoneGroup: z.string(),
      llmModel: z.string(),
      llmGroup: z.string(),
      model: z.string(),
      group: z.string(),
      timeoutSeconds: z
        .number()
        .int()
        .min(1, rangeMessage(1, 300))
        .max(300, rangeMessage(1, 300)),
      autoTimeoutSeconds: z
        .number()
        .int()
        .min(1, rangeMessage(1, 60))
        .max(60, rangeMessage(1, 60)),
      autoRatePerMin: z
        .number()
        .int()
        .min(0, rangeMessage(0, 100000))
        .max(100000, rangeMessage(0, 100000)),
      maxTokens: z
        .number()
        .int()
        .min(64, rangeMessage(64, 32768))
        .max(32768, rangeMessage(64, 32768)),
      prompt: z.string(),
      transcriptChars: z
        .number()
        .int()
        .min(1000, rangeMessage(1000, 200000))
        .max(200000, rangeMessage(1000, 200000)),
      entryChars: z
        .number()
        .int()
        .min(100, rangeMessage(100, 20000))
        .max(20000, rangeMessage(100, 20000)),
      toolResultChars: z
        .number()
        .int()
        .min(0, rangeMessage(0, 20000))
        .max(20000, rangeMessage(0, 20000)),
      flaggedAction: z.enum(['annotate', 'block']),
    })
    .superRefine((values, context) => {
      // A disabled policy judges nothing, so its models may stay empty while
      // an administrator prepares or retires them.
      if (!values.enabled) {
        return
      }
      if (values.backend === 'systemone') {
        if (values.sysoneModel === '') {
          context.addIssue({
            code: 'custom',
            path: ['sysoneModel'],
            message: t('Enter the System One judge model.'),
          })
        }
      }
      if (values.backend === 'llm' && values.llmModel.trim() === '') {
        context.addIssue({
          code: 'custom',
          path: ['llmModel'],
          message: t('Enter a model for the LLM backend.'),
        })
      }
      if (values.fallbackToLlm && values.llmModel.trim() === '') {
        context.addIssue({
          code: 'custom',
          path: ['llmModel'],
          message: t('Enter an LLM model to fall back to.'),
        })
      }
    })
}

export function toFormValues(
  defaults: SafeguardClassifierDefaults
): SafeguardFormValues {
  return {
    enabled: Boolean(defaults[OPTION_KEYS.enabled]),
    backend: defaults[OPTION_KEYS.backend] === 'llm' ? 'llm' : 'systemone',
    fallbackToLlm: Boolean(defaults[OPTION_KEYS.fallbackToLlm]),
    sysoneModel: String(defaults[OPTION_KEYS.sysoneModel]),
    sysoneGroup: String(defaults[OPTION_KEYS.sysoneGroup]),
    llmModel: String(defaults[OPTION_KEYS.llmModel]),
    llmGroup: String(defaults[OPTION_KEYS.llmGroup]),
    model: String(defaults[OPTION_KEYS.model]),
    group: String(defaults[OPTION_KEYS.group]),
    timeoutSeconds: Number(defaults[OPTION_KEYS.timeoutSeconds]),
    autoTimeoutSeconds: Number(defaults[OPTION_KEYS.autoTimeoutSeconds]),
    autoRatePerMin: Number(defaults[OPTION_KEYS.autoRatePerMin]),
    maxTokens: Number(defaults[OPTION_KEYS.maxTokens]),
    prompt: String(defaults[OPTION_KEYS.prompt]),
    transcriptChars: Number(defaults[OPTION_KEYS.transcriptChars]),
    entryChars: Number(defaults[OPTION_KEYS.entryChars]),
    toolResultChars: Number(defaults[OPTION_KEYS.toolResultChars]),
    flaggedAction:
      defaults[OPTION_KEYS.flaggedAction] === 'block' ? 'block' : 'annotate',
  }
}

export function toOptionUpdates(
  values: SafeguardFormValues
): UpdateOptionRequest[] {
  return (Object.keys(FIELD_BY_OPTION) as OptionKey[]).map((key) => ({
    key,
    value: values[FIELD_BY_OPTION[key]],
  }))
}

// A save writes the two backend pairs and clears the single pair the policy
// used before the split. A pair still only present in the old keys is adopted
// by the backend that read it, so an instance upgraded from the old schema
// keeps judging with the same model after the first save.
export function toValidatedValues(
  values: SafeguardFormValues
): SafeguardFormValues {
  const withPair = adoptLegacyPair(values)
  // The prompt applies to the LLM judge. On System One the server refuses a
  // non-empty one unless a fallback may run on the LLM backend, so it is kept
  // exactly when that fallback can read it.
  const keepsPrompt = withPair.backend === 'llm' || withPair.fallbackToLlm
  const prompt = keepsPrompt ? withPair.prompt : ''
  // The single pair is kept for the pods that still read it during a rolling
  // upgrade: it mirrors the backend that is active now. A later release can
  // clear it once every instance reads the split keys.
  const activeModel =
    withPair.backend === 'llm' ? withPair.llmModel : withPair.sysoneModel
  const activeGroup =
    withPair.backend === 'llm' ? withPair.llmGroup : withPair.sysoneGroup
  return {
    ...withPair,
    prompt,
    model: activeModel,
    group: activeGroup,
  }
}

function adoptLegacyPair(values: SafeguardFormValues): SafeguardFormValues {
  if (values.model === '') {
    return values
  }
  // The single pair is adopted only by an instance that has never saved the
  // split keys. Once either split pair is set, the legacy pair is the mirror of
  // the backend that saved last and must not move to the other backend.
  if (values.llmModel !== '' || values.sysoneModel !== '') {
    return values
  }
  if (values.backend === 'llm') {
    return {
      ...values,
      llmModel: values.model,
      llmGroup: values.group,
    }
  }
  return {
    ...values,
    sysoneModel: values.model,
    sysoneGroup: values.group,
  }
}

export function isBlockChoice(action: string): boolean {
  return action === 'block'
}
