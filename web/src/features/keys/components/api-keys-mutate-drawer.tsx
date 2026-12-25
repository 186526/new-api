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
import { useQuery } from '@tanstack/react-query'
import { isAxiosError } from 'axios'
import { ChevronDown, KeyRound, Settings2, WalletCards } from 'lucide-react'
import { useEffect, useId, useMemo, useRef, useState } from 'react'
import {
  useForm,
  type Resolver,
  type SubmitErrorHandler,
} from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { DateTimePicker } from '@/components/datetime-picker'
import {
  SideDrawerSection,
  SideDrawerSectionHeader,
  sideDrawerContentClassName,
  sideDrawerFooterClassName,
  sideDrawerFormClassName,
  sideDrawerHeaderClassName,
  sideDrawerSwitchItemClassName,
} from '@/components/drawer-layout'
import { MultiSelect } from '@/components/multi-select'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import {
  Field,
  FieldDescription,
  FieldGroup,
  FieldLabel,
  FieldLegend,
  FieldSet,
} from '@/components/ui/field'
import {
  Form,
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import {
  Sheet,
  SheetClose,
  SheetContent,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import { RelatedPolicyLink } from '@/features/system-settings/request-policies/related-policy-link'
import { getUserHookGuardrails, listUserHooks } from '@/features/user-hooks/api'
import { useStatus } from '@/hooks/use-status'
import { getUserModels, getUserGroups } from '@/lib/api'
import { getCurrencyDisplay, getCurrencyLabel } from '@/lib/currency'
import { handleServerError } from '@/lib/handle-server-error'
import {
  requireServerSuccess,
  translateServerText,
} from '@/lib/server-error-message'
import { cn } from '@/lib/utils'

import {
  createApiKey,
  updateApiKey,
  getApiKey,
  getTokenAutoGroups,
} from '../api'
import { ERROR_MESSAGES, SUCCESS_MESSAGES } from '../constants'
import {
  getApiKeyFormSchema,
  type ApiKeyFormValues,
  getApiKeyFormDefaultValues,
  transformFormDataToPayload,
  transformApiKeyToFormDefaults,
} from '../lib'
import {
  attachRedactionError,
  needsRedactionRevision,
  redactionErrorMessage,
} from '../lib/redaction-feedback'
import type { ApiKey, ApiResponse } from '../types'
import { ApiKeyGatewayHook } from './api-key-gateway-hook'
import {
  ApiKeyGroupCombobox,
  type ApiKeyGroupOption,
} from './api-key-group-combobox'
import { ApiKeyRedactionSection } from './api-key-redaction-section'
import { useApiKeys } from './api-keys-provider'
import { AutoGroupOrderEditor } from './auto-group-order-editor'

type ApiKeyMutateDrawerProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
  currentRow?: ApiKey
}

export function ApiKeysMutateDrawer({
  open,
  onOpenChange,
  currentRow,
}: ApiKeyMutateDrawerProps) {
  const { t } = useTranslation()
  const isUpdate = !!currentRow
  const currentRowId = currentRow?.id
  const { triggerRefresh } = useApiKeys()
  const { status, loading: statusLoading } = useStatus()
  const formId = useId()
  const submitting = useRef(false)
  const [isSubmitting, setIsSubmitting] = useState(false)
  const [createUnconfirmed, setCreateUnconfirmed] = useState(false)
  const [advancedOpen, setAdvancedOpen] = useState(false)
  const [initializedTarget, setInitializedTarget] = useState<string | null>(
    null
  )
  const defaultUseAutoGroup = status?.default_use_auto_group === true

  // Fetch models
  const { data: modelsData } = useQuery({
    queryKey: ['user-models'],
    queryFn: async () => requireServerSuccess(await getUserModels()),
    enabled: open,
    staleTime: 0,
  })

  // Fetch groups
  const {
    data: groupsData,
    isFetched: groupsFetched,
    isFetching: groupsFetching,
  } = useQuery({
    queryKey: ['user-groups'],
    queryFn: async () => requireServerSuccess(await getUserGroups()),
    enabled: open,
    staleTime: 0,
  })

  const {
    data: apiKeyData,
    isFetched: apiKeyFetched,
    isFetching: apiKeyFetching,
  } = useQuery({
    queryKey: ['api-key', currentRowId],
    queryFn: async () =>
      requireServerSuccess(await getApiKey(currentRowId ?? 0)),
    enabled: open && isUpdate && currentRowId !== undefined,
    staleTime: 0,
  })

  const {
    data: autoGroupsData,
    isFetched: autoGroupsFetched,
    isFetching: autoGroupsFetching,
  } = useQuery({
    queryKey: ['token-auto-groups'],
    queryFn: async () => requireServerSuccess(await getTokenAutoGroups()),
    enabled: open,
    staleTime: 0,
  })

  const { data: userHookGuardrails } = useQuery({
    queryKey: ['user-hook-guardrails'],
    queryFn: async () =>
      requireServerSuccess(await getUserHookGuardrails()).data,
    enabled: open,
    retry: false,
  })
  const { data: userHooksData } = useQuery({
    queryKey: ['user-hooks'],
    queryFn: async () => requireServerSuccess(await listUserHooks()).data,
    enabled: open && !!userHookGuardrails?.available,
    retry: false,
  })
  const userHooks = useMemo(() => userHooksData?.hooks ?? [], [userHooksData])
  const scriptCatalogReady = !userHookGuardrails?.available || !!userHooksData

  const models = modelsData?.data || []
  const groups = useMemo<ApiKeyGroupOption[]>(
    () =>
      Object.entries(groupsData?.data || {}).map(([key, info]) => ({
        value: key,
        label: key,
        desc: info.desc ? translateServerText(t, info.desc) : key,
        ratio: info.ratio,
      })),
    [groupsData, t]
  )
  const backendHasAuto = groups.some((g) => g.value === 'auto')
  const availableAutoGroupNames = useMemo(
    () => groups.filter((group) => group.value !== 'auto').map((g) => g.value),
    [groups]
  )
  const globalAutoGroups = useMemo(() => {
    const available = new Set(availableAutoGroupNames)
    return (autoGroupsData?.data?.groups || []).filter((group) =>
      available.has(group)
    )
  }, [autoGroupsData, availableAutoGroupNames])
  const globalAutoGroupOptions = useMemo(() => {
    const groupsByValue = new Map(groups.map((group) => [group.value, group]))
    return globalAutoGroups.flatMap((group) => {
      const option = groupsByValue.get(group)
      return option ? [option] : []
    })
  }, [globalAutoGroups, groups])
  const maxAutoGroups =
    Number.isInteger(autoGroupsData?.data?.max_count) &&
    Number(autoGroupsData?.data?.max_count) > 0
      ? Number(autoGroupsData?.data?.max_count)
      : 5
  const schema = useMemo(
    () => getApiKeyFormSchema(t, maxAutoGroups),
    [t, maxAutoGroups]
  )

  const form = useForm<ApiKeyFormValues>({
    resolver: zodResolver(schema) as unknown as Resolver<ApiKeyFormValues>,
    defaultValues: getApiKeyFormDefaultValues(defaultUseAutoGroup),
  })

  // Load existing data when updating
  useEffect(() => {
    if (!open) {
      form.reset(
        getApiKeyFormDefaultValues(defaultUseAutoGroup && backendHasAuto)
      )
      setInitializedTarget(null)
      return
    }
    if (
      !groupsFetched ||
      groupsFetching ||
      !autoGroupsFetched ||
      autoGroupsFetching
    ) {
      return
    }
    if (isUpdate && (!apiKeyFetched || apiKeyFetching)) return
    if (!scriptCatalogReady) return
    if (!isUpdate && statusLoading) return
    const target = isUpdate && currentRow ? `update:${currentRow.id}` : 'create'
    if (initializedTarget === target) return
    if (isUpdate && currentRow) {
      if (apiKeyData?.success && apiKeyData.data) {
        const storedHookId = apiKeyData.data.hook_user_script_id ?? 0
        const storedHook = userHooks.find(
          (hook) => hook.id === storedHookId && hook.mode === 'gateway'
        )
        const retainedHookId = storedHook ? storedHookId : 0
        form.reset({
          ...transformApiKeyToFormDefaults(
            apiKeyData.data,
            availableAutoGroupNames,
            maxAutoGroups
          ),
          hook_user_script_id: retainedHookId,
          hook_user_script_enabled:
            retainedHookId > 0 &&
            (apiKeyData.data.hook_user_script_enabled ?? false),
        })
        setPolicyState({ target, revision: apiKeyData.data.redaction_revision })
        setInitializedTarget(target)
      }
    } else {
      form.reset(
        getApiKeyFormDefaultValues(defaultUseAutoGroup && backendHasAuto)
      )
      setInitializedTarget(target)
    }
  }, [
    open,
    isUpdate,
    currentRow,
    form,
    defaultUseAutoGroup,
    statusLoading,
    backendHasAuto,
    groupsFetched,
    groupsFetching,
    autoGroupsFetched,
    autoGroupsFetching,
    apiKeyData,
    apiKeyFetched,
    apiKeyFetching,
    availableAutoGroupNames,
    maxAutoGroups,
    initializedTarget,
    userHooks,
    userHooksData,
    userHookGuardrails,
    scriptCatalogReady,
  ])

  const formTarget =
    isUpdate && currentRow ? `update:${currentRow.id}` : 'create'
  const isFormInitialized = initializedTarget === formTarget
  const selectedGroup = form.watch('group')

  // Correct group after groups load: if the form value is not in available groups, fall back
  useEffect(() => {
    if (groups.length === 0) return
    const currentGroup = selectedGroup
    if (currentGroup && !groups.some((g) => g.value === currentGroup)) {
      const fallback =
        groups.find((g) => g.value === 'default')?.value ??
        groups[0]?.value ??
        ''
      form.setValue('group', fallback)
      if (currentGroup === 'auto') {
        form.setValue('auto_groups', [])
        form.setValue('auto_groups_mode', 'inherit')
        form.setValue('cross_group_retry', false)
      }
    }
  }, [groups, form, selectedGroup])

  const { dirtyFields } = form.formState
  const [policyState, setPolicyState] = useState<{
    target: string
    revision?: number
    conflict?: ApiKey | true
  } | null>(null)
  const [reviewingPolicy, setReviewingPolicy] = useState(false)
  const policy = open && policyState?.target === formTarget ? policyState : null

  useEffect(() => {
    if (open) return
    setPolicyState(null)
    setCreateUnconfirmed(false)
  }, [open])

  function reportSaveError(result: ApiResponse, fallback: string) {
    if (
      result.field === 'count' &&
      result.message_key === 'token.invalid_create_count'
    ) {
      form.setError(
        'tokenCount',
        { message: t('Token count must be between 1 and 100.') },
        { shouldFocus: true }
      )
      return
    }
    const message = redactionErrorMessage(t, result, fallback)
    if (attachRedactionError(form.setError, result, message)) return
    if (result.message_key?.startsWith('redaction.') || message !== fallback) {
      toast.error(message)
    } else {
      handleServerError(result, fallback)
    }
  }

  async function reviewLatestPolicy() {
    if (!currentRow) return
    setReviewingPolicy(true)
    try {
      const result = requireServerSuccess(await getApiKey(currentRow.id))
      if (result.data?.redaction_revision === undefined) {
        throw new Error(t('Could not load the latest redaction policy'))
      }
      setPolicyState({ target: formTarget, conflict: result.data })
    } catch (error) {
      handleServerError(error, t('Could not load the latest redaction policy'))
    } finally {
      setReviewingPolicy(false)
    }
  }

  function leaveCreationUnconfirmed() {
    setCreateUnconfirmed(true)
    triggerRefresh()
  }

  const onSubmit = async (data: ApiKeyFormValues) => {
    if (submitting.current || policy?.conflict || createUnconfirmed) return
    submitting.current = true
    setIsSubmitting(true)
    try {
      const basePayload = transformFormDataToPayload(data, {
        enabled: !isUpdate || dirtyFields.redaction_enabled === true,
        config: !isUpdate || !!dirtyFields.redaction_config,
      })
      if (currentRow) {
        const result = await updateApiKey({
          ...basePayload,
          id: currentRow.id,
          ...(needsRedactionRevision(basePayload) && {
            redaction_revision: policy?.revision,
          }),
        })
        if (!result.success) {
          reportSaveError(result, t(ERROR_MESSAGES.UPDATE_FAILED))
          return
        }
        toast.success(t(SUCCESS_MESSAGES.API_KEY_UPDATED))
      } else {
        const count = data.tokenCount ?? 1
        const result = await createApiKey({ ...basePayload, count })
        if (result?.success === false) {
          reportSaveError(result, t(ERROR_MESSAGES.CREATE_FAILED))
          return
        }
        if (result?.success !== true || result.data?.created !== count) {
          leaveCreationUnconfirmed()
          return
        }
        toast.success(t('Successfully created {{count}} API Key(s)', { count }))
      }
      triggerRefresh()
      onOpenChange(false)
    } catch (error) {
      const response = isAxiosError<ApiResponse & { code?: string }>(error)
        ? error.response
        : undefined
      if (
        isUpdate &&
        response?.status === 409 &&
        response.data?.code === 'redaction_revision_conflict'
      ) {
        setPolicyState({ target: formTarget, conflict: true })
      } else if (
        !isUpdate &&
        (!response || response.status === 408 || response.status >= 500)
      ) {
        leaveCreationUnconfirmed()
      } else if (response?.data?.success === false) {
        reportSaveError(
          response.data,
          t(
            isUpdate
              ? ERROR_MESSAGES.UPDATE_FAILED
              : ERROR_MESSAGES.CREATE_FAILED
          )
        )
      } else {
        handleServerError(error, t(ERROR_MESSAGES.UNEXPECTED))
      }
    } finally {
      submitting.current = false
      setIsSubmitting(false)
    }
  }

  const onInvalid: SubmitErrorHandler<ApiKeyFormValues> = () => {
    toast.error(t('Please fix the highlighted fields before saving'))
  }

  const handleSetExpiry = (months: number, days: number, hours: number) => {
    if (months === 0 && days === 0 && hours === 0) {
      form.setValue('expired_time', null)
      return
    }

    const now = new Date()
    now.setMonth(now.getMonth() + months)
    now.setDate(now.getDate() + days)
    now.setHours(now.getHours() + hours)

    form.setValue('expired_time', now)
  }

  const { meta: currencyMeta } = getCurrencyDisplay()
  const currencyLabel = getCurrencyLabel()
  const tokensOnly = currencyMeta.kind === 'tokens'
  const quotaLabel = t('Quota ({{currency}})', { currency: currencyLabel })
  const quotaPlaceholder = tokensOnly
    ? t('Enter quota in tokens')
    : t('Enter quota in {{currency}}', { currency: currencyLabel })
  const autoGroupsMode = form.watch('auto_groups_mode')
  const unlimitedQuota = form.watch('unlimited_quota')

  return (
    <Sheet
      open={open}
      onOpenChange={(nextOpen) => {
        if (!submitting.current) onOpenChange(nextOpen)
      }}
    >
      <SheetContent
        className={sideDrawerContentClassName('max-w-none sm:!max-w-[620px]')}
      >
        <SheetHeader className={sideDrawerHeaderClassName()}>
          <SheetTitle>
            {isUpdate ? t('Update API Key') : t('Create API Key')}
          </SheetTitle>
          <SheetDescription>
            {isUpdate
              ? t('Update the API key by providing necessary info.')
              : t('Add a new API key by providing necessary info.')}
          </SheetDescription>
        </SheetHeader>
        <Form {...form}>
          <form
            id={formId}
            method='post'
            noValidate
            onSubmit={form.handleSubmit(onSubmit, onInvalid)}
            aria-busy={!isFormInitialized || isSubmitting}
            inert={!isFormInitialized || isSubmitting ? true : undefined}
            className={sideDrawerFormClassName('gap-5')}
          >
            <SideDrawerSection>
              <SideDrawerSectionHeader
                title={t('Basic Information')}
                description={t('Set API key basic information')}
                icon={<KeyRound className='size-4' />}
                iconTone='info'
              />
              <FormField
                control={form.control}
                name='name'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Name')}</FormLabel>
                    <FormControl>
                      <Input {...field} placeholder={t('Enter a name')} />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />

              <FormField
                control={form.control}
                name='group'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Group')}</FormLabel>
                    <FormControl>
                      <ApiKeyGroupCombobox
                        options={groups}
                        value={field.value}
                        onValueChange={(group) => {
                          field.onChange(group)
                          if (group === 'auto') {
                            form.setValue('cross_group_retry', true, {
                              shouldDirty: true,
                            })
                            return
                          }
                          form.setValue('cross_group_retry', false, {
                            shouldDirty: true,
                          })
                        }}
                        placeholder={t('Select a group')}
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />

              {selectedGroup === 'auto' && (
                <FormField
                  control={form.control}
                  name='auto_groups'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Auto group order')}</FormLabel>
                      <FormDescription>
                        {t(
                          'Choose and order the groups this API key will try.'
                        )}
                      </FormDescription>
                      <FormControl>
                        <AutoGroupOrderEditor
                          value={field.value}
                          mode={autoGroupsMode}
                          options={groups}
                          globalOptions={globalAutoGroupOptions}
                          maxCount={maxAutoGroups}
                          onChange={(value) => {
                            form.setValue('auto_groups_mode', value.mode, {
                              shouldDirty: true,
                              shouldValidate: false,
                            })
                            form.setValue(
                              'auto_groups',
                              value.groups.slice(0, maxAutoGroups),
                              {
                                shouldDirty: true,
                                shouldValidate: true,
                              }
                            )
                          }}
                        />
                      </FormControl>
                      <FormMessage />
                    </FormItem>
                  )}
                />
              )}

              {selectedGroup === 'auto' && (
                <FormField
                  control={form.control}
                  name='cross_group_retry'
                  render={({ field }) => (
                    <FormItem className={sideDrawerSwitchItemClassName()}>
                      <div className='flex flex-col gap-0.5'>
                        <FormLabel className='text-sm'>
                          {t('Cross-group retry')}
                        </FormLabel>
                        <FormDescription className='line-clamp-2 text-xs sm:line-clamp-none'>
                          {t(
                            'When enabled, if channels in the current group fail, it will try channels in the next group in order.'
                          )}
                          <RelatedPolicyLink section='routing' />
                        </FormDescription>
                      </div>
                      <FormControl>
                        <Switch
                          checked={!!field.value}
                          onCheckedChange={field.onChange}
                        />
                      </FormControl>
                    </FormItem>
                  )}
                />
              )}

              <FormField
                control={form.control}
                name='expired_time'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Expiration Time')}</FormLabel>
                    <div className='grid gap-2 sm:grid-cols-[minmax(0,1fr)_auto] sm:items-center'>
                      <FormControl>
                        <DateTimePicker
                          value={field.value ?? undefined}
                          onChange={(date) => field.onChange(date ?? null)}
                          placeholder={t('Never expires')}
                          className='min-w-0 [&_input[type=time]]:w-24 sm:[&_input[type=time]]:w-32'
                        />
                      </FormControl>
                      <div className='grid grid-cols-4 gap-2 sm:flex'>
                        <Button
                          type='button'
                          variant='outline'
                          size='sm'
                          className='px-2 text-xs sm:px-3 sm:text-sm'
                          onClick={() => handleSetExpiry(0, 0, 0)}
                        >
                          {t('Never')}
                        </Button>
                        <Button
                          type='button'
                          variant='outline'
                          size='sm'
                          className='px-2 text-xs sm:px-3 sm:text-sm'
                          onClick={() => handleSetExpiry(1, 0, 0)}
                        >
                          {t('1 Month')}
                        </Button>
                        <Button
                          type='button'
                          variant='outline'
                          size='sm'
                          className='px-2 text-xs sm:px-3 sm:text-sm'
                          onClick={() => handleSetExpiry(0, 1, 0)}
                        >
                          {t('1 Day')}
                        </Button>
                        <Button
                          type='button'
                          variant='outline'
                          size='sm'
                          className='px-2 text-xs sm:px-3 sm:text-sm'
                          onClick={() => handleSetExpiry(0, 0, 1)}
                        >
                          {t('1 Hour')}
                        </Button>
                      </div>
                    </div>
                    <FormMessage />
                  </FormItem>
                )}
              />

              {!isUpdate && (
                <FormField
                  control={form.control}
                  name='tokenCount'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Quantity')}</FormLabel>
                      <FormControl>
                        <Input
                          {...field}
                          type='number'
                          min={1}
                          max={100}
                          step={1}
                          value={
                            Number.isNaN(field.value) ? '' : (field.value ?? '')
                          }
                          placeholder={t('Number of keys to create')}
                          onChange={(event) =>
                            field.onChange(event.target.valueAsNumber)
                          }
                        />
                      </FormControl>
                      <FormDescription>
                        {t(
                          'All keys in the batch share the same name and settings.'
                        )}
                      </FormDescription>
                      <FormMessage />
                    </FormItem>
                  )}
                />
              )}
            </SideDrawerSection>

            <SideDrawerSection>
              <SideDrawerSectionHeader
                title={t('Quota Settings')}
                description={t('Set quota amount and limits')}
                icon={<WalletCards className='size-4' />}
                iconTone='success'
              />
              {!unlimitedQuota && (
                <FormField
                  control={form.control}
                  name='remain_quota_dollars'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{quotaLabel}</FormLabel>
                      <FormControl>
                        <Input
                          {...field}
                          type='number'
                          step={tokensOnly ? 1 : 0.01}
                          placeholder={quotaPlaceholder}
                          onChange={(e) =>
                            field.onChange(
                              Number.parseFloat(e.target.value) || 0
                            )
                          }
                        />
                      </FormControl>
                      <FormDescription>
                        {tokensOnly
                          ? t('Enter the quota amount in tokens')
                          : t('Enter the quota amount in {{currency}}', {
                              currency: currencyLabel,
                            })}
                      </FormDescription>
                      <FormMessage />
                    </FormItem>
                  )}
                />
              )}

              <FormField
                control={form.control}
                name='unlimited_quota'
                render={({ field }) => (
                  <FormItem className={sideDrawerSwitchItemClassName()}>
                    <div className='flex flex-col gap-0.5'>
                      <FormLabel className='text-sm'>
                        {t('Unlimited Quota')}
                      </FormLabel>
                      <FormDescription className='text-xs'>
                        {t('Enable unlimited quota for this API key')}
                      </FormDescription>
                    </div>
                    <FormControl>
                      <Switch
                        checked={field.value}
                        onCheckedChange={field.onChange}
                      />
                    </FormControl>
                  </FormItem>
                )}
              />
            </SideDrawerSection>

            {open && (
              <ApiKeyRedactionSection open={open}>
                {policy?.conflict && (
                  <div
                    role='alert'
                    className='flex flex-col items-start gap-2 text-sm'
                  >
                    <p>{t('Redaction policy changed. Your draft was kept.')}</p>
                    {policy.conflict === true ? (
                      <Button
                        type='button'
                        variant='outline'
                        disabled={reviewingPolicy}
                        onClick={() => void reviewLatestPolicy()}
                      >
                        {t('Review latest policy')}
                      </Button>
                    ) : (
                      <>
                        <p>
                          {policy.conflict.redaction_enabled
                            ? t('Redaction enabled')
                            : t('Redaction disabled')}
                        </p>
                        <pre className='max-h-48 max-w-full overflow-auto rounded border p-2 break-all whitespace-pre-wrap'>
                          {JSON.stringify(
                            policy.conflict.redaction_config ?? {},
                            null,
                            2
                          )}
                        </pre>
                        <Button
                          type='button'
                          variant='outline'
                          onClick={() => {
                            const latest = policy.conflict
                            if (latest && latest !== true) {
                              setPolicyState({
                                target: formTarget,
                                revision: latest.redaction_revision,
                              })
                            }
                          }}
                        >
                          {t('Keep my redaction draft')}
                        </Button>
                      </>
                    )}
                  </div>
                )}
              </ApiKeyRedactionSection>
            )}
            {userHookGuardrails?.available && (
              <ApiKeyGatewayHook
                open={open}
                hooks={userHooks}
                scriptId={form.watch('hook_user_script_id') ?? 0}
                enabled={form.watch('hook_user_script_enabled') ?? false}
                onScriptChange={(id) => {
                  form.setValue('hook_user_script_id', id, {
                    shouldDirty: true,
                  })
                  if (id === 0) {
                    form.setValue('hook_user_script_enabled', false, {
                      shouldDirty: true,
                    })
                  }
                }}
                onEnabledChange={(enabled) =>
                  form.setValue('hook_user_script_enabled', enabled, {
                    shouldDirty: true,
                  })
                }
              />
            )}
            <Collapsible open={advancedOpen} onOpenChange={setAdvancedOpen}>
              <SideDrawerSection>
                <CollapsibleTrigger
                  render={
                    <button
                      type='button'
                      className='hover:bg-muted/40 flex w-full items-center gap-3 rounded-md py-1.5 text-left transition-colors'
                    />
                  }
                >
                  <SideDrawerSectionHeader
                    className='flex-1'
                    title={t('Advanced Settings')}
                    description={t('API access limits')}
                    icon={<Settings2 className='size-4' />}
                  />
                  <ChevronDown
                    className={cn(
                      'text-muted-foreground size-4 shrink-0 transition-transform',
                      advancedOpen && 'rotate-180'
                    )}
                  />
                </CollapsibleTrigger>
                <CollapsibleContent>
                  <div className='flex flex-col gap-4 pt-2'>
                    <FormField
                      control={form.control}
                      name='safeguard_classifier'
                      render={({ field }) => (
                        <FormItem
                          role='group'
                          aria-label={t('Safety classifier')}
                          className={sideDrawerSwitchItemClassName()}
                        >
                          <div className='flex flex-col gap-0.5'>
                            <FormLabel className='text-sm'>
                              {t('Safety classifier')}
                            </FormLabel>
                            <FormDescription className='text-xs'>
                              {t('Checks tool calls')}
                            </FormDescription>
                          </div>
                          <FormControl>
                            <Switch
                              checked={field.value}
                              onCheckedChange={field.onChange}
                            />
                          </FormControl>
                        </FormItem>
                      )}
                    />

                    <FormField
                      control={form.control}
                      name='allow_ips'
                      render={({ field }) => (
                        <FormItem>
                          <FormLabel>
                            {t('IP Whitelist (supports CIDR)')}
                          </FormLabel>
                          <FormControl>
                            <Textarea
                              {...field}
                              className='min-h-20 resize-none'
                              placeholder={t(
                                'One IP per line (empty for no restriction)'
                              )}
                              rows={3}
                            />
                          </FormControl>
                          <FormDescription>
                            {t(
                              'Do not over-trust this feature. IP may be spoofed. Please use with nginx, CDN and other gateways.'
                            )}
                          </FormDescription>
                          <FormMessage />
                        </FormItem>
                      )}
                    />

                    <FormField
                      control={form.control}
                      name='allow_user_quota_query'
                      render={({ field }) => (
                        <FormItem className={sideDrawerSwitchItemClassName()}>
                          <div className='flex flex-col gap-0.5'>
                            <FormLabel className='text-sm'>
                              {t('Allow querying user quota')}
                            </FormLabel>
                            <FormDescription className='text-xs'>
                              {t(
                                "When enabled, this API key can be used to check your account's remaining and used quota."
                              )}
                            </FormDescription>
                          </div>
                          <FormControl>
                            <Switch
                              checked={field.value}
                              onCheckedChange={field.onChange}
                            />
                          </FormControl>
                        </FormItem>
                      )}
                    />
                    <FormField
                      control={form.control}
                      name='model_limits'
                      render={({ field }) => (
                        <ApiKeyAccessLimits
                          models={models}
                          value={field.value}
                          safeguardEnabled={form.watch('safeguard_classifier')}
                          onChange={field.onChange}
                        />
                      )}
                    />
                  </div>
                </CollapsibleContent>
              </SideDrawerSection>
            </Collapsible>
          </form>
        </Form>
        <div role='status' className={cn(createUnconfirmed && 'px-6 text-sm')}>
          {createUnconfirmed &&
            t(
              'Creation could not be confirmed. Check the key list before submitting again.'
            )}
        </div>
        <SheetFooter className={sideDrawerFooterClassName()}>
          <SheetClose
            render={
              <Button
                type='button'
                variant='outline'
                disabled={isSubmitting}
                className='w-full sm:w-auto'
              />
            }
          >
            {t('Close')}
          </SheetClose>
          <Button
            type='submit'
            form={formId}
            disabled={
              !isFormInitialized ||
              isSubmitting ||
              !!policy?.conflict ||
              createUnconfirmed
            }
            className='w-full sm:w-auto'
          >
            {isSubmitting ? t('Saving...') : t('Save changes')}
          </Button>
        </SheetFooter>
      </SheetContent>
    </Sheet>
  )
}

type ApiKeyAccessLimitsProps = {
  models: string[]
  value: string[]
  safeguardEnabled: boolean
  onChange: (value: string[]) => void
}

function ApiKeyAccessLimits(props: ApiKeyAccessLimitsProps) {
  const { t } = useTranslation()
  const id = useId()
  const tools = [
    { value: 'tools-search', label: t('Web search') },
    {
      value: 'tools-fetch',
      label: t('keys.toolPermissions.fetch', {
        defaultValue: 'Fetch web pages',
      }),
    },
    ...(props.safeguardEnabled
      ? [{ value: 'tools-safeguard', label: t('Safety classifier') }]
      : []),
  ]
  const toolValues = new Set(tools.map((tool) => tool.value))
  const selected = new Set(props.value)

  function changeModels(models: string[]): void {
    const nextModels = new Set(models)
    props.onChange([
      ...props.value.filter(
        (value) => toolValues.has(value) || nextModels.has(value)
      ),
      ...models.filter((model) => !selected.has(model)),
    ])
  }

  return (
    <>
      <FormItem>
        <FormLabel>{t('Model Limits')}</FormLabel>
        <FormControl>
          <MultiSelect
            options={props.models
              .filter((model) => !toolValues.has(model))
              .map((model) => ({ label: model, value: model }))}
            selected={props.value.filter((value) => !toolValues.has(value))}
            onChange={changeModels}
            placeholder={t('Select models')}
          />
        </FormControl>
        <FormMessage />
      </FormItem>
      <FieldSet aria-describedby={`${id}-status`} className='gap-2'>
        <FieldLegend variant='label'>
          {t('keys.toolPermissions.title', {
            defaultValue: 'Tool permissions',
          })}
        </FieldLegend>
        <FieldGroup className='gap-2'>
          {tools.map((tool) => {
            const checkboxId = `${id}-${tool.value}`
            return (
              <Field key={tool.value} orientation='horizontal'>
                <Checkbox
                  id={checkboxId}
                  name='model_limits'
                  value={tool.value}
                  nativeButton
                  render={<button type='button' />}
                  checked={selected.has(tool.value)}
                  onCheckedChange={(checked) => {
                    if (checked === selected.has(tool.value)) return
                    props.onChange(
                      checked
                        ? [...props.value, tool.value]
                        : props.value.filter((value) => value !== tool.value)
                    )
                  }}
                />
                <FieldLabel htmlFor={checkboxId}>{tool.label}</FieldLabel>
              </Field>
            )
          })}
        </FieldGroup>
        <FieldDescription id={`${id}-status`} role='status'>
          {props.value.length === 0
            ? t('keys.accessLimits.unrestricted', {
                defaultValue:
                  'No limits: this key can use any available models and tools.',
              })
            : t('keys.accessLimits.restricted', {
                defaultValue:
                  'This key can use only the selected models and tools.',
              })}
        </FieldDescription>
      </FieldSet>
    </>
  )
}
