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
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Combobox } from '@/components/ui/combobox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import { getServerErrorMessage } from '@/lib/server-error-message'

import {
  bindExtension,
  type BindingInput,
  type PluginBinding,
  type PluginRelease,
} from '../api'
import { parseConfig } from '../lib/extension-config'
import { ExtensionSample } from './extension-sample'

type Props = {
  release: PluginRelease
  versions: PluginRelease[]
  binding?: PluginBinding
  onClose: () => void
}

export function ExtensionDialog({
  release,
  versions,
  binding,
  onClose,
}: Props) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const { register, handleSubmit, setValue, watch } = useForm({
    defaultValues: {
      release_id: release.id,
      name: binding?.name ?? '',
      config: binding ? '' : '{}',
      channel_id: binding?.channel_id || '',
      model: binding?.model ?? '',
      enabled: binding?.enabled ?? false,
    },
  })
  const [pending, setPending] = useState<BindingInput>()
  const [error, setError] = useState('')
  const mutation = useMutation({
    mutationFn: bindExtension,
    gcTime: 0,
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: ['plugin-extensions'] })
      onClose()
    },
  })
  const selectedID = watch('release_id')
  const active = versions.find((item) => item.id === selectedID) ?? release
  const provider = active.kind === 'provider'
  const configText = watch('config').trim()
  const config = parseConfig(configText || '{}')
  const submit = handleSubmit((values) => {
    setError('')
    if (!config) return setError(t('Enter a JSON object'))
    const channel = Number(values.channel_id)
    if (
      !Number.isSafeInteger(channel) ||
      channel < 0 ||
      (values.enabled && provider && !channel)
    ) {
      return setError(t('Invalid channel ID'))
    }
    if (values.enabled && !channel && !values.model.trim()) {
      return setError(t('Select a model or channel'))
    }
    if (!values.name.trim()) return setError(t('Name is required'))
    setPending({
      id: binding?.id,
      name: values.name.trim(),
      release_id: values.release_id,
      model: values.model.trim(),
      channel_id: channel,
      enabled: values.enabled,
      ...(configText ? { config } : {}),
    })
  })
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !mutation.isPending) onClose()
      }}
      title={binding ? t('Edit instance') : t('Add instance')}
      description={`${active.key} · ${active.kind}`}
      bodyClassName='space-y-3'
      footer={
        <Button
          form='plugin-binding'
          type='submit'
          disabled={mutation.isPending}
        >
          {t('Save')}
        </Button>
      }
    >
      <form
        id='plugin-binding'
        onSubmit={submit}
        className='space-y-3'
        onChange={() => setError('')}
      >
        <Label htmlFor='instance-name'>{t('Name')}</Label>
        <Input
          id='instance-name'
          {...register('name')}
          required
          maxLength={128}
        />
        <Combobox
          aria-label={t('Select version')}
          value={String(active.id)}
          disabled={versions.length < 2}
          options={versions.map((item) => ({
            label: item.version,
            value: String(item.id),
          }))}
          onValueChange={(value) => {
            if (value) setValue('release_id', Number(value))
          }}
        />
        <div className='grid gap-3 sm:grid-cols-2'>
          <div className='space-y-2'>
            <Label htmlFor='instance-channel'>
              {t('Channel ID')}
              {provider && ` · ${t('Advanced Custom')}`}
            </Label>
            <Input
              type='number'
              step={1}
              min={0}
              id='instance-channel'
              {...register('channel_id')}
            />
          </div>
          <div className='space-y-2'>
            <Label htmlFor='instance-model'>{t('Model')}</Label>
            <Input id='instance-model' {...register('model')} maxLength={255} />
          </div>
        </div>
        <Label htmlFor='instance-config'>{t('Configuration')}</Label>
        <Textarea
          className='font-mono text-xs'
          id='instance-config'
          {...register('config')}
          spellCheck={false}
          placeholder={
            binding ? t('Leave blank to keep existing settings') : '{}'
          }
        />
        <Label>
          <Switch
            checked={watch('enabled')}
            onCheckedChange={(checked) => setValue('enabled', checked)}
          />
          {t('Enabled')}
        </Label>
        {(error || mutation.isError) && (
          <p role='alert' className='text-destructive'>
            {error || getServerErrorMessage(mutation.error)}
          </p>
        )}
      </form>
      <ExtensionSample key={active.id} release={active} config={config} />
      <ConfirmDialog
        open={!!pending}
        onOpenChange={(open) => {
          if (!open) setPending(undefined)
        }}
        title={t('Confirm permissions')}
        confirmText={t('Confirm')}
        desc={
          <div className='space-y-1 break-all'>
            <p>
              {active.key} · v{active.version} · {pending?.name} ·{' '}
              {pending?.enabled ? t('Enabled') : t('Disabled')}
            </p>
            <p>
              {t('Channel ID')} {pending?.channel_id || '—'} · {t('Model')}{' '}
              {pending?.model || '—'}
            </p>
            <p>
              {t(
                'Plugins can access channel credentials. Review the source and differences before installing.'
              )}
            </p>
          </div>
        }
        handleConfirm={() => {
          if (pending) mutation.mutate(pending)
          setPending(undefined)
        }}
      />
    </Dialog>
  )
}
