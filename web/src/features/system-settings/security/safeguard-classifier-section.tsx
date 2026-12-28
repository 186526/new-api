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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useMemo } from 'react'
import { useForm, useWatch } from 'react-hook-form'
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
import { Label } from '@/components/ui/label'
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group'
import { Textarea } from '@/components/ui/textarea'
import { getGroups } from '@/features/users/api'
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

import {
  SettingsControlGroup,
  SettingsForm,
} from '../components/settings-form-layout'
import { SettingsPageFormActions } from '../components/settings-page-context'
import { SettingsSection } from '../components/settings-section'
import type { UpdateOptionResponse } from '../types'
import { fetchModelCatalog } from './safeguard-catalog'
import type { SafeguardClassifierDefaults } from './safeguard-classifier-defaults'
import {
  BackendGroupField,
  BackendModelField,
  NumberPolicyField,
  SwitchPolicyField,
} from './safeguard-fields'
import {
  createSchema,
  isBlockChoice,
  toFormValues,
  toOptionUpdates,
  toValidatedValues,
  type SafeguardFormValues,
} from './safeguard-form'
import { SelfTestPanel } from './safeguard-self-test'

type SafeguardClassifierSectionProps = {
  defaultValues: SafeguardClassifierDefaults
}

export function SafeguardClassifierSection(
  props: SafeguardClassifierSectionProps
) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const catalog = useQuery({
    queryKey: ['safeguard-classifier', 'models'],
    queryFn: fetchModelCatalog,
    staleTime: 5 * 60 * 1000,
  })
  const groups = useQuery({
    queryKey: ['groups'],
    queryFn: async () => requireServerSuccess(await getGroups()).data ?? [],
    staleTime: 5 * 60 * 1000,
  })

  const schema = useMemo(() => createSchema(t), [t])
  const form = useForm<SafeguardFormValues>({
    resolver: zodResolver(schema),
    mode: 'onChange',
    defaultValues: toFormValues(props.defaultValues),
  })
  const { reset } = form
  useEffect(() => {
    reset(toFormValues(props.defaultValues), { keepDirtyValues: true })
  }, [reset, props.defaultValues])

  const backend = useWatch({ control: form.control, name: 'backend' })
  const sysoneModel = useWatch({ control: form.control, name: 'sysoneModel' })
  const sysoneGroup = useWatch({ control: form.control, name: 'sysoneGroup' })
  const llmModel = useWatch({ control: form.control, name: 'llmModel' })
  const llmGroup = useWatch({ control: form.control, name: 'llmGroup' })
  const prompt = useWatch({ control: form.control, name: 'prompt' })
  const fallbackToLlm = useWatch({
    control: form.control,
    name: 'fallbackToLlm',
  })
  const isLlm = backend === 'llm'

  const save = useMutation({
    mutationFn: async (values: SafeguardFormValues) => {
      const response = await api.put<UpdateOptionResponse>(
        '/api/option/batch',
        { options: toOptionUpdates(values) }
      )
      return requireServerSuccess(response.data)
    },
  })

  const submit = form.handleSubmit(async (formValues) => {
    const values = toValidatedValues(formValues)
    try {
      await save.mutateAsync(values)
    } catch {
      // The save mutation already surfaced the server message.
      return
    }
    form.reset(values)
    await queryClient.invalidateQueries({ queryKey: ['system-options'] })
    toast.success(t('Setting updated successfully'))
  })

  // Switching the backend only changes which pair routes the next judgement;
  // both pairs stay filled, so switching back never loses a configured model.
  function changeBackend(next: string) {
    form.setValue('backend', next === 'llm' ? 'llm' : 'systemone', {
      shouldDirty: true,
    })
  }

  return (
    <SettingsSection title={t('Safeguard classifier')}>
      <p className='text-muted-foreground text-sm'>
        {t(
          'Judges tool calls with System One or an LLM and reports the verdict as newapi_safeguard_classifier. Anthropic safeguards are never rewritten.'
        )}
      </p>
      <Form {...form}>
        <SettingsForm onSubmit={submit} noValidate>
          <SettingsControlGroup>
            <SwitchPolicyField
              control={form.control}
              name='enabled'
              label={t('Enable the safeguard classifier')}
              description={t(
                'Manual calls from the MCP tool and the tools endpoint work whenever a model is configured.'
              )}
            />
          </SettingsControlGroup>

          <FormField
            control={form.control}
            name='backend'
            render={({ field }) => (
              <FormItem data-settings-form-span='full'>
                <FormLabel>{t('Backend')}</FormLabel>
                <FormControl>
                  <RadioGroup
                    value={field.value}
                    onValueChange={changeBackend}
                    className='grid-cols-1 gap-3 sm:grid-cols-2'
                  >
                    <Label
                      className='flex cursor-pointer items-center gap-3 rounded-lg border p-4'
                      htmlFor='safeguard-backend-systemone'
                    >
                      <RadioGroupItem
                        value='systemone'
                        id='safeguard-backend-systemone'
                        aria-labelledby='safeguard-backend-systemone-label'
                      />
                      <span id='safeguard-backend-systemone-label'>
                        {t('System One')}
                      </span>
                    </Label>
                    <Label
                      className='flex cursor-pointer items-center gap-3 rounded-lg border p-4'
                      htmlFor='safeguard-backend-llm'
                    >
                      <RadioGroupItem
                        value='llm'
                        id='safeguard-backend-llm'
                        aria-labelledby='safeguard-backend-llm-label'
                      />
                      <span id='safeguard-backend-llm-label'>{t('LLM')}</span>
                    </Label>
                  </RadioGroup>
                </FormControl>
                <FormDescription>
                  {t(
                    'Each backend keeps its own model and group. System One only accepts models registered with the systemone endpoint; the LLM backend sends one Chat completion per judgement.'
                  )}
                </FormDescription>
                <FormMessage />
              </FormItem>
            )}
          />

          <SettingsControlGroup>
            <SwitchPolicyField
              control={form.control}
              name='fallbackToLlm'
              label={t('Fall back to the LLM backend')}
              description={t(
                'Use the configured LLM when a System One judgement fails.'
              )}
            />
          </SettingsControlGroup>

          <BackendModelField
            control={form.control}
            backend='systemone'
            names={catalog.data?.systemOneNames ?? []}
            systemOne
            catalogPending={catalog.isPending}
          />
          <BackendGroupField
            control={form.control}
            backend='systemone'
            groups={groups.data ?? []}
          />
          <BackendModelField
            control={form.control}
            backend='llm'
            names={catalog.data?.names ?? []}
            systemOne={false}
            catalogPending={catalog.isPending}
          />
          <BackendGroupField
            control={form.control}
            backend='llm'
            groups={groups.data ?? []}
          />

          <FormField
            control={form.control}
            name='flaggedAction'
            render={({ field }) => (
              <FormItem data-settings-form-span='full'>
                <FormLabel>{t('Flagged action')}</FormLabel>
                <FormControl>
                  <RadioGroup
                    value={field.value}
                    onValueChange={(value) =>
                      field.onChange(
                        isBlockChoice(value) ? 'block' : 'annotate'
                      )
                    }
                    className='grid-cols-1 gap-3 sm:grid-cols-2'
                  >
                    <Label
                      className='flex cursor-pointer items-center gap-3 rounded-lg border p-4'
                      htmlFor='safeguard-action-annotate'
                    >
                      <RadioGroupItem
                        value='annotate'
                        id='safeguard-action-annotate'
                        aria-labelledby='safeguard-action-annotate-label'
                      />
                      <span id='safeguard-action-annotate-label'>
                        {t('Annotate only')}
                      </span>
                    </Label>
                    <Label
                      className='flex cursor-pointer items-center gap-3 rounded-lg border p-4'
                      htmlFor='safeguard-action-block'
                    >
                      <RadioGroupItem
                        value='block'
                        id='safeguard-action-block'
                        aria-labelledby='safeguard-action-block-label'
                      />
                      <span id='safeguard-action-block-label'>
                        {t('Block flagged calls')}
                      </span>
                    </Label>
                  </RadioGroup>
                </FormControl>
                <FormDescription>
                  {t(
                    'Annotate adds the verdict to the answer. Block refuses a flagged tool call with a Claude-shaped error.'
                  )}
                </FormDescription>
                <FormMessage />
              </FormItem>
            )}
          />

          <SettingsControlGroup>
            <NumberPolicyField
              control={form.control}
              name='timeoutSeconds'
              label={t('Manual timeout (seconds)')}
              description={t('Bounds one MCP or HTTP judgement.')}
              min={1}
              max={300}
            />
            <NumberPolicyField
              control={form.control}
              name='autoTimeoutSeconds'
              label={t('Automatic timeout (seconds)')}
              description={t('Bounds a judgement injected into a request.')}
              min={1}
              max={60}
            />
            <NumberPolicyField
              control={form.control}
              name='autoRatePerMin'
              label={t('Automatic judgements per token per minute')}
              description={t('Zero disables the per-token cap.')}
              min={0}
              max={100000}
            />
            <NumberPolicyField
              control={form.control}
              name='maxTokens'
              label={t('Maximum answer tokens')}
              description={t('Applies to the LLM backend only.')}
              min={64}
              max={32768}
              disabled={!isLlm}
            />
            <NumberPolicyField
              control={form.control}
              name='transcriptChars'
              label={t('Transcript characters')}
              description={t(
                'Total characters of the conversation sent to the judge.'
              )}
              min={1000}
              max={200000}
            />
            <NumberPolicyField
              control={form.control}
              name='entryChars'
              label={t('Characters per entry')}
              description={t('Characters kept from one message.')}
              min={100}
              max={20000}
            />
            <NumberPolicyField
              control={form.control}
              name='toolResultChars'
              label={t('Characters per tool result')}
              description={t('Characters kept from one tool result.')}
              min={0}
              max={20000}
            />
          </SettingsControlGroup>

          {isLlm || fallbackToLlm ? (
            <FormField
              control={form.control}
              name='prompt'
              render={({ field }) => (
                <FormItem data-settings-form-span='full'>
                  <FormLabel>{t('Custom policy prompt')}</FormLabel>
                  <FormControl>
                    <Textarea
                      {...field}
                      rows={8}
                      placeholder={t('Leave empty to use the built-in prompt.')}
                    />
                  </FormControl>
                  <FormDescription>
                    {t(
                      'Applies to the LLM backend and its fallback. System One reads it only when it falls back.'
                    )}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />
          ) : null}

          <div className='flex flex-col gap-3 lg:col-span-2'>
            <SelfTestPanel
              sysoneModel={sysoneModel}
              sysoneGroup={sysoneGroup}
              llmModel={llmModel}
              llmGroup={llmGroup}
              backend={backend}
              prompt={isLlm || fallbackToLlm ? prompt : ''}
            />
          </div>

          <SettingsPageFormActions
            onSave={() => void submit()}
            isSaving={save.isPending}
          />
        </SettingsForm>
      </Form>
    </SettingsSection>
  )
}
