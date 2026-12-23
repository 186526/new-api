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
import type { TFunction } from 'i18next'
import { useEffect, useMemo, useState } from 'react'
import {
  useForm,
  useWatch,
  type Control,
  type ControllerRenderProps,
} from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { z } from 'zod'

import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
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
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import { getModels } from '@/features/models/api'
import type { Model } from '@/features/models/types'
import { getGroups } from '@/features/users/api'
import { api } from '@/lib/api'
import { markServerErrorHandled } from '@/lib/handle-server-error'
import {
  getServerErrorMessage,
  requireServerSuccess,
} from '@/lib/server-error-message'

import {
  SettingsControlGroup,
  SettingsForm,
  SettingsSwitchContent,
  SettingsSwitchItem,
} from '../components/settings-form-layout'
import { SettingsPageFormActions } from '../components/settings-page-context'
import { SettingsSection } from '../components/settings-section'
import { GroupNameSelect } from '../models/group-ratio/group-name-select'
import type { UpdateOptionRequest, UpdateOptionResponse } from '../types'
import { safeNumberFieldProps } from '../utils/numeric-field'
import type { SafeguardClassifierDefaults } from './safeguard-classifier-defaults'

const SYSTEM_ONE_ENDPOINT = 'systemone'
const MODEL_PAGE_SIZE = 100
const MODEL_PAGE_LIMIT = 20

const OPTION_KEYS = {
  enabled: 'safeguard_setting.enabled',
  backend: 'safeguard_setting.backend',
  fallbackToLlm: 'safeguard_setting.fallback_to_llm',
  model: 'safeguard_setting.model',
  group: 'safeguard_setting.group',
  timeoutSeconds: 'safeguard_setting.timeout_seconds',
  autoTimeoutSeconds: 'safeguard_setting.auto_timeout_seconds',
  autoRatePerMin: 'safeguard_setting.auto_rate_per_min',
  maxTokens: 'safeguard_setting.max_tokens',
  prompt: 'safeguard_setting.prompt',
  transcriptChars: 'safeguard_setting.transcript_chars',
  entryChars: 'safeguard_setting.entry_chars',
  toolResultChars: 'safeguard_setting.tool_result_chars',
  flaggedAction: 'safeguard_setting.flagged_action',
} as const

type OptionKey = (typeof OPTION_KEYS)[keyof typeof OPTION_KEYS]

type Backend = 'systemone' | 'llm'
type FlaggedAction = 'annotate' | 'block'

type SafeguardFormValues = {
  enabled: boolean
  backend: Backend
  fallbackToLlm: boolean
  model: string
  group: string
  timeoutSeconds: number
  autoTimeoutSeconds: number
  autoRatePerMin: number
  maxTokens: number
  prompt: string
  transcriptChars: number
  entryChars: number
  toolResultChars: number
  flaggedAction: FlaggedAction
}

type NumberFieldName = Extract<
  keyof SafeguardFormValues,
  | 'timeoutSeconds'
  | 'autoTimeoutSeconds'
  | 'autoRatePerMin'
  | 'maxTokens'
  | 'transcriptChars'
  | 'entryChars'
  | 'toolResultChars'
>

const FIELD_BY_OPTION: Record<OptionKey, keyof SafeguardFormValues> = {
  'safeguard_setting.enabled': 'enabled',
  'safeguard_setting.backend': 'backend',
  'safeguard_setting.fallback_to_llm': 'fallbackToLlm',
  'safeguard_setting.model': 'model',
  'safeguard_setting.group': 'group',
  'safeguard_setting.timeout_seconds': 'timeoutSeconds',
  'safeguard_setting.auto_timeout_seconds': 'autoTimeoutSeconds',
  'safeguard_setting.auto_rate_per_min': 'autoRatePerMin',
  'safeguard_setting.max_tokens': 'maxTokens',
  'safeguard_setting.prompt': 'prompt',
  'safeguard_setting.transcript_chars': 'transcriptChars',
  'safeguard_setting.entry_chars': 'entryChars',
  'safeguard_setting.tool_result_chars': 'toolResultChars',
  'safeguard_setting.flagged_action': 'flaggedAction',
}

function createSchema(t: TFunction, systemOneModels: readonly string[]) {
  const rangeMessage = (min: number, max: number) =>
    t('Enter a value between {{min}} and {{max}}.', { min, max })
  return z
    .object({
      enabled: z.boolean(),
      backend: z.enum(['systemone', 'llm']),
      fallbackToLlm: z.boolean(),
      model: z.string(),
      group: z.string(),
      timeoutSeconds: z
        .number()
        .int()
        .min(1, rangeMessage(1, 300))
        .max(300, rangeMessage(1, 300)),
      autoTimeoutSeconds: z
        .number()
        .int()
        .min(1, rangeMessage(1, 60))
        .max(60, rangeMessage(1, 60)),
      autoRatePerMin: z
        .number()
        .int()
        .min(0, rangeMessage(0, 100000))
        .max(100000, rangeMessage(0, 100000)),
      maxTokens: z
        .number()
        .int()
        .min(64, rangeMessage(64, 32768))
        .max(32768, rangeMessage(64, 32768)),
      prompt: z.string(),
      transcriptChars: z
        .number()
        .int()
        .min(1000, rangeMessage(1000, 200000))
        .max(200000, rangeMessage(1000, 200000)),
      entryChars: z
        .number()
        .int()
        .min(100, rangeMessage(100, 20000))
        .max(20000, rangeMessage(100, 20000)),
      toolResultChars: z
        .number()
        .int()
        .min(0, rangeMessage(0, 20000))
        .max(20000, rangeMessage(0, 20000)),
      flaggedAction: z.enum(['annotate', 'block']),
    })
    .superRefine((values, context) => {
      if (values.backend === 'systemone') {
        if (!systemOneModels.includes(values.model)) {
          context.addIssue({
            code: 'custom',
            path: ['model'],
            message: t(
              'The selected model does not expose the System One endpoint.'
            ),
          })
        }
        if (values.prompt.trim() !== '') {
          context.addIssue({
            code: 'custom',
            path: ['prompt'],
            message: t('A custom prompt applies only to the LLM backend.'),
          })
        }
        return
      }
      if (values.model.trim() === '') {
        context.addIssue({
          code: 'custom',
          path: ['model'],
          message: t('Enter a model for the LLM backend.'),
        })
      }
      if (values.group.trim() === '') {
        context.addIssue({
          code: 'custom',
          path: ['group'],
          message: t('Enter a group for the LLM backend.'),
        })
      }
    })
}

function toFormValues(
  defaults: SafeguardClassifierDefaults
): SafeguardFormValues {
  return {
    enabled: Boolean(defaults[OPTION_KEYS.enabled]),
    backend: defaults[OPTION_KEYS.backend] === 'llm' ? 'llm' : 'systemone',
    fallbackToLlm: Boolean(defaults[OPTION_KEYS.fallbackToLlm]),
    model: String(defaults[OPTION_KEYS.model]),
    group: String(defaults[OPTION_KEYS.group]),
    timeoutSeconds: Number(defaults[OPTION_KEYS.timeoutSeconds]),
    autoTimeoutSeconds: Number(defaults[OPTION_KEYS.autoTimeoutSeconds]),
    autoRatePerMin: Number(defaults[OPTION_KEYS.autoRatePerMin]),
    maxTokens: Number(defaults[OPTION_KEYS.maxTokens]),
    prompt: String(defaults[OPTION_KEYS.prompt]),
    transcriptChars: Number(defaults[OPTION_KEYS.transcriptChars]),
    entryChars: Number(defaults[OPTION_KEYS.entryChars]),
    toolResultChars: Number(defaults[OPTION_KEYS.toolResultChars]),
    flaggedAction:
      defaults[OPTION_KEYS.flaggedAction] === 'block' ? 'block' : 'annotate',
  }
}

function toOptionUpdates(values: SafeguardFormValues): UpdateOptionRequest[] {
  return (Object.keys(FIELD_BY_OPTION) as OptionKey[]).map((key) => ({
    key,
    value: values[FIELD_BY_OPTION[key]],
  }))
}

type ModelCatalog = {
  names: string[]
  systemOneNames: string[]
}

function modelEndpoints(model: Model): string[] {
  return model.supported_endpoints ?? []
}

async function fetchModelCatalog(): Promise<ModelCatalog> {
  const names: string[] = []
  const systemOneNames: string[] = []
  for (let page = 1; page <= MODEL_PAGE_LIMIT; page += 1) {
    const response = requireServerSuccess(
      await getModels({
        include_channel_models: true,
        p: page,
        page_size: MODEL_PAGE_SIZE,
      })
    )
    const items = response.data?.items ?? []
    for (const item of items) {
      names.push(item.model_name)
      if (modelEndpoints(item).includes(SYSTEM_ONE_ENDPOINT)) {
        systemOneNames.push(item.model_name)
      }
    }
    const total = response.data?.total ?? names.length
    if (items.length === 0 || names.length >= total) break
  }
  return { names, systemOneNames }
}

type SwitchPolicyFieldProps = {
  control: Control<SafeguardFormValues>
  name: 'enabled' | 'fallbackToLlm'
  label: string
  description: string
}

function SwitchPolicyField(props: SwitchPolicyFieldProps) {
  return (
    <FormField
      control={props.control}
      name={props.name}
      render={({ field }) => (
        <SettingsSwitchItem>
          <SettingsSwitchContent>
            <FormLabel>{props.label}</FormLabel>
            <FormDescription>{props.description}</FormDescription>
          </SettingsSwitchContent>
          <FormControl>
            <Switch
              name={field.name}
              checked={field.value}
              onCheckedChange={field.onChange}
            />
          </FormControl>
        </SettingsSwitchItem>
      )}
    />
  )
}

type NumberPolicyFieldProps = {
  control: Control<SafeguardFormValues>
  name: NumberFieldName
  label: string
  description: string
  min: number
  max: number
  disabled?: boolean
}

function NumberPolicyField(props: NumberPolicyFieldProps) {
  return (
    <FormField
      control={props.control}
      name={props.name}
      render={({ field }) => (
        <FormItem>
          <FormLabel>{props.label}</FormLabel>
          <FormControl>
            <Input
              type='number'
              min={props.min}
              max={props.max}
              step={1}
              disabled={props.disabled}
              {...safeNumberFieldProps(
                field as ControllerRenderProps<
                  SafeguardFormValues,
                  NumberFieldName
                >
              )}
            />
          </FormControl>
          <FormDescription>{props.description}</FormDescription>
          <FormMessage />
        </FormItem>
      )}
    />
  )
}

type Verdict = { flagged: boolean; explanation?: string }
type SelfTestPayload = { verdicts: Record<string, Verdict>; elapsed_ms: number }
type SelfTestResponse = {
  success: boolean
  message?: string
  data?: SelfTestPayload
}

type SelfTestPanelProps = {
  model: string
  group: string
  backend: Backend
  prompt: string
}

function SelfTestPanel(props: SelfTestPanelProps) {
  const { t } = useTranslation()
  const [error, setError] = useState('')
  const [result, setResult] = useState<SelfTestPayload>()
  const test = useMutation({
    mutationFn: async () => {
      const response = await api.post<SelfTestResponse>(
        '/api/option/safeguard_classifier/test',
        {
          model: props.model,
          group: props.group,
          backend: props.backend,
          prompt: props.prompt,
        },
        { skipErrorHandler: true, skipBusinessError: true }
      )
      return requireServerSuccess(response.data)
    },
  })

  async function runTest() {
    setError('')
    setResult(undefined)
    try {
      const response = await test.mutateAsync()
      setResult(response.data)
    } catch (cause) {
      markServerErrorHandled(cause)
      setError(getServerErrorMessage(cause, t('Self test failed')))
    }
  }

  const verdicts = Object.entries(result?.verdicts ?? {})

  return (
    <section className='flex min-w-0 flex-col gap-3' aria-live='polite'>
      <div className='flex flex-wrap items-center gap-3'>
        <Button
          type='button'
          variant='outline'
          onClick={() => void runTest()}
          disabled={test.isPending}
        >
          {test.isPending ? t('Testing...') : t('Run self test')}
        </Button>
        {result ? (
          <span className='text-muted-foreground text-sm'>
            {t('Completed in {{ms}} ms', { ms: result.elapsed_ms })}
          </span>
        ) : null}
      </div>
      {error ? (
        <Alert variant='destructive'>
          <AlertTitle>{t('Self test failed')}</AlertTitle>
          <AlertDescription>{error}</AlertDescription>
        </Alert>
      ) : null}
      {verdicts.length > 0 ? (
        <ul className='flex flex-col gap-2'>
          {verdicts.map(([callId, verdict]) => (
            <li
              key={callId}
              className='flex flex-col gap-1 rounded-lg border p-3'
            >
              <div className='flex flex-wrap items-center gap-2'>
                <code className='text-xs break-all'>{callId}</code>
                <Badge variant={verdict.flagged ? 'destructive' : 'secondary'}>
                  {verdict.flagged ? t('Flagged') : t('Not flagged')}
                </Badge>
              </div>
              {verdict.explanation ? (
                <p className='text-muted-foreground text-sm'>
                  {verdict.explanation}
                </p>
              ) : null}
            </li>
          ))}
        </ul>
      ) : null}
    </section>
  )
}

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

  const schema = useMemo(
    () => createSchema(t, catalog.data?.systemOneNames ?? []),
    [t, catalog.data]
  )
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
  const model = useWatch({ control: form.control, name: 'model' })
  const group = useWatch({ control: form.control, name: 'group' })
  const prompt = useWatch({ control: form.control, name: 'prompt' })
  const isLlm = backend === 'llm'

  const modelOptions = isLlm
    ? (catalog.data?.names ?? [])
    : (catalog.data?.systemOneNames ?? [])

  const save = useMutation({
    mutationFn: async (values: SafeguardFormValues) => {
      const response = await api.put<UpdateOptionResponse>(
        '/api/option/batch',
        { options: toOptionUpdates(values) }
      )
      return requireServerSuccess(response.data)
    },
  })

  const submit = form.handleSubmit(async (values) => {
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

  function changeBackend(next: string) {
    const nextBackend: Backend = next === 'llm' ? 'llm' : 'systemone'
    form.setValue('backend', nextBackend, { shouldDirty: true })
    const systemOneNames = catalog.data?.systemOneNames ?? []
    if (
      nextBackend === 'systemone' &&
      !systemOneNames.includes(form.getValues('model'))
    ) {
      form.setValue('model', '', { shouldDirty: true })
    }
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
                    'System One only accepts models registered with the systemone endpoint. The LLM backend sends one Chat completion per judgement.'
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

          <FormField
            control={form.control}
            name='model'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Judge model')}</FormLabel>
                <FormControl>
                  <NativeSelect
                    {...field}
                    disabled={catalog.isPending}
                    aria-label={t('Judge model')}
                  >
                    <NativeSelectOption value=''>
                      {t('Select a model')}
                    </NativeSelectOption>
                    {modelOptions.map((name) => (
                      <NativeSelectOption key={name} value={name}>
                        {name}
                      </NativeSelectOption>
                    ))}
                  </NativeSelect>
                </FormControl>
                <FormDescription>
                  {isLlm
                    ? t('Any enabled model in the selected group.')
                    : t('Only models with the systemone endpoint type.')}
                </FormDescription>
                <FormMessage />
              </FormItem>
            )}
          />

          <FormField
            control={form.control}
            name='group'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Group')}</FormLabel>
                <FormControl>
                  <GroupNameSelect
                    options={groups.data ?? []}
                    value={field.value || null}
                    placeholder={t('Select a group')}
                    onValueChange={field.onChange}
                    className='w-full'
                  />
                </FormControl>
                <FormDescription>
                  {t('The judge is selected from this group.')}
                </FormDescription>
                <FormMessage />
              </FormItem>
            )}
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

          {isLlm ? (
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
                      'Applies to the LLM backend only. A non-empty prompt is refused for the System One backend.'
                    )}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />
          ) : null}

          <div className='flex flex-col gap-3 lg:col-span-2'>
            <SelfTestPanel
              model={model}
              group={group}
              backend={backend}
              prompt={isLlm ? prompt : ''}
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

function isBlockChoice(action: string): boolean {
  return action === 'block'
}
