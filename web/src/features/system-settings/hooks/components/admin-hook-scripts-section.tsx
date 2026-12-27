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

import { Form } from '@/components/ui/form'
import { api } from '@/lib/api'
import {
  getServerErrorMessage,
  requireServerSuccess,
} from '@/lib/server-error-message'

import { SettingsForm } from '../../components/settings-form-layout'
import { SettingsPageFormActions } from '../../components/settings-page-context'
import { SettingsSection } from '../../components/settings-section'
import { HookJSEditor } from '../../models/hookjs-editor'
import type { UpdateOptionResponse } from '../../types'

export type AdminHookScriptsDefaults = {
  'global.hookjs': string
}

type HookScriptsValues = {
  hookjs: string
}

function formValues(defaults: AdminHookScriptsDefaults): HookScriptsValues {
  return { hookjs: defaults['global.hookjs'] || '{}' }
}

export function AdminHookScriptsSection(props: {
  defaultValues: AdminHookScriptsDefaults
}) {
  const { t } = useTranslation()
  const initial = useMemo(
    () => formValues(props.defaultValues),
    [props.defaultValues]
  )
  const form = useForm<HookScriptsValues>({ defaultValues: initial })
  const { reset } = form

  useEffect(() => {
    reset(formValues(props.defaultValues), { keepDirtyValues: true })
  }, [props.defaultValues, reset])

  const save = useMutation({
    mutationFn: async (values: HookScriptsValues) => {
      let hookjs: unknown
      try {
        hookjs = JSON.parse(values.hookjs || '{}')
      } catch {
        throw new Error(t('The Hook setting is not valid JSON.'))
      }
      const response = await api.put<UpdateOptionResponse>(
        '/api/option/hookjs',
        { hookjs }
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
    <SettingsSection title={t('Hook scripts')}>
      <p className='text-muted-foreground text-sm'>
        {t('hooks.scripts.intro')}
      </p>
      <Form {...form}>
        <SettingsForm onSubmit={submit} noValidate>
          <HookJSEditor
            control={form.control}
            name='hookjs'
            label={t('Hook scripts')}
            description={t('hooks.scripts.rules')}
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
