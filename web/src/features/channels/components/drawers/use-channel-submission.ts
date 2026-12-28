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
import {
  type ComponentProps,
  useEffect,
  useState,
  useCallback,
  useRef,
} from 'react'
import type { SubmitErrorHandler } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import type { Sheet } from '@/components/ui/sheet'
import { handleServerError } from '@/lib/handle-server-error'

import { ERROR_MESSAGES } from '../../constants'
import { useChannelMutateForm } from '../../hooks/use-channel-mutate-form'
import {
  CHANNEL_FORM_DEFAULT_VALUES,
  channelsQueryKeys,
  type ChannelFormValues,
  parseModelsString,
  formatModelsArray,
  hasModelConfigChanged,
  findMissingModelsInMapping,
  invalidateSavedChannel,
  validateModelMappingJson,
} from '../../lib'
import { getChannelConfigurationSection } from '../../lib/channel-configuration'
import {
  collectInvalidStatusCodeEntries,
  collectNewDisallowedStatusCodeRedirects,
} from '../../lib/status-code-risk-guard'
import { CODEX_SEARCH_MAPPING_REQUIRED } from '../../lib/websearch-setting'
import type { MissingModelsAction } from '../dialogs/missing-models-confirmation-dialog'
import type { PassthroughKind } from '../dialogs/passthrough-warning-dialog'
import type { ChannelDraft } from './use-channel-draft'

const SENSITIVE_FORM_FIELDS = [
  'type',
  'base_url',
  'key',
  'openai_organization',
  'other',
  'key_mode',
  'param_override',
  'header_override',
  'settings',
  'setting',
  'advanced_custom',
  'is_enterprise_account',
  'vertex_key_type',
  'vertex_project_id',
  'vertex_api_version',
  'aws_key_type',
  'aws_api_type',
  'azure_responses_version',
  'force_format',
  'thinking_to_content',
  'balance_source',
  'proxy',
  'http_protocol',
  'http2_connection_shards',
  'response_header_timeout_seconds',
  'response_header_timeout_retry_seconds',
  'max_images_per_request',
  'tls_insecure_skip_verify',
  'prefer_ipv4',
  'mistral_billing_ledger',
  'mistral_monthly_limit_usd',
  'mistral_affinity_mode',
  'antigravity_client_impersonation',
  'pass_through_body_enabled',
  'responses_websocket_enabled',
  'no_charge_empty_failure',
  'responses_compaction',
  'system_prompt',
  'system_prompt_override',
  'allow_service_tier',
  'disable_store',
  'allow_safety_identifier',
  'allow_include_obfuscation',
  'allow_inference_geo',
  'allow_speed',
  'claude_beta_query',
  'ollama_openai_chat',
  'disable_task_polling_sleep',
  'upstream_model_update_check_enabled',
  'upstream_model_update_auto_sync_enabled',
  'upstream_model_update_ignored_models',
] satisfies (keyof ChannelFormValues)[]

export function useChannelSubmission(draft: ChannelDraft) {
  const { t } = useTranslation()

  const {
    currentRow,
    onOpenChange,
    queryClient,
    setOpen,
    canEditSensitive,
    initialModelsRef,
    initialModelMappingRef,
    initialStatusCodeMappingRef,
    channelFormRef,
    setClipboardConnectionInfo,
    isEditing,
    channelId,
    sensitiveLocked,
    providerTarget,
    setChoosingProvider,
    configurationSection,
    setConfigurationSection,
    pendingErrorFocus,
    setPendingErrorFocus,
    showProviderPicker,
    isMultiKeyChannel,
    form,
    toolCatalog,
    channelData,
  } = draft

  const [statusCodeRiskOpen, setStatusCodeRiskOpen] = useState(false)
  const [statusCodeRiskDetailItems, setStatusCodeRiskDetailItems] = useState<
    string[]
  >([])
  const statusCodeRiskResolveRef = useRef<
    ((confirmed: boolean) => void) | null
  >(null)
  const [passthroughWarningKind, setPassthroughWarningKind] =
    useState<PassthroughKind | null>(null)
  const passthroughWarningResolveRef = useRef<
    ((confirmed: boolean) => void) | null
  >(null)
  const [missingModelsDialogOpen, setMissingModelsDialogOpen] = useState(false)
  const [missingModelsList, setMissingModelsList] = useState<string[]>([])
  const missingModelsResolveRef = useRef<
    ((action: MissingModelsAction) => void) | null
  >(null)

  // Handle successful submission
  const handleSuccess = useCallback(() => {
    if (channelId) {
      invalidateSavedChannel(queryClient, channelId)
    } else {
      queryClient.invalidateQueries({ queryKey: channelsQueryKeys.lists() })
    }
    onOpenChange(false)
    setOpen(null)
  }, [channelId, queryClient, onOpenChange, setOpen])

  // Show missing models confirmation dialog
  const confirmMissingModelMappings = useCallback(
    (missingModels: string[]): Promise<MissingModelsAction> => {
      return new Promise((resolve) => {
        setMissingModelsList(missingModels)
        setMissingModelsDialogOpen(true)
        missingModelsResolveRef.current = resolve
      })
    },
    []
  )

  // Handle missing models dialog action
  const handleMissingModelsAction = useCallback(
    (action: MissingModelsAction) => {
      setMissingModelsDialogOpen(false)
      if (missingModelsResolveRef.current) {
        missingModelsResolveRef.current(action)
        missingModelsResolveRef.current = null
      }
    },
    []
  )

  const confirmStatusCodeRisk = useCallback(
    (detailItems: string[]): Promise<boolean> =>
      new Promise((resolve) => {
        statusCodeRiskResolveRef.current = resolve
        setStatusCodeRiskDetailItems(detailItems)
        setStatusCodeRiskOpen(true)
      }),
    []
  )

  const handleStatusCodeRiskAction = useCallback((confirmed: boolean) => {
    setStatusCodeRiskOpen(false)
    setStatusCodeRiskDetailItems([])
    if (statusCodeRiskResolveRef.current) {
      statusCodeRiskResolveRef.current(confirmed)
      statusCodeRiskResolveRef.current = null
    }
  }, [])

  // Passthrough bypasses model redirect, overrides and conversion, so every
  // control that enables it (quick options, request section, header template)
  // routes through this single confirmation before the value changes.
  const confirmEnablePassthrough = useCallback(
    (kind: PassthroughKind): Promise<boolean> =>
      new Promise((resolve) => {
        passthroughWarningResolveRef.current?.(false)
        passthroughWarningResolveRef.current = resolve
        setPassthroughWarningKind(kind)
      }),
    []
  )

  const handlePassthroughWarningAction = useCallback((confirmed: boolean) => {
    setPassthroughWarningKind(null)
    if (passthroughWarningResolveRef.current) {
      passthroughWarningResolveRef.current(confirmed)
      passthroughWarningResolveRef.current = null
    }
  }, [])

  useEffect(() => {
    return () => {
      passthroughWarningResolveRef.current?.(false)
      passthroughWarningResolveRef.current = null
    }
  }, [])

  useEffect(() => {
    return () => {
      if (statusCodeRiskResolveRef.current) {
        statusCodeRiskResolveRef.current(false)
        statusCodeRiskResolveRef.current = null
      }
    }
  }, [])

  const channelMutation = useChannelMutateForm({
    currentRow,
    isEditing,
    isMultiKeyChannel,
    toolCatalog,
    onSuccess: handleSuccess,
  })

  const isSubmitting = channelMutation.isPending || form.formState.isSubmitting

  // Submit handler
  const onSubmit = useCallback(
    async (data: ChannelFormValues) => {
      if (isEditing && !channelData?.data) return
      if (!isEditing && (!providerTarget || !canEditSensitive)) return
      // Validate key is required when creating
      if (!isEditing && !data.key?.trim()) {
        form.setError('key', {
          type: 'manual',
          message: ERROR_MESSAGES.REQUIRED_KEY,
        })
        setConfigurationSection('connection')
        setPendingErrorFocus('key')
        return
      }

      if (sensitiveLocked) {
        const dirtyFields = form.formState.dirtyFields as Partial<
          Record<keyof ChannelFormValues, unknown>
        >
        const hasSensitiveChanges = SENSITIVE_FORM_FIELDS.some((field) =>
          Boolean(dirtyFields[field])
        )
        if (hasSensitiveChanges) {
          toast.error(
            t('You do not have permission to edit sensitive channel settings.')
          )
          return
        }
      }

      // Validate status_code_mapping entries
      if (data.status_code_mapping?.trim()) {
        const invalidEntries = collectInvalidStatusCodeEntries(
          data.status_code_mapping
        )
        if (invalidEntries.length > 0) {
          const message = t(
            'Invalid status code mapping entries: {{entries}}',
            {
              entries: invalidEntries.join(', '),
            }
          )
          form.setError('status_code_mapping', { type: 'manual', message })
          setConfigurationSection('request')
          setPendingErrorFocus('status_code_mapping')
          toast.error(message)
          return
        }

        const riskyRedirects = collectNewDisallowedStatusCodeRedirects(
          initialStatusCodeMappingRef.current,
          data.status_code_mapping
        )
        if (riskyRedirects.length > 0) {
          const confirmed = await confirmStatusCodeRisk(riskyRedirects)
          if (!confirmed) return
        }
      }

      // Validate model_mapping JSON format
      const hasModelMapping =
        typeof data.model_mapping === 'string' &&
        data.model_mapping.trim() !== ''
      const modelMappingValue = data.model_mapping || ''

      if (hasModelMapping) {
        const validation = validateModelMappingJson(modelMappingValue)
        if (!validation.valid) {
          form.setError('model_mapping', {
            type: 'manual',
            message: t(validation.error || 'Invalid model mapping'),
          })
          setConfigurationSection('routing')
          setPendingErrorFocus('model_mapping')
          handleServerError(
            validation,
            t(validation.error || 'Invalid model mapping')
          )
          return
        }
      }

      // Normalize models array
      const normalizedModels = parseModelsString(data.models || '')

      // Check for missing models in model_mapping
      if (hasModelMapping) {
        const missingModels = findMissingModelsInMapping(
          modelMappingValue,
          normalizedModels
        )

        const shouldPromptMissing =
          missingModels.length > 0 &&
          hasModelConfigChanged(
            normalizedModels,
            data.model_mapping || '',
            initialModelsRef.current,
            initialModelMappingRef.current
          )

        if (shouldPromptMissing) {
          const confirmAction = await confirmMissingModelMappings(missingModels)
          if (confirmAction === 'cancel') {
            return
          }
          if (confirmAction === 'add') {
            const updatedModels = [
              ...new Set([...normalizedModels, ...missingModels]),
            ]
            data.models = formatModelsArray(updatedModels)
            form.setValue('models', data.models)
          }
        }
      }

      try {
        await channelMutation.mutateAsync(data)
      } catch {
        // The mutation reports the server error; keep the draft open for correction.
      }
    },
    [
      initialModelsRef,
      initialModelMappingRef,
      initialStatusCodeMappingRef,
      setConfigurationSection,
      setPendingErrorFocus,
      isEditing,
      providerTarget,
      canEditSensitive,
      sensitiveLocked,
      channelData,
      form,
      confirmMissingModelMappings,
      confirmStatusCodeRisk,
      channelMutation,
      t,
    ]
  )

  const onInvalid: SubmitErrorHandler<ChannelFormValues> = useCallback(
    (errors) => {
      const field = Object.keys(errors)[0]
      if (field) {
        setConfigurationSection(
          field === 'model_mapping' &&
            errors.model_mapping?.message === CODEX_SEARCH_MAPPING_REQUIRED
            ? 'connection'
            : getChannelConfigurationSection(field)
        )
        setPendingErrorFocus(field)
      }
      toast.error(t('Please fix the highlighted fields before saving'))
    },
    [t, setConfigurationSection, setPendingErrorFocus]
  )

  useEffect(() => {
    if (!pendingErrorFocus || showProviderPicker) return
    const frame = window.requestAnimationFrame(() => {
      const panel = channelFormRef.current?.querySelector(
        '[role="tabpanel"]:not([hidden])'
      )
      const invalid = panel?.querySelector<HTMLElement>('[aria-invalid="true"]')
      const item = invalid?.closest<HTMLElement>('[data-slot="form-item"]')
      const controls =
        'input:not([type="hidden"]), textarea, button, [contenteditable="true"], [tabindex]:not([tabindex="-1"])'
      const focusTarget = invalid?.matches(controls)
        ? invalid
        : item?.querySelector<HTMLElement>(controls)
      item?.scrollIntoView({ block: 'center', behavior: 'smooth' })
      focusTarget?.focus({ preventScroll: true })
      setPendingErrorFocus(null)
    })
    return () => window.cancelAnimationFrame(frame)
  }, [
    pendingErrorFocus,
    configurationSection,
    showProviderPicker,
    channelFormRef,
    setPendingErrorFocus,
  ])

  // Handle drawer close
  const handleOpenChange = useCallback<
    NonNullable<ComponentProps<typeof Sheet>['onOpenChange']>
  >(
    (v, details) => {
      if (!v && isSubmitting) return
      if (
        !v &&
        showProviderPicker &&
        providerTarget &&
        details.reason === 'escape-key'
      ) {
        details.cancel()
        setChoosingProvider(false)
        return
      }
      onOpenChange(v)
      if (!v) {
        form.reset(CHANNEL_FORM_DEFAULT_VALUES)
        setClipboardConnectionInfo(null)
      }
    },
    [
      onOpenChange,
      form,
      isSubmitting,
      showProviderPicker,
      providerTarget,
      setClipboardConnectionInfo,
      setChoosingProvider,
    ]
  )

  return {
    statusCodeRiskOpen,
    statusCodeRiskDetailItems,
    passthroughWarningKind,
    missingModelsDialogOpen,
    setMissingModelsDialogOpen,
    missingModelsList,
    handleMissingModelsAction,
    handleStatusCodeRiskAction,
    confirmEnablePassthrough,
    handlePassthroughWarningAction,
    isSubmitting,
    onSubmit,
    onInvalid,
    handleOpenChange,
  }
}
