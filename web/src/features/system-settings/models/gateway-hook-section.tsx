import { useMutation } from '@tanstack/react-query'
import { useEffect, useMemo } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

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
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import { api } from '@/lib/api'
import { markServerErrorHandled } from '@/lib/handle-server-error'
import {
  getServerErrorMessage,
  requireServerSuccess,
} from '@/lib/server-error-message'

import {
  SettingsControlGroup,
  SettingsForm,
} from '../components/settings-form-layout'
import { SettingsPageFormActions } from '../components/settings-page-context'
import { SettingsSection } from '../components/settings-section'
import type { UpdateOptionResponse } from '../types'
import { HookJSEditor } from './hookjs-editor'

export type GatewayHookFormValues = {
  effortTailModelIDs: string
  textToolCallRecovery: string
  streamRepeatDetection: boolean
  localFetchUserAgent: string
  hookjs: string
}

export type GatewayHookDefaults = {
  'global.effort_tail_model_ids': string
  'global.text_tool_call_recovery': string
  'general_setting.stream_repeat_detection': boolean
  'websearch_setting.local_fetch_user_agent': string
  'global.hookjs': string
}

type PolicyDraft = {
  enabled?: boolean
  all_channels?: boolean
  channel_ids?: number[]
  model_patterns?: string[]
}

function formattedJSON(raw: string, fallback: string): string {
  const trimmed = (raw ?? '').trim()
  if (!trimmed) {
    return fallback
  }
  try {
    return JSON.stringify(JSON.parse(trimmed), null, 2)
  } catch {
    // Keep the stored text so the administrator sees what the server holds
    // and the save reports the parse error instead of losing the value.
    return trimmed
  }
}

function parseStringList(raw: string): string {
  try {
    const parsed: unknown = JSON.parse(raw)
    return Array.isArray(parsed) ? parsed.join('\n') : raw
  } catch {
    return raw
  }
}

function stringListToJSON(text: string): string {
  const entries = text
    .split(/[\n,]+/)
    .map((entry) => entry.trim())
    .filter(Boolean)
  return JSON.stringify(entries)
}

function toFormValues(defaults: GatewayHookDefaults): GatewayHookFormValues {
  return {
    effortTailModelIDs: parseStringList(
      defaults['global.effort_tail_model_ids']
    ),
    textToolCallRecovery: formattedJSON(
      defaults['global.text_tool_call_recovery'],
      '{"enabled":false,"all_channels":true}'
    ),
    streamRepeatDetection: Boolean(
      defaults['general_setting.stream_repeat_detection']
    ),
    localFetchUserAgent:
      defaults['websearch_setting.local_fetch_user_agent'] ?? '',
    hookjs: defaults['global.hookjs'] || '{"fields":[]}',
  }
}

function parsePolicyDraft(raw: string): PolicyDraft {
  const parsed: unknown = JSON.parse(raw)
  if (typeof parsed !== 'object' || parsed === null || Array.isArray(parsed)) {
    throw new Error('The recovery policy must be a JSON object.')
  }
  return parsed as PolicyDraft
}

export function GatewayHookSection(props: {
  defaultValues: GatewayHookDefaults
}) {
  const { t } = useTranslation()
  const initial = useMemo(
    () => toFormValues(props.defaultValues),
    [props.defaultValues]
  )
  const form = useForm<GatewayHookFormValues>({ defaultValues: initial })
  const { reset } = form
  useEffect(() => {
    reset(toFormValues(props.defaultValues), { keepDirtyValues: true })
  }, [reset, props.defaultValues])

  const save = useMutation({
    mutationFn: async (values: GatewayHookFormValues) => {
      parsePolicyDraft(values.textToolCallRecovery)
      let hookjs: unknown
      try {
        hookjs = JSON.parse(values.hookjs)
      } catch {
        throw new Error(t('The Hook setting is not valid JSON.'))
      }
      const response = await api.put<UpdateOptionResponse>(
        '/api/option/batch',
        {
          options: [
            {
              key: 'global.effort_tail_model_ids',
              value: stringListToJSON(values.effortTailModelIDs),
            },
            {
              key: 'global.text_tool_call_recovery',
              value: JSON.stringify(
                parsePolicyDraft(values.textToolCallRecovery)
              ),
            },
            {
              key: 'general_setting.stream_repeat_detection',
              value: values.streamRepeatDetection,
            },
            {
              key: 'websearch_setting.local_fetch_user_agent',
              value: values.localFetchUserAgent.trim(),
            },
            { key: 'global.hookjs', value: JSON.stringify(hookjs) },
          ],
        }
      )
      return requireServerSuccess(response.data)
    },
  })

  const submit = form.handleSubmit(async (values) => {
    try {
      await save.mutateAsync(values)
    } catch (cause) {
      markServerErrorHandled(cause)
      toast.error(getServerErrorMessage(cause, t('Failed to update setting')))
      return
    }
    form.reset(values)
    toast.success(t('Setting updated successfully'))
  })

  return (
    <SettingsSection title={t('Gateway hooks')}>
      <p className='text-muted-foreground text-sm'>
        {t(
          'Scripts run in a sandbox. requestHook changes or refuses a request before it goes upstream. responseHook rewrites one complete answer. A streamed answer can be observed only when it ends.'
        )}
      </p>
      <Form {...form}>
        <SettingsForm onSubmit={submit} noValidate>
          <HookJSEditor
            control={form.control}
            name='hookjs'
            label={t('Hook scripts')}
            description={t(
              'Each key matches a group, then a model, then the empty key as the fallback.'
            )}
          />

          <SettingsControlGroup>
            <FormField
              control={form.control}
              name='effortTailModelIDs'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Reasoning effort tail models')}</FormLabel>
                  <FormControl>
                    <Textarea
                      {...field}
                      rows={4}
                      className='font-mono text-xs'
                    />
                  </FormControl>
                  <FormDescription>
                    {t(
                      'One model per line. These models take the reasoning effort from the request tail.'
                    )}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />
            <FormField
              control={form.control}
              name='textToolCallRecovery'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>
                    {t('Recover tool calls written as text')}
                  </FormLabel>
                  <FormControl>
                    <Textarea
                      {...field}
                      rows={6}
                      className='font-mono text-xs'
                    />
                  </FormControl>
                  <FormDescription>
                    {t(
                      'Recovers tool calls a model wrote into its answer for the listed channels and models. Off unless enabled here.'
                    )}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />
            <FormField
              control={form.control}
              name='localFetchUserAgent'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Local fetch user agent')}</FormLabel>
                  <FormControl>
                    <Input {...field} />
                  </FormControl>
                  <FormDescription>
                    {t('Empty uses the built-in browser user agent.')}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />
          </SettingsControlGroup>

          <FormField
            control={form.control}
            name='streamRepeatDetection'
            render={({ field }) => (
              <FormItem className='flex flex-row items-center justify-between gap-4'>
                <div className='flex flex-col gap-1'>
                  <FormLabel>{t('Stream repeat detection')}</FormLabel>
                  <FormDescription>
                    {t(
                      'Marks a streamed answer that starts repeating itself as incomplete. Off by default.'
                    )}
                  </FormDescription>
                </div>
                <FormControl>
                  <Switch
                    checked={field.value}
                    onCheckedChange={field.onChange}
                  />
                </FormControl>
                <FormMessage />
              </FormItem>
            )}
          />

          <SettingsPageFormActions
            onSave={() => void submit()}
            isSaving={save.isPending}
          />
        </SettingsForm>
      </Form>
    </SettingsSection>
  )
}
