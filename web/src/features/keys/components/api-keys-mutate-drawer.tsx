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
import { ChevronDown, Settings2, WalletCards } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import {
  SideDrawerSection,
  SideDrawerSectionHeader,
  sideDrawerContentClassName,
  sideDrawerFooterClassName,
  sideDrawerFormClassName,
  sideDrawerHeaderClassName,
  sideDrawerSwitchItemClassName,
} from '@/components/drawer-layout'
import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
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
import { cn } from '@/lib/utils'

import { ApiKeyAccessLimits } from './api-key-access-limits'
import { ApiKeyBasics } from './api-key-basics'
import { ApiKeyGatewayHook } from './api-key-gateway-hook'
import { ApiKeyRedactionSection } from './api-key-redaction-section'
import { useApiKeyEditor } from './use-api-key-editor'

export function ApiKeysMutateDrawer(
  input: Parameters<typeof useApiKeyEditor>[0]
) {
  const { t } = useTranslation()
  const editor = useApiKeyEditor(input)
  const {
    open,
    submitting,
    onOpenChange,
    isUpdate,
    form,
    formId,
    onSubmit,
    onInvalid,
    isFormInitialized,
    isSubmitting,
    unlimitedQuota,
    quotaLabel,
    tokensOnly,
    quotaPlaceholder,
    currencyLabel,
    policy,
    reviewingPolicy,
    reviewLatestPolicy,
    setPolicyState,
    formTarget,
    userHookGuardrails,
    userHooks,
    advancedOpen,
    setAdvancedOpen,
    models,
    createUnconfirmed,
  } = editor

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
            <ApiKeyBasics editor={editor} />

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
                onEnabledChange={(enabled) => {
                  form.setValue('hook_user_script_enabled', enabled, {
                    shouldDirty: true,
                  })
                  if (!enabled) {
                    form.setValue('hook_user_script_id', 0, {
                      shouldDirty: true,
                    })
                  }
                }}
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
