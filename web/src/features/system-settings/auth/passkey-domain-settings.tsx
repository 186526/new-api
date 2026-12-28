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
import { useId, useState } from 'react'
import { useFormContext, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import {
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { Textarea } from '@/components/ui/textarea'
import { statusQueryOptions } from '@/lib/status-query'
import { cn } from '@/lib/utils'

import { SettingsControlGroup } from '../components/settings-form-layout'
import type {
  PasskeyFormInput,
  PasskeyFormValues,
  PasskeySectionProps,
} from './passkey-form'

export function PasskeyDomainSettings(
  props: PasskeySectionProps & { isSaving: boolean }
) {
  const { t } = useTranslation()
  const form = useFormContext<PasskeyFormInput, unknown, PasskeyFormValues>()
  const domainGroupTitleId = useId()
  const [domainHelpOpen, setDomainHelpOpen] = useState(false)
  const {
    data: status,
    isError: statusError,
    isFetching: statusLoading,
  } = useQuery({
    ...statusQueryOptions,
    refetchOnMount: 'always',
  })
  const rpId = useWatch({ control: form.control, name: 'passkey.rp_id' })
  const currentHostname = window.location.hostname
  const currentOrigin = window.location.origin
  const canUseCurrentSite =
    (window.location.protocol === 'https:' ||
      (window.location.protocol === 'http:' &&
        currentHostname === 'localhost')) &&
    currentHostname !== '' &&
    !currentHostname.includes(':') &&
    !/^\d+\.\d+\.\d+\.\d+$/.test(currentHostname)
  const serverRPID =
    typeof status?.passkey_rp_id === 'string' ? status.passkey_rp_id.trim() : ''
  const existingRPID = props.defaultValues['passkey.rp_id'].trim() || serverRPID
  const suggestedRPID = existingRPID || currentHostname
  const previewRPID = (rpId.trim() || serverRPID).toLowerCase()
  const domainMismatch =
    previewRPID !== '' &&
    currentHostname !== previewRPID &&
    !currentHostname.endsWith(`.${previewRPID}`)
  const hasDomainWarning = previewRPID === '' || domainMismatch
  return (
    <SettingsControlGroup
      role='group'
      aria-labelledby={domainGroupTitleId}
      className='grid items-start gap-4 space-y-0 p-4 lg:grid-cols-2'
    >
      <h4 id={domainGroupTitleId} className='text-sm font-medium lg:col-span-2'>
        {t('Passkey domains')}
      </h4>
      <Alert
        role='status'
        className={cn(
          'lg:col-span-2',
          hasDomainWarning
            ? 'border-warning/40 bg-warning/10 text-amber-800 dark:text-amber-200'
            : 'border-info/30 bg-info/10 text-info'
        )}
      >
        <AlertDescription className='flex flex-wrap items-center gap-x-2 gap-y-1 text-inherit'>
          <span>
            {previewRPID === '' &&
              t('Set the website where users will use their Passkeys.')}
            {domainMismatch &&
              t(
                'This domain does not match the current website. Passkeys may not work here.'
              )}
            {!hasDomainWarning &&
              t(
                'New Passkeys use the primary domain. Compatible domains keep existing Passkeys working.'
              )}
          </span>
          <Dialog
            open={domainHelpOpen}
            onOpenChange={setDomainHelpOpen}
            title={t('How to set up Passkey domains')}
            description={t(
              'New Passkeys use the primary domain. Compatible domains keep existing Passkeys working.'
            )}
            contentClassName='sm:max-w-lg'
            bodyClassName='space-y-3 text-sm break-words'
            trigger={
              <Button
                type='button'
                variant='link'
                size='sm'
                className='h-auto p-0 font-semibold text-inherit underline underline-offset-4'
              >
                {t('Why set this?')}
              </Button>
            }
            footer={
              <>
                <Button
                  type='button'
                  variant='outline'
                  onClick={() => setDomainHelpOpen(false)}
                >
                  {t('Close')}
                </Button>
                <Button
                  type='button'
                  disabled={
                    !canUseCurrentSite || statusLoading || props.isSaving
                  }
                  onClick={() => {
                    form.setValue('passkey.rp_id', suggestedRPID, {
                      shouldDirty: true,
                    })
                    if (!form.getValues('passkey.origins').trim()) {
                      form.setValue('passkey.origins', currentOrigin, {
                        shouldDirty: true,
                      })
                    }
                    setDomainHelpOpen(false)
                  }}
                >
                  {existingRPID
                    ? t('Keep existing domain')
                    : t('Fill in this website')}
                </Button>
              </>
            }
          >
            <dl className='grid gap-4'>
              <div>
                <dt className='font-medium'>{t('Primary Passkey domain')}</dt>
                <dd className='text-muted-foreground mt-1'>
                  {t(
                    'New Passkeys use this domain. Enter a domain without https://, a port or a path. An empty field uses the system website address.'
                  )}
                </dd>
              </div>
              <div>
                <dt className='font-medium'>
                  {t('Compatible Passkey domains')}
                </dt>
                <dd className='text-muted-foreground mt-1'>
                  {t(
                    'Keep the domains used by existing Passkeys, one per line. If the primary domain changed from www.example.com to example.com, enter www.example.com here.'
                  )}
                </dd>
              </div>
            </dl>
            <div className='bg-muted space-y-2 rounded-lg p-3 break-all'>
              <p>
                {t('Current site: {{origin}}', {
                  origin: currentOrigin,
                })}
              </p>
              {!existingRPID && (
                <p className='font-medium'>
                  {t('For this website, you can enter: {{domain}}', {
                    domain: currentHostname,
                  })}
                </p>
              )}
              {serverRPID && !statusError && (
                <p className='text-muted-foreground'>
                  {t('The system currently uses: {{domain}}', {
                    domain: serverRPID,
                  })}
                </p>
              )}
            </div>
            {statusError && (
              <p>
                {t(
                  'The current setting could not be loaded. You can still enter the website domain yourself.'
                )}
              </p>
            )}
            <p>
              {t(
                'A Passkey created for www.example.com cannot be used on example.com. Keep the old website available so users can still verify there.'
              )}
            </p>
            <p>
              {t(
                'When the primary domain changes, the previous domain is automatically kept in the compatible domains list.'
              )}
            </p>
            {!canUseCurrentSite && (
              <p>
                {t(
                  'Use an HTTPS domain (or localhost for development) to configure Passkey.'
                )}
              </p>
            )}
            <p className='text-muted-foreground'>
              {t(
                'Review the compatible domains and allowed websites, then save changes on the settings page.'
              )}
            </p>
          </Dialog>
        </AlertDescription>
      </Alert>
      <FormField
        control={form.control}
        name='passkey.rp_id'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Primary Passkey domain')}</FormLabel>
            <FormControl>
              <Input
                className={cn(
                  hasDomainWarning &&
                    'border-amber-500 focus-visible:border-amber-500 focus-visible:ring-amber-500/20 dark:border-amber-400 dark:focus-visible:border-amber-400'
                )}
                placeholder={t('e.g. example.com')}
                value={field.value ?? ''}
                onChange={(event) => field.onChange(event.target.value)}
                name={field.name}
                onBlur={field.onBlur}
                ref={field.ref}
              />
            </FormControl>
            <FormDescription aria-live='polite'>
              {t(
                'Enter a domain such as example.com or localhost, without a protocol, port or path. Put addresses with ports in Allowed Passkey websites.'
              )}{' '}
              {hasDomainWarning && (
                <span className='sr-only'>
                  {previewRPID === '' &&
                    t('Set the website where users will use their Passkeys.')}
                  {domainMismatch &&
                    t(
                      'This domain does not match the current website. Passkeys may not work here.'
                    )}
                </span>
              )}
              {!hasDomainWarning && rpId.trim() === '' && (
                <span className='mt-1 block'>
                  {t('The system currently uses: {{domain}}', {
                    domain: serverRPID,
                  })}
                </span>
              )}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />

      <FormField
        control={form.control}
        name='passkey.legacy_rp_ids'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Compatible Passkey domains')}</FormLabel>
            <FormControl>
              <Textarea rows={3} placeholder='www.example.com' {...field} />
            </FormControl>
            <FormDescription>
              {t(
                'Enter previous domains, one per line, without a protocol, port or path. Different ports on the same domain do not need compatible domains.'
              )}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />
    </SettingsControlGroup>
  )
}
