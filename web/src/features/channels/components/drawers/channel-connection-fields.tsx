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
import { Route } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { sideDrawerSwitchItemClassName } from '@/components/drawer-layout'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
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
import { Switch } from '@/components/ui/switch'

import {
  CHANNEL_TYPE_WARNINGS,
  FIELD_DESCRIPTIONS,
  FIELD_PLACEHOLDERS,
} from '../../constants'
import { CHANNEL_TYPE_ADVANCED_CUSTOM } from '../../lib'
import { ChannelEndpointSupportNotice } from '../channel-endpoint-support-notice'
import { ChannelAuthFields } from './channel-auth-fields'
import {
  AiProxyFields,
  AwsFields,
  AzureFields,
  CloudflareFields,
  CozeFields,
  CustomFields,
  FastGptFields,
  GeneralBaseUrlFields,
  OpenRouterFields,
  SiliconFlowFields,
  SunoFields,
  VertexAiFields,
  VolcEngineCustomUrlFields,
  VolcEngineFields,
  XunfeiFields,
} from './mutate'
import { ChannelApiAccessSection, ChannelBasicSection } from './sections'
import type { ChannelEditor } from './use-channel-editor'

export function ChannelConnectionFields({ editor }: { editor: ChannelEditor }) {
  const { t } = useTranslation()

  const {
    open,
    setAdvancedCustomEditorOpen,
    isEditing,
    channelId,
    sensitiveLocked,
    form,
    currentType,
    baseUrlPlaceholder,
    vertexKeyType,
  } = editor.draft
  const {
    doubaoApiEditUnlocked,
    handleApiConfigSecretClick,
    isBatchMode,
    advancedCustomStats,
    advancedCustomRouteTypeLabels,
    hiddenAdvancedCustomRouteTypeCount,
    advancedCustomRouteTypeTitle,
    boundTaskPlugin,
    taskPluginBaseUrlTrust,
  } = editor.provider

  const basicSection = (
    <div className='scroll-mt-4'>
      <ChannelBasicSection>
        <div className='grid gap-4'>
          <FormField
            control={form.control}
            name='name'
            render={({ field }) => (
              <FormItem>
                <FormLabel required>{t('Name')}</FormLabel>
                <FormControl>
                  <Input placeholder={t(FIELD_PLACEHOLDERS.NAME)} {...field} />
                </FormControl>
                <FormMessage />
              </FormItem>
            )}
          />
        </div>

        {!isEditing && (
          <FormField
            control={form.control}
            name='status'
            render={({ field }) => (
              <FormItem className={sideDrawerSwitchItemClassName()}>
                <div className='flex flex-col gap-0.5'>
                  <FormLabel>{t('Enabled')}</FormLabel>
                  <FormDescription className='text-xs'>
                    {t('Enable or disable this channel')}
                  </FormDescription>
                </div>
                <FormControl>
                  <Switch
                    checked={field.value === 1}
                    onCheckedChange={(checked) =>
                      field.onChange(checked ? 1 : 2)
                    }
                  />
                </FormControl>
              </FormItem>
            )}
          />
        )}

        {currentType === 1 && (
          <fieldset disabled={sensitiveLocked} className='disabled:opacity-60'>
            <FormField
              control={form.control}
              name='openai_organization'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('OpenAI Organization')}</FormLabel>
                  <FormControl>
                    <Input placeholder={t('org-...')} {...field} />
                  </FormControl>
                  <FormDescription>
                    {sensitiveLocked
                      ? t('No permission to perform this action')
                      : t(FIELD_DESCRIPTIONS.OPENAI_ORG)}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />
          </fieldset>
        )}

        {isEditing && channelId !== null && (
          <ChannelEndpointSupportNotice channelId={channelId} enabled={open} />
        )}
      </ChannelBasicSection>
    </div>
  )

  const connectionSection = (
    <div className='scroll-mt-4'>
      <ChannelApiAccessSection>
        {CHANNEL_TYPE_WARNINGS[currentType] && (
          <Alert>
            <AlertDescription>
              {t(CHANNEL_TYPE_WARNINGS[currentType])}
            </AlertDescription>
          </Alert>
        )}

        {sensitiveLocked && (
          <Alert className='border-amber-200 bg-amber-50 text-amber-900 dark:border-amber-500/40 dark:bg-amber-500/10 dark:text-amber-50'>
            <AlertDescription>
              {t('No permission to perform this action')}
            </AlertDescription>
          </Alert>
        )}

        <div className='border-border/60 bg-muted/10 rounded-lg border p-4'>
          <fieldset
            disabled={sensitiveLocked}
            className='space-y-4 disabled:opacity-60'
          >
            {/* Azure (type 3) */}
            {currentType === 3 && <AzureFields control={form.control} />}

            {/* Custom (type 8) */}
            {currentType === 8 && <CustomFields control={form.control} />}

            {/* Xunfei/Spark (type 18) */}
            {currentType === 18 && <XunfeiFields control={form.control} />}

            {/* OpenRouter (type 20) */}
            {currentType === 20 && (
              <OpenRouterFields
                control={form.control}
                sensitiveLocked={sensitiveLocked}
              />
            )}

            {/* AWS (type 33) */}
            {currentType === 33 && (
              <AwsFields
                control={form.control}
                sensitiveLocked={sensitiveLocked}
              />
            )}

            {/* AI Proxy Library (type 21) */}
            {currentType === 21 && <AiProxyFields control={form.control} />}

            {/* FastGPT (type 22) */}
            {currentType === 22 && (
              <FastGptFields
                control={form.control}
                baseUrlPlaceholder={baseUrlPlaceholder}
              />
            )}

            {/* SunoAPI (type 36) */}
            {currentType === 36 && <SunoFields control={form.control} />}

            {/* Cloudflare Workers AI (type 39) */}
            {currentType === 39 && <CloudflareFields control={form.control} />}

            {/* SiliconFlow (type 40) */}
            {currentType === 40 && <SiliconFlowFields />}

            {/* Vertex AI (type 41) */}
            {currentType === 41 && (
              <VertexAiFields
                form={form}
                sensitiveLocked={sensitiveLocked}
                vertexKeyType={vertexKeyType}
                isBatchMode={isBatchMode}
              />
            )}

            {/* VolcEngine (type 45) */}
            {currentType === 45 && !doubaoApiEditUnlocked && (
              <VolcEngineFields
                control={form.control}
                sensitiveLocked={sensitiveLocked}
                onSecretClick={handleApiConfigSecretClick}
              />
            )}

            {/* VolcEngine (type 45) - Custom API URL (unlocked) */}
            {currentType === 45 && doubaoApiEditUnlocked && (
              <VolcEngineCustomUrlFields
                control={form.control}
                baseUrlPlaceholder={baseUrlPlaceholder}
              />
            )}

            {/* Coze (type 49) */}
            {currentType === 49 && <CozeFields control={form.control} />}

            {/* General base_url for other types */}
            {![3, 8, 22, 36, 45].includes(currentType) && (
              <GeneralBaseUrlFields
                form={form}
                currentType={currentType}
                baseUrlPlaceholder={baseUrlPlaceholder}
                boundTaskPlugin={boundTaskPlugin}
                taskPluginBaseUrlTrust={taskPluginBaseUrlTrust}
              />
            )}

            {currentType === CHANNEL_TYPE_ADVANCED_CUSTOM && (
              <FormField
                control={form.control}
                name='advanced_custom'
                render={({ field }) => (
                  <FormItem className='space-y-3 border-y py-4'>
                    <div className='flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between'>
                      <div className='space-y-2'>
                        <FormLabel>{t('Advanced Custom Routes')}</FormLabel>
                        <div className='flex flex-wrap gap-2'>
                          <Badge variant='secondary'>
                            {t('Routes')}: {advancedCustomStats.routeCount}
                          </Badge>
                          {advancedCustomRouteTypeLabels.map((label) => (
                            <Badge
                              key={label}
                              variant='outline'
                              className='max-w-[12rem]'
                              title={label}
                            >
                              <span className='truncate'>{label}</span>
                            </Badge>
                          ))}
                          {hiddenAdvancedCustomRouteTypeCount > 0 && (
                            <Badge
                              variant='outline'
                              title={advancedCustomRouteTypeTitle}
                            >
                              +{hiddenAdvancedCustomRouteTypeCount}
                            </Badge>
                          )}
                          {!advancedCustomStats.valid && (
                            <Badge variant='destructive'>
                              {t('Incomplete')}
                            </Badge>
                          )}
                        </div>
                      </div>
                      <Button
                        type='button'
                        variant='outline'
                        size='sm'
                        onClick={() => setAdvancedCustomEditorOpen(true)}
                      >
                        <Route className='mr-2 h-4 w-4' />
                        {t('Configure routes')}
                      </Button>
                    </div>
                    <FormControl>
                      <input type='hidden' {...field} />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
            )}

            <ChannelAuthFields editor={editor} />
          </fieldset>
        </div>
      </ChannelApiAccessSection>
    </div>
  )
  return (
    <>
      {basicSection}
      {connectionSection}
    </>
  )
}
