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
import { zodResolver } from '@hookform/resolvers/zod'
import { useQueryClient } from '@tanstack/react-query'
import { useEffect, useState, useRef } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { useCopyToClipboard } from '@/hooks/use-copy-to-clipboard'
import {
  ADMIN_PERMISSION_ACTIONS,
  ADMIN_PERMISSION_RESOURCES,
  hasPermission,
} from '@/lib/admin-permissions'
import type { ChannelConnectionInfo } from '@/lib/channel-connection-info'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import {
  CHANNEL_TYPE_TASK_PLUGIN,
  CHANNEL_TYPE_VLLM,
  CHANNEL_TYPE_SGLANG,
  FIELD_PLACEHOLDERS,
} from '../../constants'
import { useChannelKeyDisclosure } from '../../hooks/use-channel-key-disclosure'
import {
  REDIRECT_PANEL_MIN_VIEWPORT,
  useRedirectPanelPlacement,
} from '../../hooks/use-redirect-panel-placement'
import {
  CHANNEL_FORM_DEFAULT_VALUES,
  transformChannelToFormDefaults,
  type ChannelFormValues,
  parseModelsString,
} from '../../lib'
import {
  getChannelConfigurationState,
  type ChannelConfigurationSection,
  type ChannelProviderTarget,
} from '../../lib/channel-configuration'
import { getChannelTypeConfig } from '../../lib/channel-type-config'
import type { Channel } from '../../types'
import { useChannels } from '../channels-provider'
import type { ModelMappingBatchSource } from '../model-mapping-batch-dialog'
import type { ModelMappingDraftRequest } from '../model-mapping-editor'
import { useChannelDrawerData } from './use-channel-drawer-data'

export type ChannelMutateDrawerProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
  currentRow?: Channel | null
}

export function useChannelDraft(props: ChannelMutateDrawerProps) {
  const { open, currentRow, onOpenChange } = props

  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const { setOpen } = useChannels()
  const currentUser = useAuthStore((s) => s.auth.user)
  const canEditSensitive = hasPermission(
    currentUser,
    ADMIN_PERMISSION_RESOURCES.CHANNEL,
    ADMIN_PERMISSION_ACTIONS.SENSITIVE_WRITE
  )
  const canOperateChannel = hasPermission(
    currentUser,
    ADMIN_PERMISSION_RESOURCES.CHANNEL,
    ADMIN_PERMISSION_ACTIONS.OPERATE
  )
  const canBindTaskPlugin = hasPermission(
    currentUser,
    ADMIN_PERMISSION_RESOURCES.TASK_PLUGIN,
    ADMIN_PERMISSION_ACTIONS.BIND
  )
  const canRevealChannelKey = currentUser?.role === ROLE.SUPER_ADMIN

  const initialModelsRef = useRef<string[]>([])
  const initialModelMappingRef = useRef<string>('')
  const initialStatusCodeMappingRef = useRef<string>('')

  const channelFormRef = useRef<HTMLFormElement>(null)
  const [modelConfiguration, setModelConfiguration] = useState<{
    pluginKey?: string
  } | null>(null)
  const [paramOverrideEditorOpen, setParamOverrideEditorOpen] = useState(false)
  const [advancedCustomEditorOpen, setAdvancedCustomEditorOpen] =
    useState(false)
  const [clipboardConnectionInfo, setClipboardConnectionInfo] =
    useState<ChannelConnectionInfo | null>(null)

  const isEditing = Boolean(currentRow)
  const requestedSide = isEditing ? 'left' : 'right'
  const [drawerSide, setDrawerSide] = useState<'left' | 'right'>(requestedSide)
  // The parent clears currentRow as soon as closing starts. Keep the last
  // open direction until the next opening, including the entire exit animation.
  if (open && drawerSide !== requestedSide) {
    setDrawerSide(requestedSide)
  }
  const channelId = currentRow?.id ?? null
  const sensitiveLocked = isEditing && !canEditSensitive
  const [providerTarget, setProviderTarget] =
    useState<ChannelProviderTarget | null>(null)
  const [choosingProvider, setChoosingProvider] = useState(true)
  const [configurationSection, setConfigurationSection] =
    useState<ChannelConfigurationSection>('connection')
  const [pendingErrorFocus, setPendingErrorFocus] = useState<string | null>(
    null
  )
  const [mappingDraftRequest, setMappingDraftRequest] =
    useState<ModelMappingDraftRequest | null>(null)
  const mappingDraftTokenRef = useRef(0)
  const [batchMapping, setBatchMapping] = useState<{
    source: ModelMappingBatchSource
  } | null>(null)
  const [redirectPanelOpen, setRedirectPanelOpen] = useState(false)
  const [redirectSyncModels, setRedirectSyncModels] = useState(true)
  const syncedAliasesRef = useRef(new Set<string>())
  const syncedTargetsRef = useRef(new Set<string>())
  const [viewportWide, setViewportWide] = useState(
    () => window.innerWidth >= REDIRECT_PANEL_MIN_VIEWPORT
  )
  useEffect(() => {
    const update = () =>
      setViewportWide(window.innerWidth >= REDIRECT_PANEL_MIN_VIEWPORT)
    update()
    window.addEventListener('resize', update)
    return () => window.removeEventListener('resize', update)
  }, [])
  const redirectPanelPlacement = useRedirectPanelPlacement(
    channelFormRef,
    redirectPanelOpen && viewportWide,
    drawerSide
  )
  const redirectPanelActive =
    redirectPanelOpen && viewportWide && redirectPanelPlacement !== null
  const showProviderPicker =
    choosingProvider && (!isEditing || Boolean(providerTarget))
  const providerControlRef = useRef<HTMLButtonElement>(null)
  const previousProviderPicker = useRef(false)
  useEffect(() => {
    if (open && previousProviderPicker.current && !showProviderPicker) {
      providerControlRef.current?.focus({ preventScroll: true })
    }
    previousProviderPicker.current = showProviderPicker
  }, [open, showProviderPicker])
  const loadedForm = useRef<{ channelId: number; snapshot: string } | null>(
    null
  )

  const data = useChannelDrawerData({
    open,
    channelId,
    isEditing,
    sensitiveLocked,
    showProviderPicker,
    canBindTaskPlugin,
  })
  const { channelData, toolCatalog, toolAwareSchema, defaultBaseURLs } = data

  const { copyToClipboard } = useCopyToClipboard()

  const { channelKey, isChannelKeyLoading, handleRevealKey, verification } =
    useChannelKeyDisclosure(open, channelId)

  // Check if this is a multi-key channel
  const isMultiKeyChannel =
    isEditing && channelData?.data?.channel_info?.is_multi_key === true

  // Form setup
  const form = useForm<ChannelFormValues>({
    resolver: zodResolver(toolAwareSchema),
    defaultValues: CHANNEL_FORM_DEFAULT_VALUES,
  })

  // Watch values once for conditional fields and configuration indicators.
  const formValues = form.watch()
  const multiKeyMode = formValues.multi_key_mode
  const multiKeyType = formValues.multi_key_type
  const keyMode = formValues.key_mode
  const currentGroups = formValues.group
  const currentType = formValues.type
  const baseUrlPlaceholder = [CHANNEL_TYPE_VLLM, CHANNEL_TYPE_SGLANG].includes(
    currentType
  )
    ? t(
        getChannelTypeConfig(currentType).hints?.baseUrl ||
          FIELD_PLACEHOLDERS.BASE_URL
      )
    : defaultBaseURLs?.[currentType] || t(FIELD_PLACEHOLDERS.BASE_URL)
  const currentStatus = formValues.status
  const currentBaseUrl = formValues.base_url
  const currentTaskPluginKey = formValues.task_plugin_key
  const currentTaskExtendPluginKeys = formValues.task_extend_plugin_keys
  const currentKey = formValues.key
  const currentModels = formValues.models
  const currentModelMapping = formValues.model_mapping
  const awsKeyType = formValues.aws_key_type
  const vertexKeyType = formValues.vertex_key_type
  const upstreamModelUpdateCheckEnabled =
    formValues.upstream_model_update_check_enabled
  const currentSettings = formValues.settings
  const currentAdvancedCustom = formValues.advanced_custom
  const currentHeaderOverride = formValues.header_override
  const currentProxy = formValues.proxy
  const currentHttpProtocol = formValues.http_protocol

  const formErrors = form.formState.errors
  const configuration = getChannelConfigurationState(
    formValues,
    formErrors,
    isEditing,
    toolCatalog
  )

  // Load channel data into form when editing
  useEffect(() => {
    if (!open) {
      setModelConfiguration(null)
      form.reset(CHANNEL_FORM_DEFAULT_VALUES)
      loadedForm.current = null
      setProviderTarget(null)
      setChoosingProvider(true)
      setConfigurationSection('connection')
      setPendingErrorFocus(null)
      return
    }
    if (isEditing && channelData?.data) {
      const isNewChannel = loadedForm.current?.channelId !== channelId
      // Model selectors also change values without setting RHF's dirty flag.
      // Refresh untouched forms, while retaining every kind of unsaved input.
      if (
        !isNewChannel &&
        loadedForm.current?.snapshot !== JSON.stringify(form.getValues())
      ) {
        return
      }
      const defaults = transformChannelToFormDefaults(channelData.data)
      form.reset(defaults)
      loadedForm.current = {
        channelId: channelData.data.id,
        snapshot: JSON.stringify(form.getValues()),
      }
      setProviderTarget(
        defaults.type === CHANNEL_TYPE_TASK_PLUGIN
          ? { kind: 'plugin', key: defaults.task_plugin_key || '' }
          : { kind: 'builtin', type: defaults.type }
      )
      if (isNewChannel) {
        setModelConfiguration(null)
        setChoosingProvider(false)
        setConfigurationSection('connection')
        setPendingErrorFocus(null)
      }
      // Store initial values for comparison
      initialModelsRef.current = parseModelsString(
        channelData.data.models || ''
      )
      initialModelMappingRef.current = channelData.data.model_mapping || ''
      initialStatusCodeMappingRef.current =
        channelData.data.status_code_mapping || ''
    } else if (!isEditing) {
      form.reset(CHANNEL_FORM_DEFAULT_VALUES)
      initialModelsRef.current = []
      initialModelMappingRef.current = ''
      initialStatusCodeMappingRef.current = ''
    }
  }, [isEditing, channelId, channelData, form, open])

  // Handle type change - set default values for specific types
  useEffect(() => {
    if (isEditing) return // Don't auto-set defaults when editing

    // Type 45 (VolcEngine) - set default base_url
    if (currentType === 45) {
      const currentBaseUrlValue = form.getValues('base_url')
      if (!currentBaseUrlValue || currentBaseUrlValue === '') {
        form.setValue('base_url', 'https://ark.cn-beijing.volces.com')
      }
    }

    // Type 18 (Xunfei) - set default other (version)
    if (currentType === 18) {
      const currentOther = form.getValues('other')
      if (!currentOther || currentOther === '') {
        form.setValue('other', 'v2.1')
      }
    }
  }, [currentType, isEditing, form])

  useEffect(() => {
    if (currentType !== 45 || currentBaseUrl !== 'doubao-coding-plan') return

    form.setValue('base_url', 'https://ark.cn-beijing.volces.com', {
      shouldDirty: false,
      shouldValidate: true,
    })
  }, [currentBaseUrl, currentType, form])

  return {
    open,
    currentRow,
    onOpenChange,
    queryClient,
    setOpen,
    currentUser,
    canEditSensitive,
    canOperateChannel,
    canBindTaskPlugin,
    canRevealChannelKey,
    initialModelsRef,
    initialModelMappingRef,
    initialStatusCodeMappingRef,
    channelFormRef,
    modelConfiguration,
    setModelConfiguration,
    paramOverrideEditorOpen,
    setParamOverrideEditorOpen,
    advancedCustomEditorOpen,
    setAdvancedCustomEditorOpen,
    clipboardConnectionInfo,
    setClipboardConnectionInfo,
    isEditing,
    drawerSide,
    channelId,
    sensitiveLocked,
    providerTarget,
    setProviderTarget,
    setChoosingProvider,
    configurationSection,
    setConfigurationSection,
    pendingErrorFocus,
    setPendingErrorFocus,
    mappingDraftRequest,
    setMappingDraftRequest,
    mappingDraftTokenRef,
    batchMapping,
    setBatchMapping,
    redirectPanelOpen,
    setRedirectPanelOpen,
    redirectSyncModels,
    setRedirectSyncModels,
    syncedAliasesRef,
    syncedTargetsRef,
    viewportWide,
    redirectPanelPlacement,
    redirectPanelActive,
    showProviderPicker,
    providerControlRef,
    copyToClipboard,
    channelKey,
    isChannelKeyLoading,
    handleRevealKey,
    verification,
    isMultiKeyChannel,
    form,
    formValues,
    multiKeyMode,
    multiKeyType,
    keyMode,
    currentGroups,
    currentType,
    baseUrlPlaceholder,
    currentStatus,
    currentBaseUrl,
    currentTaskPluginKey,
    currentTaskExtendPluginKeys,
    currentKey,
    currentModels,
    currentModelMapping,
    awsKeyType,
    vertexKeyType,
    upstreamModelUpdateCheckEnabled,
    currentSettings,
    currentAdvancedCustom,
    currentHeaderOverride,
    currentProxy,
    currentHttpProtocol,
    configuration,
    ...data,
  }
}
export type ChannelDraft = ReturnType<typeof useChannelDraft>
