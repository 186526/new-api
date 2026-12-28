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
  ArrowRightLeft,
  PanelLeftOpen,
  Sparkles,
  Copy,
  FileText,
  Eraser,
  Route,
  Settings,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { MultiSelect } from '@/components/multi-select'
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
import { Separator } from '@/components/ui/separator'
import { Skeleton } from '@/components/ui/skeleton'
import { getServerErrorMessage } from '@/lib/server-error-message'

import {
  CHANNEL_TYPE_NEW_API,
  FIELD_DESCRIPTIONS,
  FIELD_PLACEHOLDERS,
  MODEL_FETCHABLE_TYPES,
} from '../../constants'
import { isToolModel } from '../../lib/websearch-setting'
import { ChannelPluginExtensions } from '../channel-plugin-extensions'
import { ChannelToolBadges } from '../channel-tool-badges'
import { UpstreamModelSelection } from '../upstream-model-selection'
import { formatModelNames } from './channel-field-styles'
import { ChannelToolFields } from './channel-tool-fields'
import { ChannelModelsSection } from './sections'
import type { ChannelEditor } from './use-channel-editor'

export function ChannelModelFields({ editor }: { editor: ChannelEditor }) {
  const { t } = useTranslation()

  const {
    canEditSensitive,
    canBindTaskPlugin,
    initialModelsRef,
    setModelConfiguration,
    isEditing,
    setConfigurationSection,
    setBatchMapping,
    redirectPanelOpen,
    viewportWide,
    showProviderPicker,
    form,
    currentType,
    isLoadingGroups,
    taskPluginOptionsQuery,
  } = editor.draft
  const { isBatchMode, canHavePluginExtensions, pluginExtensions } =
    editor.provider
  const {
    updateModels,
    previewModels,
    canDiscoverModels,
    discovery,
    handleFetchModels,
    handleFillRelatedModels,
    handleClearModels,
    handleCopyModels,
    handleAddPrefillGroup,
    handleModelsChange,
    taskPluginExtensionOptions,
    handleTaskExtendPluginKeysChange,
  } = editor.models
  const { openRedirectPanel, closeRedirectPanel, handleFetchedRedirect } =
    editor.mapping
  const {
    basicModels,
    prefillGroups,
    groupOptions,
    currentModelsArray,
    redirectModelList,
    redirectModelKeyList,
    modelMappingGuardrail,
    mappingCount,
    upstreamAliases,
    modelOptions,
  } = editor.modelOptions

  const modelsSection = (
    <div className='scroll-mt-4'>
      <ChannelModelsSection>
        <div className='space-y-5'>
          <div className='border-border/60 bg-muted/10 rounded-lg border p-4'>
            {currentType === CHANNEL_TYPE_NEW_API &&
              canBindTaskPlugin &&
              taskPluginOptionsQuery.isSuccess &&
              !showProviderPicker && (
                <FormField
                  control={form.control}
                  name='task_extend_plugin_keys'
                  render={({ field }) => (
                    <FormItem className='mb-4'>
                      <FormLabel>{t('Upstream task plugins')}</FormLabel>
                      <FormControl>
                        <MultiSelect
                          options={taskPluginExtensionOptions}
                          selected={field.value ?? []}
                          onChange={handleTaskExtendPluginKeysChange}
                          placeholder={t(
                            'Select the task plugins installed on the upstream gateway'
                          )}
                          maxVisibleChips={8}
                          disabled={!canEditSensitive}
                        />
                      </FormControl>
                      <FormDescription>
                        {t(
                          'This channel serves the models of every selected plugin. The upstream New API gateway must have the same plugins installed.'
                        )}
                      </FormDescription>
                      <FormMessage />
                    </FormItem>
                  )}
                />
              )}
            <FormField
              control={form.control}
              name='models'
              render={() => (
                <FormItem
                  role='group'
                  aria-label={t('Models')}
                  className='space-y-3'
                >
                  <div className='flex items-start justify-between gap-3'>
                    <div className='min-w-0 space-y-1'>
                      <FormLabel required>{t('Models')}</FormLabel>
                      <FormDescription>
                        {t(FIELD_DESCRIPTIONS.MODELS)}
                      </FormDescription>
                    </div>
                    <Button
                      type='button'
                      variant='outline'
                      size='sm'
                      onClick={() => setModelConfiguration({})}
                      disabled={
                        currentModelsArray.length === 0 &&
                        !pluginExtensions.some(
                          (plugin) => plugin.models.length > 0
                        )
                      }
                    >
                      <Settings className='mr-2 h-4 w-4' aria-hidden='true' />
                      {t('Configure Models')}
                    </Button>
                  </div>
                  <FormControl>
                    <MultiSelect
                      options={modelOptions}
                      selected={currentModelsArray.filter(
                        (model) => !isToolModel(model)
                      )}
                      onChange={handleModelsChange}
                      placeholder={t('Select models or add custom ones')}
                      allowCreate
                      createLabel='Add custom model "{{value}}"'
                      maxVisibleChips={8}
                      copyChipOnClick
                    />
                  </FormControl>
                  <div className='flex flex-wrap gap-1 empty:hidden'>
                    <ChannelToolBadges models={currentModelsArray} />
                  </div>
                  <div className='text-muted-foreground flex flex-wrap items-center gap-x-2 gap-y-1 text-xs'>
                    <Route className='size-3.5 shrink-0' aria-hidden='true' />
                    {mappingCount > 0 && (
                      <span>
                        {t('{{count}} model(s) redirected', {
                          count: mappingCount,
                        })}
                      </span>
                    )}
                    <Button
                      type='button'
                      variant='link'
                      size='sm'
                      className='h-auto p-0 text-xs'
                      onClick={() => setConfigurationSection('routing')}
                    >
                      {mappingCount > 0
                        ? t('Edit mapping')
                        : t('Set up model redirects')}
                    </Button>
                  </div>
                  {canBindTaskPlugin &&
                    canHavePluginExtensions &&
                    !showProviderPicker && (
                      <>
                        {taskPluginOptionsQuery.isLoading && (
                          <LoadingState
                            inline
                            message={t('Loading plugins...')}
                          />
                        )}
                        {taskPluginOptionsQuery.isError && (
                          <ErrorState
                            className='min-h-0 p-3'
                            title={t('Failed to load plugins')}
                            onRetry={() => {
                              void taskPluginOptionsQuery.refetch()
                            }}
                          />
                        )}
                        <ChannelPluginExtensions
                          plugins={pluginExtensions}
                          selected={currentModelsArray.filter(
                            (model) => !isToolModel(model)
                          )}
                          onConfigure={(pluginKey) =>
                            setModelConfiguration({ pluginKey })
                          }
                        />
                      </>
                    )}
                  {modelMappingGuardrail.exposedTargetModels.length > 0 && (
                    <Alert className='border-amber-200 bg-amber-50 text-amber-900 dark:border-amber-500/40 dark:bg-amber-500/10 dark:text-amber-50'>
                      <AlertDescription className='flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between'>
                        <span>
                          {t('The mapped upstream model(s)')}{' '}
                          {formatModelNames(
                            modelMappingGuardrail.exposedTargetModels
                          )}{' '}
                          {t(
                            'are also listed here. Remove them from Models to keep the `/v1/models` response user-friendly and hide vendor-specific names.'
                          )}
                        </span>
                        <div className='flex shrink-0 flex-wrap gap-2'>
                          <Button
                            type='button'
                            variant='outline'
                            size='sm'
                            onClick={() => {
                              const hiddenTargets = new Set(
                                modelMappingGuardrail.exposedTargetModels
                              )
                              updateModels(
                                currentModelsArray.filter(
                                  (model) => !hiddenTargets.has(model)
                                )
                              )
                            }}
                          >
                            {t('Remove mapped targets')}
                          </Button>
                          <Button
                            type='button'
                            variant='ghost'
                            size='sm'
                            onClick={() => setConfigurationSection('routing')}
                          >
                            {t('View mapping')}
                          </Button>
                        </div>
                      </AlertDescription>
                    </Alert>
                  )}
                  <FormMessage />
                </FormItem>
              )}
            />

            {MODEL_FETCHABLE_TYPES.has(currentType) && (
              <div aria-live='polite' className='mt-4 space-y-3'>
                {discovery.status === 'loading' && (
                  <LoadingState
                    className='min-h-0 py-4'
                    message={t('Fetching models...')}
                  />
                )}
                {discovery.status === 'error' && (
                  <ErrorState
                    className='min-h-0 p-3'
                    title={t('Failed to fetch models')}
                    description={getServerErrorMessage(
                      discovery.error,
                      t('Failed to fetch models')
                    )}
                    onRetry={() => {
                      void handleFetchModels()
                    }}
                  />
                )}
                {discovery.status === 'stale' && (
                  <Alert>
                    <AlertDescription>
                      {t(
                        'Connection settings changed. Fetch models again to refresh the list.'
                      )}
                      <Button
                        type='button'
                        variant='outline'
                        size='sm'
                        onClick={handleFetchModels}
                      >
                        {t('Fetch Models')}
                      </Button>
                    </AlertDescription>
                  </Alert>
                )}
                {discovery.status === 'success' &&
                  discovery.models.length === 0 && (
                    <EmptyState
                      className='min-h-0 p-3'
                      title={t('No models returned by the upstream')}
                      description={t(
                        'You can add models manually or try fetching again.'
                      )}
                      action={
                        <Button
                          type='button'
                          variant='outline'
                          size='sm'
                          onClick={handleFetchModels}
                        >
                          {t('Retry')}
                        </Button>
                      }
                    />
                  )}
                {discovery.status === 'success' &&
                  discovery.models.length > 0 && (
                    <div className='space-y-3'>
                      <UpstreamModelSelection
                        models={discovery.models}
                        selected={currentModelsArray.filter(
                          (model) => !isToolModel(model)
                        )}
                        existingModels={
                          isEditing
                            ? initialModelsRef.current
                            : currentModelsArray
                        }
                        onChange={handleModelsChange}
                        showChanges={isEditing}
                        redirectModels={redirectModelList}
                        redirectSourceModels={redirectModelKeyList}
                        onRedirectModel={handleFetchedRedirect}
                        aliases={upstreamAliases}
                      />
                      <div className='flex flex-wrap items-center justify-between gap-2'>
                        <p className='text-muted-foreground text-xs'>
                          {t(
                            'Redirect fetched upstream names to the names your users call.'
                          )}
                        </p>
                        <div className='flex flex-wrap gap-2'>
                          {viewportWide && (
                            <Button
                              type='button'
                              variant='outline'
                              size='sm'
                              onClick={
                                redirectPanelOpen
                                  ? closeRedirectPanel
                                  : openRedirectPanel
                              }
                            >
                              <PanelLeftOpen aria-hidden='true' />
                              {redirectPanelOpen
                                ? t('Hide redirect panel')
                                : t('Redirect panel')}
                            </Button>
                          )}
                          <Button
                            type='button'
                            variant='outline'
                            size='sm'
                            onClick={() =>
                              setBatchMapping({
                                source: 'upstream',
                              })
                            }
                          >
                            <ArrowRightLeft aria-hidden='true' />
                            {t('Batch redirect')}
                          </Button>
                        </div>
                      </div>
                    </div>
                  )}
                {isEditing && !previewModels && (
                  <p className='text-muted-foreground text-xs'>
                    {t(
                      'Model discovery uses the saved channel connection settings.'
                    )}
                  </p>
                )}
                {!isEditing && isBatchMode && (
                  <p className='text-muted-foreground text-xs'>
                    {t(
                      'Model discovery uses the first key; other keys are not tested.'
                    )}
                  </p>
                )}
              </div>
            )}

            <Separator className='my-4' />

            <div className='space-y-3'>
              <div>
                <p className='text-sm font-medium'>{t('Quick actions')}</p>
                <p className='text-muted-foreground text-xs'>
                  {t(
                    'Use presets or upstream discovery to populate the model list faster.'
                  )}
                </p>
              </div>
              <ChannelToolFields editor={editor} />
              <div className='flex flex-wrap gap-2'>
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  onClick={handleFillRelatedModels}
                  disabled={!basicModels.length}
                >
                  <FileText className='mr-2 h-4 w-4' aria-hidden='true' />
                  {t('Fill Related Models')}
                </Button>
                {MODEL_FETCHABLE_TYPES.has(currentType) && (
                  <>
                    <Button
                      type='button'
                      variant='outline'
                      size='sm'
                      onClick={handleFetchModels}
                      disabled={
                        !canDiscoverModels || discovery.status === 'loading'
                      }
                    >
                      <Sparkles className='mr-2 h-4 w-4' aria-hidden='true' />
                      {t('Fetch from Upstream')}
                    </Button>
                    {!canDiscoverModels && (
                      <span className='text-muted-foreground basis-full text-xs'>
                        {t('No permission to perform this action')}
                      </span>
                    )}
                  </>
                )}
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  onClick={handleCopyModels}
                  disabled={currentModelsArray.length === 0}
                >
                  <Copy className='mr-2 h-4 w-4' aria-hidden='true' />
                  {t('Copy All')}
                </Button>
                <Button
                  type='button'
                  variant='ghost'
                  size='sm'
                  onClick={handleClearModels}
                  disabled={currentModelsArray.length === 0}
                >
                  <Eraser className='mr-2 h-4 w-4' aria-hidden='true' />
                  {t('Clear All')}
                </Button>
              </div>
              {prefillGroups.length > 0 && (
                <div className='flex flex-wrap items-center gap-2'>
                  <span className='text-muted-foreground text-xs'>
                    {t('Preset groups')}:
                  </span>
                  {prefillGroups.map((group) => (
                    <Button
                      key={group.id}
                      type='button'
                      variant='secondary'
                      size='sm'
                      onClick={() => handleAddPrefillGroup(group)}
                    >
                      {group.name}
                    </Button>
                  ))}
                </div>
              )}
            </div>
          </div>

          <div className='border-border/60 rounded-lg border p-4'>
            <FormField
              control={form.control}
              name='group'
              render={({ field }) => (
                <FormItem className='space-y-3'>
                  <div className='space-y-1'>
                    <FormLabel required>{t('Groups')}</FormLabel>
                    <FormDescription>
                      {t(FIELD_DESCRIPTIONS.GROUP)}
                    </FormDescription>
                  </div>
                  <FormControl>
                    {isLoadingGroups ? (
                      <Skeleton className='h-10 w-full' />
                    ) : (
                      <MultiSelect
                        options={groupOptions}
                        selected={field.value}
                        onChange={field.onChange}
                        placeholder={t(FIELD_PLACEHOLDERS.GROUP)}
                      />
                    )}
                  </FormControl>
                  <FormMessage />
                </FormItem>
              )}
            />
          </div>
        </div>
      </ChannelModelsSection>
    </div>
  )
  return modelsSection
}
