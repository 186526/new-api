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
import { useEffect, useMemo, useRef, useState } from 'react'
import { useForm, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Alert, AlertDescription } from '@/components/ui/alert'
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
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import { getServerMessage } from '@/lib/server-error-message'
import { cn } from '@/lib/utils'

import {
  SettingsForm,
  SettingsSwitchContent,
  SettingsSwitchItem,
} from '../components/settings-form-layout'
import { SettingsPageFormActions } from '../components/settings-page-context'
import { SettingsSection } from '../components/settings-section'
import {
  useUpdateOption,
  useUpdatePasskeyDomains,
} from '../hooks/use-update-option'
import type { PasskeyDomainChange } from '../types'
import { PasskeyDomainSettings } from './passkey-domain-settings'
import {
  buildFormDefaults,
  type FlatPasskeyDefaults,
  normalizeFormValues,
  passkeyDomainKeys,
  type PasskeyFormInput,
  type PasskeyFormValues,
  passkeySchema,
  type PasskeySectionProps,
} from './passkey-form'

export function PasskeySection(props: PasskeySectionProps) {
  const { t } = useTranslation()

  const updateOption = useUpdateOption()
  const updateDomains = useUpdatePasskeyDomains()
  const isSaving = updateOption.isPending || updateDomains.isPending

  const [pendingDomainChange, setPendingDomainChange] = useState<{
    values: FlatPasskeyDefaults
    preview: PasskeyDomainChange
    notice?: string
  } | null>(null)

  const formDefaults = useMemo(
    () => buildFormDefaults(props.defaultValues),
    [props.defaultValues]
  )

  const form = useForm<PasskeyFormInput, unknown, PasskeyFormValues>({
    resolver: zodResolver(passkeySchema),
    defaultValues: formDefaults,
  })

  const origins = useWatch({ control: form.control, name: 'passkey.origins' })

  const currentOrigin = window.location.origin

  const currentOriginMissing =
    origins.trim() !== '' &&
    !origins.split(/[,\n]/).some((origin) => origin.trim() === currentOrigin)

  const baselineRef = useRef<FlatPasskeyDefaults>(props.defaultValues)
  const baselineSerializedRef = useRef<string>(
    JSON.stringify(props.defaultValues)
  )

  useEffect(() => {
    const serialized = JSON.stringify(props.defaultValues)
    if (serialized === baselineSerializedRef.current) return
    baselineRef.current = props.defaultValues
    baselineSerializedRef.current = serialized
    form.reset(buildFormDefaults(props.defaultValues))
  }, [props.defaultValues, form])

  const saveSettings = async (
    normalized: FlatPasskeyDefaults,
    preview?: PasskeyDomainChange
  ) => {
    const changedKeys = (
      Object.keys(normalized) as Array<keyof FlatPasskeyDefaults>
    ).filter(
      (key) => (normalized[key] ?? '') !== (baselineRef.current[key] ?? '')
    )
    if (changedKeys.length === 0) {
      toast.info(t('No changes to save'))
      return
    }
    const saved = { ...normalized }
    try {
      if (passkeyDomainKeys.some((key) => changedKeys.includes(key))) {
        const result = await updateDomains.mutateAsync({
          rp_id: normalized['passkey.rp_id'],
          legacy_rp_ids: normalized['passkey.legacy_rp_ids'] ?? '',
          origins: normalized['passkey.origins'],
          preview: false,
          removal_confirmation: preview?.removal_confirmation,
        })
        if (!result.success) {
          setPendingDomainChange({
            values: normalized,
            preview: result.data,
            notice: getServerMessage(result),
          })
          return
        }
        saved['passkey.rp_id'] = result.data.rp_id
        saved['passkey.legacy_rp_ids'] = result.data.legacy_rp_ids
        saved['passkey.origins'] = result.data.origins
        baselineRef.current = {
          ...baselineRef.current,
          'passkey.rp_id': saved['passkey.rp_id'],
          'passkey.legacy_rp_ids': saved['passkey.legacy_rp_ids'],
          'passkey.origins': saved['passkey.origins'],
        }
      }
      for (const key of changedKeys) {
        if (passkeyDomainKeys.some((domainKey) => domainKey === key)) continue
        await updateOption.mutateAsync({ key, value: normalized[key] ?? '' })
      }
    } catch {
      // The mutation reports the error once. Keep the draft available for retry.
      return
    }
    baselineRef.current = saved
    baselineSerializedRef.current = JSON.stringify(saved)
    form.reset(buildFormDefaults(saved))
    setPendingDomainChange(null)
  }

  const onSubmit = async (values: PasskeyFormValues) => {
    const normalized = normalizeFormValues(values)
    const changesDomains = passkeyDomainKeys.some(
      (key) => (normalized[key] ?? '') !== (baselineRef.current[key] ?? '')
    )
    if (!changesDomains) {
      await saveSettings(normalized)
      return
    }
    try {
      const result = await updateDomains.mutateAsync({
        rp_id: normalized['passkey.rp_id'],
        legacy_rp_ids: normalized['passkey.legacy_rp_ids'] ?? '',
        origins: normalized['passkey.origins'],
        preview: true,
      })
      const preview = result.data
      const clearsPrimary =
        baselineRef.current['passkey.rp_id'].trim() !== '' &&
        normalized['passkey.rp_id'].trim() === ''
      if (
        preview.previous_rp_id !== preview.effective_rp_id ||
        clearsPrimary ||
        preview.removed_rp_ids.length > 0 ||
        preview.confirmation_required
      ) {
        setPendingDomainChange({ values: normalized, preview })
        return
      }
      await saveSettings(normalized, preview)
    } catch {
      // Preview failures are reported by the mutation and never write settings.
    }
  }

  const removedDomains = pendingDomainChange?.preview.removed_rp_ids ?? []

  return (
    <SettingsSection title={t('Passkey Authentication')}>
      <Form {...form}>
        <SettingsForm onSubmit={form.handleSubmit(onSubmit)}>
          <SettingsPageFormActions
            onSave={form.handleSubmit(onSubmit)}
            isSaving={isSaving}
          />
          <FormField
            control={form.control}
            name='passkey.enabled'
            render={({ field }) => (
              <SettingsSwitchItem>
                <SettingsSwitchContent>
                  <FormLabel>{t('Enable Passkey')}</FormLabel>
                  <FormDescription>
                    {t(
                      'Allow users to register and sign in with Passkey (WebAuthn)'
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
            name='passkey.rp_display_name'
            render={({ field }) => (
              <FormItem data-settings-form-span='full' className='max-w-xl'>
                <FormLabel>{t('Passkey display name')}</FormLabel>
                <FormControl>
                  <Input
                    placeholder={t('e.g. New API Console')}
                    value={field.value ?? ''}
                    onChange={(event) => field.onChange(event.target.value)}
                    name={field.name}
                    onBlur={field.onBlur}
                    ref={field.ref}
                  />
                </FormControl>
                <FormDescription>
                  {t(
                    'Human-readable name shown to users during Passkey prompts.'
                  )}
                </FormDescription>
                <FormMessage />
              </FormItem>
            )}
          />

          <PasskeyDomainSettings
            defaultValues={props.defaultValues}
            isSaving={isSaving}
          />

          <FormField
            control={form.control}
            name='passkey.user_verification'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('User Verification')}</FormLabel>
                <FormControl>
                  <Select
                    items={[
                      { value: 'required', label: t('Required') },
                      { value: 'preferred', label: t('Recommended') },
                      { value: 'discouraged', label: t('Discouraged') },
                    ]}
                    value={field.value}
                    onValueChange={field.onChange}
                  >
                    <SelectTrigger>
                      <SelectValue placeholder={t('Select requirement')} />
                    </SelectTrigger>
                    <SelectContent alignItemWithTrigger={false}>
                      <SelectGroup>
                        <SelectItem value='required'>
                          {t('Required')}
                        </SelectItem>
                        <SelectItem value='preferred'>
                          {t('Recommended')}
                        </SelectItem>
                        <SelectItem value='discouraged'>
                          {t('Discouraged')}
                        </SelectItem>
                      </SelectGroup>
                    </SelectContent>
                  </Select>
                </FormControl>
                <FormDescription>
                  {t(
                    'Controls whether user verification (biometrics/PIN) is required during Passkey flows.'
                  )}
                </FormDescription>
                <FormMessage />
              </FormItem>
            )}
          />

          <FormField
            control={form.control}
            name='passkey.attachment_preference'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Device Type Preference')}</FormLabel>
                <FormControl>
                  <Select
                    items={[
                      { value: 'none', label: t('Unlimited') },
                      { value: 'platform', label: t('Built-in Device') },
                      { value: 'cross-platform', label: t('External Device') },
                    ]}
                    value={field.value}
                    onValueChange={field.onChange}
                  >
                    <SelectTrigger>
                      <SelectValue placeholder={t('No preference')} />
                    </SelectTrigger>
                    <SelectContent alignItemWithTrigger={false}>
                      <SelectGroup>
                        <SelectItem value='none'>{t('Unlimited')}</SelectItem>
                        <SelectItem value='platform'>
                          {t('Built-in Device')}
                        </SelectItem>
                        <SelectItem value='cross-platform'>
                          {t('External Device')}
                        </SelectItem>
                      </SelectGroup>
                    </SelectContent>
                  </Select>
                </FormControl>
                <FormDescription>
                  {t(
                    'Built-in: phone fingerprint/face, or Windows Hello; External: USB security key'
                  )}
                </FormDescription>
                <FormMessage />
              </FormItem>
            )}
          />

          <FormField
            control={form.control}
            name='passkey.allow_insecure_origin'
            render={({ field }) => (
              <SettingsSwitchItem>
                <SettingsSwitchContent>
                  <FormLabel>{t('Allow Insecure Origins')}</FormLabel>
                  <FormDescription>
                    {t(
                      'Permit Passkey registration on non-HTTPS origins (only recommended for development)'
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
            name='passkey.origins'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Allowed Passkey websites')}</FormLabel>
                <FormControl>
                  <Textarea
                    rows={4}
                    placeholder={currentOrigin}
                    value={field.value ?? ''}
                    onChange={(event) => field.onChange(event.target.value)}
                    name={field.name}
                    onBlur={field.onBlur}
                    ref={field.ref}
                  />
                </FormControl>
                <FormDescription
                  aria-live='polite'
                  className={cn(
                    currentOriginMissing && 'text-amber-700 dark:text-amber-400'
                  )}
                >
                  {currentOriginMissing
                    ? t(
                        'This list does not include the current website. Add {{origin}} if users sign in here.',
                        { origin: currentOrigin }
                      )
                    : t(
                        'Enter one website address per line, such as https://example.com. Do not include a page path.'
                      )}
                </FormDescription>
                <FormMessage />
              </FormItem>
            )}
          />
        </SettingsForm>
      </Form>
      <ConfirmDialog
        open={pendingDomainChange !== null}
        onOpenChange={(open) => {
          if (!open && !isSaving) setPendingDomainChange(null)
        }}
        title={
          removedDomains.length
            ? t('Remove compatible Passkey domains?')
            : t('Change the Passkey domain?')
        }
        desc={
          removedDomains.length
            ? t(
                'Passkeys for removed domains will stop working. Confirm only if affected users can sign in another way.'
              )
            : t(
                'New Passkeys will use the new primary domain. The previous domain will be kept so existing Passkeys can still verify.'
              )
        }
        confirmText={
          removedDomains.length ? t('Remove domains') : t('Change domain')
        }
        destructive={removedDomains.length > 0}
        isLoading={isSaving}
        handleConfirm={() => {
          if (pendingDomainChange) {
            void saveSettings(
              pendingDomainChange.values,
              pendingDomainChange.preview
            )
          }
        }}
      >
        <div className='space-y-2 text-sm break-all'>
          {pendingDomainChange?.notice && (
            <Alert role='alert'>
              <AlertDescription>{pendingDomainChange.notice}</AlertDescription>
            </Alert>
          )}
          {removedDomains.length > 0 && pendingDomainChange && (
            <>
              <p>{removedDomains.join(', ')}</p>
              <p>
                {t('Passkeys known to use removed domains: {{amount}}', {
                  amount: pendingDomainChange.preview.affected_credentials,
                })}
              </p>
              <p>
                {t(
                  'Passkeys with an unknown domain that may be affected: {{amount}}',
                  { amount: pendingDomainChange.preview.unknown_credentials }
                )}
              </p>
            </>
          )}
          <p>
            {t('Current domain: {{domain}}', {
              domain:
                pendingDomainChange?.preview.previous_rp_id || t('Unknown'),
            })}
          </p>
          <p>
            {t('New domain: {{domain}}', {
              domain:
                pendingDomainChange?.preview.effective_rp_id ||
                t('Automatic from system website address'),
            })}
          </p>
        </div>
      </ConfirmDialog>
    </SettingsSection>
  )
}
