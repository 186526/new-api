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
import { Settings } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import {
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'

import { CHANNEL_TYPE_OLLAMA } from '../../constants'
import { ResponsesCompactionSetting } from '../responses-compaction-setting'
import { ResponsesWebSocketSetting } from '../responses-websocket-setting'
import { CardHeading } from './channel-field-headings'
import { channelConfigurationBlockClassName } from './channel-field-styles'
import { ChannelPassthroughFields } from './channel-passthrough-fields'
import { ChannelRequestOverrides } from './channel-request-overrides'
import type { ChannelEditor } from './use-channel-editor'

export function ChannelRequestFields({ editor }: { editor: ChannelEditor }) {
  const { t } = useTranslation()

  const { sensitiveLocked, form, currentType, configuration } = editor.draft
  const { confirmEnablePassthrough, isSubmitting } = editor.submission

  const systemPromptFields = (
    <FormField
      control={form.control}
      name='system_prompt'
      render={({ field }) => (
        <FormItem>
          <FormLabel>{t('System Prompt')}</FormLabel>
          <FormControl>
            <Textarea
              placeholder={t(
                'Enter system prompt (user prompt takes priority)'
              )}
              rows={3}
              {...field}
            />
          </FormControl>
          <FormDescription>
            {t('Default system prompt for this channel')}
          </FormDescription>
          <FormMessage />
        </FormItem>
      )}
    />
  )

  const systemPromptOverrideFields = (
    <FormField
      control={form.control}
      name='system_prompt_override'
      render={({ field }) => (
        <FormItem className='flex items-center justify-between'>
          <div className='space-y-0.5'>
            <FormLabel>{t('System Prompt Concatenation')}</FormLabel>
            <FormDescription>
              {t('Concatenate channel system prompt with user&apos;s prompt')}
            </FormDescription>
          </div>
          <FormControl>
            <Switch
              disabled={sensitiveLocked}
              checked={field.value}
              onCheckedChange={field.onChange}
            />
          </FormControl>
        </FormItem>
      )}
    />
  )

  const passthroughFields = (
    <FormField
      control={form.control}
      name='pass_through_body_enabled'
      render={({ field }) => (
        <FormItem className='flex items-center justify-between px-4 py-3'>
          <div className='space-y-0.5'>
            <FormLabel>{t('Pass Through Body')}</FormLabel>
            <FormDescription>
              {t(
                'Preserve upstream-specific fields when API formats match; bypasses model redirect, parameter override and format conversion'
              )}
            </FormDescription>
          </div>
          <FormControl>
            <Switch
              disabled={sensitiveLocked}
              checked={field.value}
              onCheckedChange={(value) => {
                if (!value) {
                  field.onChange(false)
                  return
                }
                void confirmEnablePassthrough('body').then((confirmed) => {
                  if (confirmed) field.onChange(true)
                })
              }}
            />
          </FormControl>
        </FormItem>
      )}
    />
  )

  const thinkingFields = (
    <FormField
      control={form.control}
      name='thinking_to_content'
      render={({ field }) => (
        <FormItem className='flex items-center justify-between px-4 py-3'>
          <div className='space-y-0.5'>
            <FormLabel>{t('Thinking to Content')}</FormLabel>
            <FormDescription>
              {t('Convert reasoning_content to <think> tag in content')}
            </FormDescription>
          </div>
          <FormControl>
            <Switch
              disabled={sensitiveLocked}
              checked={field.value}
              onCheckedChange={field.onChange}
            />
          </FormControl>
        </FormItem>
      )}
    />
  )

  const formatFields = currentType === 1 && (
    <FormField
      control={form.control}
      name='force_format'
      render={({ field }) => (
        <FormItem className='flex items-center justify-between px-4 py-3'>
          <div className='space-y-0.5'>
            <FormLabel>{t('Force Format')}</FormLabel>
            <FormDescription>
              {t(
                'Force format response to OpenAI standard (OpenAI channel only)'
              )}
            </FormDescription>
          </div>
          <FormControl>
            <Switch
              disabled={sensitiveLocked}
              checked={field.value}
              onCheckedChange={field.onChange}
            />
          </FormControl>
        </FormItem>
      )}
    />
  )

  const ollamaOpenAIChatFields = currentType === CHANNEL_TYPE_OLLAMA && (
    <FormField
      control={form.control}
      name='ollama_openai_chat'
      render={({ field }) => (
        <FormItem className='flex items-center justify-between px-4 py-3'>
          <div className='space-y-0.5'>
            <FormLabel>{t('Use OpenAI-compatible Ollama chat API')}</FormLabel>
            <FormDescription>
              {t(
                'Send chat completions to the OpenAI-compatible /v1/chat/completions instead of the native Ollama /api/chat'
              )}
            </FormDescription>
          </div>
          <FormControl>
            <Switch
              disabled={sensitiveLocked}
              checked={field.value === true}
              onCheckedChange={field.onChange}
            />
          </FormControl>
        </FormItem>
      )}
    />
  )

  return (
    <>
      <ChannelRequestOverrides editor={editor} />
      <div
        role='group'
        aria-label={t('Request processing')}
        className={channelConfigurationBlockClassName(
          configuration.blocks.requestProcessing,
          'space-y-4'
        )}
      >
        <CardHeading
          status={configuration.blocks.requestProcessing}
          title={t('Request processing')}
          icon={<Settings className='size-4' />}
        />
        <fieldset
          disabled={sensitiveLocked}
          className='space-y-4 disabled:opacity-60'
        >
          <ResponsesWebSocketSetting
            channelType={currentType}
            disabled={sensitiveLocked || isSubmitting}
          />
          <ResponsesCompactionSetting
            channelType={currentType}
            disabled={sensitiveLocked || isSubmitting}
          />
          {formatFields}
          {ollamaOpenAIChatFields}
          {thinkingFields}
          {passthroughFields}
          {systemPromptFields}
          {systemPromptOverrideFields}
        </fieldset>
      </div>
      <ChannelPassthroughFields editor={editor} />
    </>
  )
}
