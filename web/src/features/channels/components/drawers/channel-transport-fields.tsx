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

import { AntigravityImpersonationSetting } from '../antigravity-impersonation-setting'
import { BalanceSourceSetting } from '../balance-source-setting'
import { DecisionSetting } from '../decision-setting'
import { MistralAffinityModeSetting } from '../mistral-affinity-mode-setting'
import { MistralBillingLedgerSetting } from '../mistral-billing-ledger-setting'
import { ChannelDetectionFields } from './channel-detection-fields'
import { CardHeading } from './channel-field-headings'
import { channelConfigurationBlockClassName } from './channel-field-styles'
import type { ChannelEditor } from './use-channel-editor'

export function ChannelTransportFields({ editor }: { editor: ChannelEditor }) {
  const { t } = useTranslation()

  const {
    sensitiveLocked,
    form,
    currentType,
    currentHttpProtocol,
    configuration,
  } = editor.draft
  const { isSubmitting } = editor.submission

  const proxyFields = (
    <FormField
      control={form.control}
      name='proxy'
      render={({ field }) => (
        <FormItem>
          <FormLabel>{t('Proxy Address')}</FormLabel>
          <FormControl>
            <Input placeholder={t('socks5://user:pass@host:port')} {...field} />
          </FormControl>
          <FormDescription>
            {t(
              'Network proxy for this channel (supports HTTP, HTTPS, SOCKS5, and SOCKS5H)'
            )}
          </FormDescription>
          <FormMessage />
        </FormItem>
      )}
    />
  )

  const taskPollingFields = (
    <FormField
      control={form.control}
      name='disable_task_polling_sleep'
      render={({ field }) => (
        <FormItem className='flex items-center justify-between px-4 py-3'>
          <div className='space-y-0.5'>
            <FormLabel>{t('Skip async task polling delay')}</FormLabel>
            <FormDescription>
              {t(
                'Do not wait one second between polling async tasks for this channel'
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

  const httpProtocolFields = (
    <FormField
      control={form.control}
      name='http_protocol'
      render={({ field }) => (
        <FormItem>
          <FormLabel>{t('HTTP Protocol')}</FormLabel>
          <Select
            disabled={sensitiveLocked}
            items={[
              {
                value: 'auto',
                label: t('Auto'),
              },
              {
                value: 'http1',
                label: t('HTTP/1.1'),
              },
            ]}
            value={field.value || 'auto'}
            onValueChange={(value) => {
              const nextProtocol = value === 'http1' ? 'http1' : 'auto'
              field.onChange(nextProtocol)
              if (nextProtocol === 'http1') {
                form.setValue('http2_connection_shards', 1, {
                  shouldDirty: true,
                  shouldValidate: true,
                })
              }
            }}
          >
            <FormControl>
              <SelectTrigger>
                <SelectValue />
              </SelectTrigger>
            </FormControl>
            <SelectContent alignItemWithTrigger={false}>
              <SelectGroup>
                <SelectItem value='auto'>{t('Auto')}</SelectItem>
                <SelectItem value='http1'>{t('HTTP/1.1')}</SelectItem>
              </SelectGroup>
            </SelectContent>
          </Select>
          <FormDescription>
            {t(
              'Auto negotiates HTTP/2 when available. HTTP/1.1 forces multiple keep-alive connections under concurrency.'
            )}
          </FormDescription>
          <FormMessage />
        </FormItem>
      )}
    />
  )

  const httpShardsFields = (
    <FormField
      control={form.control}
      name='http2_connection_shards'
      render={({ field }) => {
        const http1Selected = currentHttpProtocol === 'http1'
        const shardItems = Array.from({ length: 8 }, (_, index) => {
          const value = String(index + 1)
          return { value, label: value }
        })
        return (
          <FormItem>
            <FormLabel>{t('HTTP/2 Connection Shards')}</FormLabel>
            <Select
              items={shardItems}
              value={String(field.value || 1)}
              disabled={sensitiveLocked || http1Selected}
              onValueChange={(value) => {
                field.onChange(Number(value))
              }}
            >
              <FormControl>
                <SelectTrigger disabled={sensitiveLocked || http1Selected}>
                  <SelectValue />
                </SelectTrigger>
              </FormControl>
              <SelectContent alignItemWithTrigger={false}>
                <SelectGroup>
                  {shardItems.map((item) => (
                    <SelectItem key={item.value} value={item.value}>
                      {item.label}
                    </SelectItem>
                  ))}
                </SelectGroup>
              </SelectContent>
            </Select>
            <FormDescription>
              {http1Selected
                ? t(
                    'HTTP/2 connection shards are unavailable when HTTP/1.1 is selected.'
                  )
                : t(
                    'Spread HTTP/2 traffic across multiple reusable connections to the same upstream origin (1-8).'
                  )}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )
      }}
    />
  )

  const responseHeaderTimeoutFields = (
    <FormField
      control={form.control}
      name='response_header_timeout_seconds'
      render={({ field }) => (
        <FormItem>
          <FormLabel>{t('Upstream Header Timeout')}</FormLabel>
          <FormControl>
            <Input
              type='number'
              min={0}
              max={3600}
              placeholder={t('Use the global timeout')}
              disabled={sensitiveLocked}
              value={field.value ?? ''}
              onChange={(event) => {
                const raw = event.target.value
                field.onChange(raw === '' ? undefined : Number(raw))
              }}
            />
          </FormControl>
          <FormDescription>
            {t(
              'Seconds to wait for upstream response headers before failing the request so it can retry on another channel. Leave empty to use the global timeout.'
            )}
          </FormDescription>
          <FormMessage />
        </FormItem>
      )}
    />
  )

  const responseHeaderTimeoutRetryFields = (
    <FormField
      control={form.control}
      name='response_header_timeout_retry_seconds'
      render={({ field }) => (
        <FormItem>
          <FormLabel>{t('Retry Header Timeout')}</FormLabel>
          <FormControl>
            <Input
              type='number'
              min={0}
              max={3600}
              placeholder={t('Use the first attempt timeout')}
              disabled={sensitiveLocked}
              value={field.value ?? ''}
              onChange={(event) => {
                const raw = event.target.value
                field.onChange(raw === '' ? undefined : Number(raw))
              }}
            />
          </FormControl>
          <FormDescription>
            {t(
              'Seconds to wait for upstream response headers on a retry. Leave empty to reuse the first attempt timeout.'
            )}
          </FormDescription>
          <FormMessage />
        </FormItem>
      )}
    />
  )

  const maxImagesPerRequestFields = (
    <FormField
      control={form.control}
      name='max_images_per_request'
      render={({ field }) => (
        <FormItem>
          <FormLabel>{t('Max images per request')}</FormLabel>
          <FormControl>
            <Input
              type='number'
              min={0}
              step={1}
              placeholder={t('No limit')}
              disabled={sensitiveLocked}
              value={field.value ?? ''}
              onChange={(event) => {
                const raw = event.target.value
                field.onChange(raw === '' ? undefined : Number(raw))
              }}
            />
          </FormControl>
          <FormDescription>
            {t(
              'How many images one request may carry upstream. A request with more images is refused locally with image_count_exceeded, so the client deletes images instead of compacting the conversation. Leave empty or 0 for no limit.'
            )}
          </FormDescription>
          <FormMessage />
        </FormItem>
      )}
    />
  )

  const tlsInsecureSkipVerifyFields = (
    <FormField
      control={form.control}
      name='tls_insecure_skip_verify'
      render={({ field }) => (
        <FormItem className='flex items-center justify-between px-4 py-3'>
          <div className='space-y-0.5'>
            <FormLabel>{t('Skip Upstream TLS Verification')}</FormLabel>
            <FormDescription>
              {t(
                'Accept upstream certificates that fail validation, such as self-signed ones. Only enable for trusted internal upstreams.'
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

  const preferIPv4Fields = (
    <FormField
      control={form.control}
      name='prefer_ipv4'
      render={({ field }) => (
        <FormItem className='flex items-center justify-between px-4 py-3'>
          <div className='space-y-0.5'>
            <FormLabel>{t('Prefer IPv4')}</FormLabel>
            <FormDescription>
              {t(
                'Dial the upstream over IPv4 first and fall back to its other addresses after a short timeout.'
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

  const mistralBillingLedgerFields = (
    <MistralBillingLedgerSetting
      channelType={currentType}
      disabled={sensitiveLocked || isSubmitting}
    />
  )

  const mistralAffinityModeFields = (
    <MistralAffinityModeSetting
      channelType={currentType}
      disabled={sensitiveLocked || isSubmitting}
    />
  )

  const antigravityImpersonationFields = (
    <AntigravityImpersonationSetting
      channelType={currentType}
      disabled={sensitiveLocked || isSubmitting}
    />
  )

  return (
    <>
      <div
        role='group'
        aria-label={t('Channel Extra Settings')}
        className={channelConfigurationBlockClassName(
          configuration.blocks.extraSettings,
          'space-y-4'
        )}
      >
        <CardHeading
          status={configuration.blocks.extraSettings}
          title={t('Channel Extra Settings')}
          icon={<Settings className='size-4' />}
        />
        <fieldset
          disabled={sensitiveLocked}
          className='space-y-4 disabled:opacity-60'
        >
          <DecisionSetting
            channelType={currentType}
            disabled={isSubmitting || sensitiveLocked}
          />
          {taskPollingFields}
          <BalanceSourceSetting
            channelType={currentType}
            disabled={sensitiveLocked || isSubmitting}
          />
          {proxyFields}
          {httpProtocolFields}
          {httpShardsFields}
          {responseHeaderTimeoutFields}
          {responseHeaderTimeoutRetryFields}
          {maxImagesPerRequestFields}
          {tlsInsecureSkipVerifyFields}
          {preferIPv4Fields}
          {mistralBillingLedgerFields}
          {mistralAffinityModeFields}
          {antigravityImpersonationFields}
        </fieldset>
      </div>
      <ChannelDetectionFields editor={editor} />
    </>
  )
}
