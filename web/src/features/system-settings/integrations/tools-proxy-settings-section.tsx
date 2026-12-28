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
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Database } from 'lucide-react'
import { useEffect, useId, useMemo, useRef, useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Button } from '@/components/ui/button'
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
import { Separator } from '@/components/ui/separator'
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
  SheetTrigger,
} from '@/components/ui/sheet'
import { Switch } from '@/components/ui/switch'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { ToolsApiContent } from '@/features/tools-api'
import { ProviderOrderEditor } from '@/features/tools-api/components/ProviderOrderEditor'
import { ToolsCache } from '@/features/tools-api/components/ToolsCache'
import { ToolsDiagnostics } from '@/features/tools-api/components/ToolsDiagnostics'
import { ToolsNavigation } from '@/features/tools-api/components/ToolsNavigation'
import { getProviderSummary, summaryKey } from '@/features/tools-api/lib/admin'

import {
  SettingsForm,
  SettingsFormGrid,
  SettingsSwitchContent,
  SettingsSwitchItem,
} from '../components/settings-form-layout'
import { SettingsPageFormActions } from '../components/settings-page-context'
import { SettingsSection } from '../components/settings-section'
import { useResetForm } from '../hooks/use-reset-form'
import { useSystemOptions } from '../hooks/use-system-options'
import { useUpdateOption } from '../hooks/use-update-option'
import { ToolsCacheSettings } from './tools-cache-settings'
import {
  buildFormDefaults,
  createToolsProxySchema,
  normalizeDefaults,
  normalizeFormValues,
  type FlatToolsProxySettings,
  type ToolsProxyFormValues,
  type ToolsProxySettingsSectionProps,
} from './tools-proxy-form'

export function ToolsProxySettingsSection({
  defaultValues,
}: ToolsProxySettingsSectionProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const updateOption = useUpdateOption()
  const [clearKeyOpen, setClearKeyOpen] = useState(false)
  const [advancedOpen, setAdvancedOpen] = useState(false)
  const [activeTab, setActiveTab] = useState<'default' | 'policies'>(() =>
    typeof window !== 'undefined' && window.location.hash === '#group-policies'
      ? 'policies'
      : 'default'
  )

  useEffect(() => {
    const syncHash = () => {
      if (window.location.hash === '#group-policies') {
        setActiveTab('policies')
      }
    }
    window.addEventListener('hashchange', syncHash)
    return () => window.removeEventListener('hashchange', syncHash)
  }, [])
  const orderTitleId = useId()

  const upstreamTitleId = useId()

  const baselineRef = useRef<FlatToolsProxySettings>(
    normalizeDefaults(defaultValues)
  )
  const baselineSerializedRef = useRef<string>(
    JSON.stringify(normalizeDefaults(defaultValues))
  )

  const options = useSystemOptions().data?.data
  const searchFallback = options?.find(
    ({ key }) => key === 'websearch_setting.fallback_enabled'
  )?.value
  const fetchLimit = options?.find(
    ({ key }) => key === 'websearch_setting.local_fetch_max_bytes'
  )?.value
  const formDefaults = useMemo(() => {
    const defaults = buildFormDefaults(defaultValues)
    defaults.websearch_setting.fallback_enabled =
      searchFallback === undefined ? undefined : searchFallback === 'true'
    defaults.websearch_setting.local_fetch_max_bytes =
      fetchLimit === undefined ? undefined : Number(fetchLimit)
    return defaults
  }, [defaultValues, searchFallback, fetchLimit])

  const directoryQuery = useQuery({
    queryKey: summaryKey,
    queryFn: getProviderSummary,
    meta: { errorToast: false },
  })
  const directory = directoryQuery.isError ? undefined : directoryQuery.data
  const toolsProxySchema = useMemo(
    () => createToolsProxySchema(t, directory),
    [t, directory]
  )

  const form = useForm<ToolsProxyFormValues>({
    resolver: zodResolver(toolsProxySchema),
    defaultValues: formDefaults,
  })

  const { isDirty, isSubmitting } = form.formState
  useResetForm(form, isDirty || isSubmitting ? undefined : formDefaults)

  useEffect(() => {
    const normalized = normalizeDefaults(defaultValues)
    const serialized = JSON.stringify(normalized)
    if (serialized === baselineSerializedRef.current) return
    baselineRef.current = normalized
    baselineSerializedRef.current = serialized
  }, [defaultValues])

  const exaKeyConfigured = defaultValues.ExaKeyConfigured === true
  const refreshProviderReadiness = () => {
    void queryClient.invalidateQueries({ queryKey: summaryKey })
  }

  const clearExaKey = async () => {
    if (!exaKeyConfigured || updateOption.isPending || isSubmitting) return

    try {
      await updateOption.mutateAsync({
        key: 'websearch_setting.exa_api_key',
        value: '',
      })
    } catch {
      return
    }

    form.resetField('websearch_setting.exa_api_key')
    refreshProviderReadiness()
    setClearKeyOpen(false)
  }

  const onSubmit = async (values: ToolsProxyFormValues) => {
    if (clearKeyOpen) return

    const normalized = normalizeFormValues(values)
    const fallback = values.websearch_setting.fallback_enabled
    const maxBytes = values.websearch_setting.local_fetch_max_bytes
    const saveFallback =
      searchFallback !== undefined &&
      fallback !== undefined &&
      fallback !== (searchFallback === 'true')
    const saveLimit =
      fetchLimit !== undefined &&
      maxBytes !== undefined &&
      maxBytes !== Number(fetchLimit)
    const updates = (
      Object.keys(normalized) as Array<keyof FlatToolsProxySettings>
    ).filter((key) => {
      if (
        key === 'websearch_setting.retry_attempts' ||
        key === 'websearch_setting.retry_base_delay_milliseconds'
      ) {
        return false
      }
      if (normalized[key] === baselineRef.current[key]) return false
      // An empty key field means "leave the stored key alone".
      if (key === 'websearch_setting.exa_api_key' && normalized[key] === '') {
        return false
      }
      return true
    })

    if (!updates.length && !saveFallback && !saveLimit) {
      toast.info(t('No changes to save'))
      return
    }

    if (saveFallback) {
      await updateOption.mutateAsync({
        key: 'websearch_setting.fallback_enabled',
        value: fallback,
      })
    }
    if (saveLimit) {
      await updateOption.mutateAsync({
        key: 'websearch_setting.local_fetch_max_bytes',
        value: maxBytes,
      })
    }

    for (const key of updates) {
      await updateOption.mutateAsync({
        key,
        value: normalized[key],
      })
      if (key === 'websearch_setting.exa_api_key') refreshProviderReadiness()
    }

    // The key field is write-only, so the baseline never holds a key: clearing
    // it here keeps a second entry of the same value from looking unchanged.
    const nextBaseline: FlatToolsProxySettings = {
      ...normalized,
      'websearch_setting.exa_api_key': '',
    }
    baselineRef.current = nextBaseline
    baselineSerializedRef.current = JSON.stringify(nextBaseline)
    form.reset({
      websearch_setting: { ...values.websearch_setting, exa_api_key: '' },
    })
  }

  return (
    <SettingsSection title={t('Tools Proxy')} className='gap-5'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <ToolsNavigation />
        <Sheet>
          <SheetTrigger
            render={<Button type='button' variant='outline' size='sm' />}
          >
            <Database className='mr-1.5 size-3.5' aria-hidden='true' />
            {t('Tool cache')}
          </SheetTrigger>
          <SheetContent className='overflow-y-auto sm:max-w-lg'>
            <SheetHeader>
              <SheetTitle>{t('Tool cache')}</SheetTitle>
              <SheetDescription>
                {t('Inspect or invalidate cached search and fetch answers.')}
              </SheetDescription>
            </SheetHeader>
            <div className='px-4 pb-4'>
              <ToolsCache />
            </div>
          </SheetContent>
        </Sheet>
      </div>
      <ToolsDiagnostics />
      <Tabs
        value={activeTab}
        onValueChange={(value) => setActiveTab(value as 'default' | 'policies')}
        className='gap-4'
      >
        <TabsList>
          <TabsTrigger value='default'>{t('Global defaults')}</TabsTrigger>
          <TabsTrigger value='policies'>{t('Group policies')}</TabsTrigger>
        </TabsList>

        <TabsContent value='default' className='mt-0'>
          <Form {...form}>
            <SettingsForm
              onSubmit={form.handleSubmit(onSubmit)}
              autoComplete='off'
            >
              <SettingsPageFormActions
                onSave={form.handleSubmit(onSubmit)}
                isSaving={updateOption.isPending}
                saveLabel='Save Tools Proxy settings'
              />

              <div
                role='group'
                aria-labelledby={orderTitleId}
                className='flex min-w-0 flex-col gap-4'
              >
                <h4 id={orderTitleId} className='font-medium'>
                  {t('Candidate order')}
                </h4>
                {directoryQuery.isError && (
                  <div className='flex flex-wrap items-center gap-2'>
                    <p role='status' className='text-muted-foreground text-sm'>
                      {t(
                        'Provider directory is unavailable. Existing selections are preserved.'
                      )}
                    </p>
                    <Button
                      type='button'
                      variant='outline'
                      size='sm'
                      disabled={directoryQuery.isFetching}
                      onClick={() => void directoryQuery.refetch()}
                    >
                      {t('Retry')}
                    </Button>
                  </div>
                )}
                <SettingsFormGrid>
                  <FormField
                    control={form.control}
                    name='websearch_setting.candidate_order'
                    render={({ field }) => (
                      <FormItem>
                        <FormLabel>{t('Provider order')}</FormLabel>
                        <FormControl>
                          <ProviderOrderEditor
                            value={field.value}
                            directory={directory}
                            onChange={field.onChange}
                            onBlur={field.onBlur}
                          />
                        </FormControl>
                        <FormDescription>
                          {t('Leave the list empty to use the built-in order.')}
                        </FormDescription>
                        <FormMessage />
                      </FormItem>
                    )}
                  />
                  <FormField
                    control={form.control}
                    name='websearch_setting.native_first'
                    render={({ field }) => (
                      <SettingsSwitchItem>
                        <SettingsSwitchContent>
                          <FormLabel>{t('Prefer native providers')}</FormLabel>
                          <FormDescription>
                            {t(
                              'Keep the provider whose upstream speaks the client contract ahead of the rest. Turn off to follow only the candidate order.'
                            )}
                          </FormDescription>
                        </SettingsSwitchContent>
                        <FormControl>
                          <Switch
                            checked={field.value}
                            onCheckedChange={field.onChange}
                          />
                        </FormControl>
                      </SettingsSwitchItem>
                    )}
                  />
                  <FormField
                    control={form.control}
                    name='websearch_setting.builtin_fallback_enabled'
                    render={({ field }) => (
                      <SettingsSwitchItem>
                        <SettingsSwitchContent>
                          <FormLabel>
                            {t('Enable built-in tool fallback')}
                          </FormLabel>
                          <FormDescription>
                            {t(
                              'Use configured Exa or local fetch when no eligible channel is available. Group policies still apply.'
                            )}
                          </FormDescription>
                        </SettingsSwitchContent>
                        <FormControl>
                          <Switch
                            name={field.name}
                            checked={field.value}
                            onCheckedChange={field.onChange}
                          />
                        </FormControl>
                      </SettingsSwitchItem>
                    )}
                  />
                </SettingsFormGrid>
              </div>

              <Separator />

              <ToolsCacheSettings
                advancedOpen={advancedOpen}
                setAdvancedOpen={setAdvancedOpen}
                supportsFallback={searchFallback !== undefined}
                supportsFetchLimit={fetchLimit !== undefined}
              />

              <Separator />

              <div
                role='group'
                aria-labelledby={upstreamTitleId}
                className='flex min-w-0 flex-col gap-4'
              >
                <h4 id={upstreamTitleId} className='font-medium'>
                  {t('Upstreams')}
                </h4>
                <SettingsFormGrid>
                  <FormField
                    control={form.control}
                    name='websearch_setting.exa_base_url'
                    render={({ field }) => (
                      <FormItem>
                        <FormLabel>{t('Exa base URL')}</FormLabel>
                        <FormControl>
                          <Input
                            type='url'
                            inputMode='url'
                            placeholder='https://api.exa.ai'
                            autoComplete='off'
                            {...field}
                            onChange={(event) =>
                              field.onChange(event.target.value)
                            }
                          />
                        </FormControl>
                        <FormDescription>
                          {t('Leave blank to use https://api.exa.ai.')}
                        </FormDescription>
                        <FormMessage />
                      </FormItem>
                    )}
                  />
                  <FormField
                    control={form.control}
                    name='websearch_setting.exa_api_key'
                    render={({ field }) => (
                      <FormItem>
                        <FormLabel>{t('Exa API key')}</FormLabel>
                        <FormControl>
                          <Input
                            type='password'
                            placeholder={t('Enter new key to update')}
                            autoComplete='new-password'
                            {...field}
                            onChange={(event) =>
                              field.onChange(event.target.value)
                            }
                          />
                        </FormControl>
                        <FormDescription>
                          {exaKeyConfigured
                            ? t(
                                'Configured. Leave blank to keep the current key.'
                              )
                            : t(
                                'Leave blank to let only channels bound to Exa use it.'
                              )}
                        </FormDescription>
                        <FormMessage />
                        {exaKeyConfigured && (
                          <Button
                            type='button'
                            variant='outline'
                            size='sm'
                            className='justify-self-start'
                            disabled={isSubmitting || updateOption.isPending}
                            onClick={() => setClearKeyOpen(true)}
                          >
                            {t('Clear Exa key')}
                          </Button>
                        )}
                      </FormItem>
                    )}
                  />
                  <div className='flex flex-col gap-2'>
                    <span className='text-sm leading-none font-medium'>
                      {t('Antigravity search model')}
                    </span>
                    <div className='bg-muted/30 text-muted-foreground flex h-9 items-center rounded-md border px-3 font-mono text-sm'>
                      gemini-3.5-flash-lite
                    </div>
                  </div>
                </SettingsFormGrid>
              </div>
            </SettingsForm>
          </Form>
          <ConfirmDialog
            open={clearKeyOpen}
            onOpenChange={(open) => {
              if (!updateOption.isPending) setClearKeyOpen(open)
            }}
            title={t('Clear Exa key?')}
            desc={t('Tools Proxy will stop using the stored Exa key.')}
            confirmText={t('Clear')}
            destructive
            isLoading={updateOption.isPending}
            disabled={!exaKeyConfigured || isSubmitting}
            handleConfirm={() => void clearExaKey()}
          />
        </TabsContent>

        <TabsContent value='policies' className='mt-0'>
          <div id='group-policies' className='min-w-0 scroll-mt-16'>
            <ToolsApiContent />
          </div>
        </TabsContent>
      </Tabs>
    </SettingsSection>
  )
}
