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
import { useEffect, useMemo, useState } from 'react'
import { useForm, type ControllerRenderProps } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { MultiSelect } from '@/components/multi-select'
import {
  Form,
  FormControl,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { getGroups } from '@/features/users/api'
import {
  getServerErrorMessage,
  requireServerSuccess,
} from '@/lib/server-error-message'

import { updateSystemOption } from '../../api'
import {
  SettingsForm,
  SettingsFormGrid,
  SettingsSwitchField,
} from '../../components/settings-form-layout'
import { SettingsPageFormActions } from '../../components/settings-page-context'
import { SettingsSection } from '../../components/settings-section'
import type { UserHookSettingsDefaults } from '../user-hook-settings-defaults'
import {
  userHookFormValues,
  userHookOptionUpdates,
} from '../user-hook-settings-options'
import {
  createUserHookSettingsSchema,
  type UserHookSettingsValues,
} from '../user-hook-settings-schema'

type NumberFieldName = 'maxScriptsPerUser' | 'maxScriptBytes' | 'timeoutMs'

type NumberFieldConfig = {
  name: NumberFieldName
  label: string
  description: string
  min: number
  max: number
}

const NUMBER_FIELDS: NumberFieldConfig[] = [
  {
    name: 'maxScriptsPerUser',
    label: 'Scripts per user',
    description: 'Maximum number of scripts per user.',
    min: 1,
    max: 100,
  },
  {
    name: 'maxScriptBytes',
    label: 'Max script bytes',
    description: 'Source bytes accepted for one script.',
    min: 1024,
    max: 32768,
  },
  {
    name: 'timeoutMs',
    label: 'Hook timeout (ms)',
    description: 'Milliseconds allowed for one script run.',
    min: 10,
    max: 1000,
  },
]

const SWITCH_FIELDS: Array<{
  name:
    | 'allowModelRewrite'
    | 'allowRespond'
    | 'allowRoutingHints'
    | 'allowSearch'
    | 'allowFetch'
    | 'allowSafeguard'
  label: string
  description: string
}> = [
  {
    name: 'allowModelRewrite',
    label: 'Allow model rewrite',
    description: 'Scripts may change the requested model.',
  },
  {
    name: 'allowRespond',
    label: 'Allow direct replies',
    description: 'Scripts may answer without calling a model.',
  },
  {
    name: 'allowRoutingHints',
    label: 'Allow routing hints',
    description: 'Scripts may suggest a channel or group.',
  },
  {
    name: 'allowSearch',
    label: 'Allow gateway search',
    description: 'Scripts may call gateway web search.',
  },
  {
    name: 'allowFetch',
    label: 'Allow page fetch',
    description: 'Scripts may fetch pages through the gateway.',
  },
  {
    name: 'allowSafeguard',
    label: 'Allow content review',
    description: 'Scripts may call the safeguard classifier.',
  },
]

type UserHookNumberFieldProps = {
  config: NumberFieldConfig
  field: ControllerRenderProps<UserHookSettingsValues, NumberFieldName>
}

// StringNumberField keeps an empty draft without writing it as a numeric
// value, so a user can replace the whole number instead of appending to it.
function StringNumberField(props: {
  field: ControllerRenderProps<UserHookSettingsValues, NumberFieldName>
  labelId: string
  min: number
  max: number
}) {
  const [draft, setDraft] = useState(() => String(props.field.value))
  const change = (next: string) => {
    setDraft(next)
    const value = Number(next)
    if (/^\d+$/.test(next) && Number.isSafeInteger(value)) {
      props.field.onChange(value)
    }
  }
  return (
    <Input
      aria-labelledby={props.labelId}
      name={props.field.name}
      value={draft}
      onChange={(event) => change(event.target.value)}
      onBlur={() => {
        setDraft(String(props.field.value))
        props.field.onBlur()
      }}
      ref={props.field.ref}
      type='text'
      inputMode='numeric'
      min={props.min}
      max={props.max}
    />
  )
}

function UserHookNumberField(props: UserHookNumberFieldProps) {
  const { t } = useTranslation()
  const labelId = `user_hook.${props.config.name}-label`
  return (
    <FormItem>
      <FormLabel id={labelId}>{t(props.config.label)}</FormLabel>
      <FormControl>
        <StringNumberField
          field={props.field}
          labelId={labelId}
          min={props.config.min}
          max={props.config.max}
        />
      </FormControl>
      <p className='text-muted-foreground text-xs'>
        {t(props.config.description)}
      </p>
      <FormMessage />
    </FormItem>
  )
}

export function UserHookSettingsCard(props: {
  defaultValues: UserHookSettingsDefaults
}) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const save = useMutation({
    mutationFn: async (updates: ReturnType<typeof userHookOptionUpdates>) => {
      for (const update of updates) {
        requireServerSuccess(await updateSystemOption(update))
      }
    },
  })
  const groupsQuery = useQuery({
    queryKey: ['groups'],
    queryFn: async () => requireServerSuccess(await getGroups()).data ?? [],
    staleTime: 5 * 60 * 1000,
  })
  const schema = useMemo(() => createUserHookSettingsSchema(t), [t])
  const initial = useMemo(
    () => userHookFormValues(props.defaultValues),
    [props.defaultValues]
  )
  const form = useForm<UserHookSettingsValues>({
    resolver: zodResolver(schema),
    mode: 'onChange',
    defaultValues: initial,
  })
  const { reset } = form
  const allowedGroups = form.watch('allowedGroups')

  useEffect(() => {
    reset(userHookFormValues(props.defaultValues), {
      keepDirtyValues: true,
    })
  }, [props.defaultValues, reset])

  const groupOptions = useMemo(() => {
    const names = new Set([
      ...(groupsQuery.data ?? []),
      ...(allowedGroups ?? []),
    ])
    return [...names]
      .sort((left, right) => left.localeCompare(right))
      .map((name) => ({ label: name, value: name }))
  }, [allowedGroups, groupsQuery.data])

  const submit = form.handleSubmit(async (values) => {
    const updates = userHookOptionUpdates(props.defaultValues, values)
    if (updates.length === 0) return
    try {
      await save.mutateAsync(updates)
    } catch (cause) {
      toast.error(getServerErrorMessage(cause, t('Failed to update setting')))
      return
    }
    reset(values)
    void queryClient.invalidateQueries({ queryKey: ['system-options'] })
    void queryClient.invalidateQueries({ queryKey: ['user-hook-guardrails'] })
    toast.success(t('Setting updated successfully'))
  })

  return (
    <SettingsSection title={t('User Hook')}>
      <p className='text-muted-foreground text-sm'>
        {t('Permissions apply to every user script.')}
      </p>
      <Form {...form}>
        <SettingsForm onSubmit={submit} noValidate>
          <SettingsFormGrid>
            <FormField
              control={form.control}
              name='enabled'
              render={({ field }) => (
                <div data-settings-form-span='full'>
                  <SettingsSwitchField
                    controlId='user_hook.enabled'
                    checked={field.value}
                    onCheckedChange={field.onChange}
                    label={t('Enable User Hook')}
                    description={t(
                      'Allow enabled API keys in the selected groups to run user scripts.'
                    )}
                  />
                </div>
              )}
            />
            {NUMBER_FIELDS.map((item) => (
              <FormField
                key={item.name}
                control={form.control}
                name={item.name}
                render={({ field }) => (
                  <UserHookNumberField config={item} field={field} />
                )}
              />
            ))}
            <FormField
              control={form.control}
              name='allowedGroups'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Allowed groups')}</FormLabel>
                  <FormControl>
                    <MultiSelect
                      id={field.name}
                      options={groupOptions}
                      selected={field.value}
                      onChange={field.onChange}
                      allowCreate
                      emptyText={t('No matching groups')}
                      placeholder={t('Allowed groups')}
                    />
                  </FormControl>
                  <FormMessage />
                  <p className='text-muted-foreground text-xs'>
                    {t('All groups when empty')}
                  </p>
                </FormItem>
              )}
            />
          </SettingsFormGrid>
          <div
            data-settings-form-span='full'
            className='grid gap-2 lg:grid-cols-2'
          >
            {SWITCH_FIELDS.map((item) => (
              <div key={item.name}>
                <FormField
                  control={form.control}
                  name={item.name}
                  render={({ field }) => (
                    <SettingsSwitchField
                      controlId={`user_hook.${item.name}`}
                      checked={field.value}
                      onCheckedChange={field.onChange}
                      label={t(item.label)}
                      description={t(item.description)}
                    />
                  )}
                />
              </div>
            ))}
          </div>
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
