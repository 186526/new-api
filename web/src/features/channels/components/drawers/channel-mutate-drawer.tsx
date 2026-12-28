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
import { Loader2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import {
  sideDrawerContentClassName,
  sideDrawerFooterClassName,
  sideDrawerFormClassName,
} from '@/components/drawer-layout'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Form } from '@/components/ui/form'
import {
  Sheet,
  SheetClose,
  SheetContent,
  SheetFooter,
} from '@/components/ui/sheet'
import { cn } from '@/lib/utils'

import { ModelRedirectPanel } from '../model-redirect-panel'
import { ChannelDrawerDialogs } from './channel-drawer-dialogs'
import { ChannelDrawerForm } from './channel-drawer-form'
import { ChannelDrawerHeader } from './channel-drawer-header'
import { ChannelProviderPicker } from './channel-provider-picker'
import type { ChannelMutateDrawerProps } from './use-channel-draft'
import { useChannelEditor } from './use-channel-editor'

export function ChannelMutateDrawer(props: ChannelMutateDrawerProps) {
  const editor = useChannelEditor(props)

  const { t } = useTranslation()

  const {
    open,
    canEditSensitive,
    canBindTaskPlugin,
    channelFormRef,
    clipboardConnectionInfo,
    setClipboardConnectionInfo,
    isEditing,
    drawerSide,
    sensitiveLocked,
    providerTarget,
    setChoosingProvider,
    mappingDraftRequest,
    setMappingDraftRequest,
    setBatchMapping,
    redirectSyncModels,
    setRedirectSyncModels,
    redirectPanelPlacement,
    redirectPanelActive,
    showProviderPicker,
    form,
    formValues,
    channelData,
    taskPluginOptionsQuery,
  } = editor.draft
  const { applyConnectionInfo, isChannelDetailLoading, selectProvider } =
    editor.provider
  const { upstreamModelList, batchMappingSource } = editor.models
  const {
    handlePanelMappingChange,
    handlePanelMappingCommit,
    closeRedirectPanel,
  } = editor.mapping
  const { isSubmitting, onSubmit, onInvalid, handleOpenChange } =
    editor.submission
  const { mappingCount, modelOptions } = editor.modelOptions

  return (
    <>
      <Sheet open={open} onOpenChange={handleOpenChange}>
        <SheetContent
          side={drawerSide}
          className={sideDrawerContentClassName('sm:max-w-7xl')}
        >
          <ChannelDrawerHeader editor={editor} />

          {showProviderPicker && (
            <ChannelProviderPicker
              isCreating={!isEditing}
              plugins={taskPluginOptionsQuery.data ?? []}
              currentProvider={providerTarget}
              canBindPlugin={canBindTaskPlugin}
              loading={taskPluginOptionsQuery.isLoading}
              failed={taskPluginOptionsQuery.isError}
              disabled={isSubmitting || !canEditSensitive}
              onRetry={() => {
                void taskPluginOptionsQuery.refetch()
              }}
              onSelect={selectProvider}
            />
          )}

          {sensitiveLocked && (
            <Alert className='border-amber-200 bg-amber-50 text-amber-900 dark:border-amber-500/40 dark:bg-amber-500/10 dark:text-amber-50'>
              <AlertDescription>
                {t(
                  'Sensitive channel settings are read-only for your account.'
                )}{' '}
                {t(
                  'You can still edit non-sensitive operations fields such as models, groups, priority, and weight.'
                )}
              </AlertDescription>
            </Alert>
          )}

          {!isEditing && !showProviderPicker && clipboardConnectionInfo && (
            <Alert>
              <AlertDescription className='flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between'>
                <span>{t('Connection info detected in clipboard')}</span>
                <span className='flex shrink-0 gap-2'>
                  <Button
                    type='button'
                    size='sm'
                    onClick={() => applyConnectionInfo(clipboardConnectionInfo)}
                  >
                    {t('Fill in')}
                  </Button>
                  <Button
                    type='button'
                    variant='ghost'
                    size='sm'
                    onClick={() => setClipboardConnectionInfo(null)}
                  >
                    {t('Ignore')}
                  </Button>
                </span>
              </AlertDescription>
            </Alert>
          )}

          <Form {...form}>
            <form
              id='channel-form'
              ref={channelFormRef}
              onSubmit={form.handleSubmit(onSubmit, onInvalid)}
              className={sideDrawerFormClassName(
                cn(
                  'gap-5',
                  (!isEditing ||
                    (!isChannelDetailLoading && channelData?.data)) &&
                    'overflow-hidden',
                  showProviderPicker && 'hidden'
                )
              )}
              hidden={showProviderPicker}
            >
              <ChannelDrawerForm editor={editor} />
            </form>
          </Form>

          <SheetFooter className={sideDrawerFooterClassName()}>
            {showProviderPicker && providerTarget ? (
              <Button
                type='button'
                variant='outline'
                disabled={isSubmitting}
                onClick={() => setChoosingProvider(false)}
              >
                {t('Cancel')}
              </Button>
            ) : (
              <SheetClose
                render={<Button variant='outline' disabled={isSubmitting} />}
              >
                {t('Cancel')}
              </SheetClose>
            )}
            {!showProviderPicker && (
              <Button
                form='channel-form'
                type='submit'
                disabled={
                  isSubmitting ||
                  (!isEditing && !canEditSensitive) ||
                  (isEditing && !channelData?.data)
                }
              >
                {isSubmitting && (
                  <Loader2 className='mr-2 h-4 w-4 animate-spin' />
                )}
                {isEditing ? t('Update Channel') : t('Create Channel')}
              </Button>
            )}
          </SheetFooter>
          {redirectPanelActive && redirectPanelPlacement && (
            <ModelRedirectPanel
              defaultPosition={{
                x: redirectPanelPlacement.x,
                y: redirectPanelPlacement.y,
              }}
              width={redirectPanelPlacement.width}
              onClose={closeRedirectPanel}
              mappingCount={mappingCount}
              mappingValue={formValues.model_mapping || ''}
              onMappingChange={handlePanelMappingChange}
              onMappingCommit={handlePanelMappingCommit}
              onBatchAdd={() =>
                setBatchMapping({
                  source: batchMappingSource,
                })
              }
              syncModels={redirectSyncModels}
              onSyncModelsChange={setRedirectSyncModels}
              sourceModelOptions={modelOptions.map((option) => option.value)}
              targetModelOptions={[
                ...new Set([
                  ...upstreamModelList,
                  ...modelOptions.map((option) => option.value),
                ]),
              ]}
              draftRequest={mappingDraftRequest}
              onDraftRequestHandled={() => setMappingDraftRequest(null)}
              disabled={isSubmitting}
            />
          )}
        </SheetContent>
      </Sheet>

      <ChannelDrawerDialogs editor={editor} />
    </>
  )
}
