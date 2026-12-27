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
import type { ModelHookSettingsDefaults } from './model-hook-settings-defaults'

export type ModelHookSettingsValues = {
  effortTailModelIDs: string
  textToolCallRecovery: string
  streamRepeatDetection: boolean
  localFetchUserAgent: string
}

type PolicyDraft = {
  enabled?: boolean
  all_channels?: boolean
  channel_ids?: number[]
  model_patterns?: string[]
}

function formattedJSON(raw: string, fallback: string): string {
  const trimmed = raw.trim()
  if (!trimmed) return fallback
  try {
    return JSON.stringify(JSON.parse(trimmed), null, 2)
  } catch {
    return trimmed
  }
}

function parseStringList(raw: string): string {
  try {
    const value: unknown = JSON.parse(raw)
    return Array.isArray(value) ? value.join('\n') : raw
  } catch {
    return raw
  }
}

function stringListToJSON(value: string): string {
  return JSON.stringify(
    value
      .split(/[\n,]+/)
      .map((entry) => entry.trim())
      .filter(Boolean)
  )
}

function toFormValues(
  defaults: ModelHookSettingsDefaults
): ModelHookSettingsValues {
  return {
    effortTailModelIDs: parseStringList(
      defaults['global.effort_tail_model_ids']
    ),
    textToolCallRecovery: formattedJSON(
      defaults['global.text_tool_call_recovery'],
      '{"enabled":false,"all_channels":true}'
    ),
    streamRepeatDetection: defaults['general_setting.stream_repeat_detection'],
    localFetchUserAgent: defaults['websearch_setting.local_fetch_user_agent'],
  }
}

function parsePolicyDraft(raw: string): Record<string, unknown> {
  const value: unknown = JSON.parse(raw)
  if (typeof value !== 'object' || value === null || Array.isArray(value)) {
    throw new Error('The recovery policy must be a JSON object.')
  }
  return value as PolicyDraft
}

export function ModelHookSettingsCard(props: {
  defaultValues: ModelHookSettingsDefaults
}) {
  const { t } = useTranslation()
  const initial = useMemo(
    () => toFormValues(props.defaultValues),
    [props.defaultValues]
  )
  const form = useForm<ModelHookSettingsValues>({ defaultValues: initial })
  const { reset } = form

  useEffect(() => {
    reset(toFormValues(props.defaultValues), { keepDirtyValues: true })
  }, [props.defaultValues, reset])

  const save = useMutation({
    mutationFn: async (values: ModelHookSettingsValues) => {
      const recovery = parsePolicyDraft(values.textToolCallRecovery)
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
              value: JSON.stringify(recovery),
            },
            {
              key: 'general_setting.stream_repeat_detection',
              value: values.streamRepeatDetection,
            },
            {
              key: 'websearch_setting.local_fetch_user_agent',
              value: values.localFetchUserAgent.trim(),
            },
          ],
        }
      )
      return requireServerSuccess(response.data)
    },
  })

  const submit = form.handleSubmit(async (values) => {
    try {
      await save.mutateAsync(values)
      form.reset(values)
      toast.success(t('Setting updated successfully'))
    } catch (cause) {
      toast.error(getServerErrorMessage(cause, t('Failed to update setting')))
    }
  })

  return (
    <SettingsSection title={t('Model request handling')}>
      <p className='text-muted-foreground text-sm'>
        {t(
          'These options affect request handling outside gateway Hook scripts.'
        )}
      </p>
      <Form {...form}>
        <SettingsForm onSubmit={submit} noValidate>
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
              </FormItem>
            )}
          />
          <SettingsPageFormActions
            onSave={() => void submit()}
            onReset={() => reset()}
            isSaving={save.isPending}
            isResetDisabled={!form.formState.isDirty}
          />
        </SettingsForm>
      </Form>
    </SettingsSection>
  )
}
