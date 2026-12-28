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
import { useState } from 'react'
import { Controller, useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { JsonCodeEditor } from '@/components/json-code-editor'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'

import { useUpdateOptions } from '../auth/use-update-options'
import { useSystemOptions } from '../hooks/use-system-options'

const keys = {
  sora: 'task_pricing_setting.sora_size_ratio',
  vertex: 'task_pricing_setting.vertex_resolution_4k_ratio',
}

function ratioMap(pattern: RegExp) {
  const prices = z.record(z.string().regex(pattern), z.number().positive())
  return z.string().refine((value) => {
    try {
      return prices.safeParse(JSON.parse(value)).success
    } catch {
      return false
    }
  })
}
const schema = z.object({
  sora: ratioMap(/^[1-9]\d*x[1-9]\d*$/),
  vertex: ratioMap(/^\S+$/),
})
type Values = z.infer<typeof schema>

function TaskRatioForm(props: { defaults: Values; close: () => void }) {
  const { t } = useTranslation()
  const save = useUpdateOptions()
  const form = useForm<Values>({
    resolver: zodResolver(schema),
    defaultValues: props.defaults,
  })
  const submit = form.handleSubmit((values) => {
    save.mutate(
      {
        options: [
          { key: keys.sora, value: values.sora },
          { key: keys.vertex, value: values.vertex },
        ],
      },
      { onSuccess: props.close }
    )
  })
  const labels = {
    sora: t('Sora size multipliers'),
    vertex: t('Vertex 4K model multipliers'),
  }
  return (
    <form className='grid gap-4' onSubmit={submit}>
      <p className='text-muted-foreground text-sm'>
        {t('Only applies to legacy ratio pricing.')}
      </p>
      {(['sora', 'vertex'] as const).map((name) => (
        <Controller
          key={name}
          name={name}
          control={form.control}
          render={({ field, fieldState }) => (
            <div className='grid gap-2'>
              <span className='font-medium'>{labels[name]}</span>
              <JsonCodeEditor
                value={field.value}
                onChange={field.onChange}
                ariaLabel={labels[name]}
                aria-invalid={fieldState.invalid}
                textareaRef={field.ref}
                disabled={save.isPending}
                heightClassName='h-36 min-h-36 max-h-36'
              />
              {fieldState.invalid && (
                <p role='alert' className='text-destructive text-sm'>
                  {t('Enter a JSON object with positive multipliers.')}
                </p>
              )}
            </div>
          )}
        />
      ))}
      <Button
        className='justify-self-end'
        type='submit'
        disabled={save.isPending || !form.formState.isDirty}
      >
        {t('Save')}
      </Button>
    </form>
  )
}

function TaskRatioOptions(props: { close: () => void }) {
  const query = useSystemOptions()
  const sora = query.data?.data.find(
    (option) => option.key === keys.sora
  )?.value
  const vertex = query.data?.data.find(
    (option) => option.key === keys.vertex
  )?.value
  if (query.isPending) return <LoadingState />
  if (query.isError || sora === undefined || vertex === undefined) {
    return <ErrorState onRetry={() => void query.refetch()} />
  }
  return <TaskRatioForm defaults={{ sora, vertex }} close={props.close} />
}

export function TaskRatioDialog() {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  return (
    <Dialog
      open={open}
      onOpenChange={setOpen}
      title={t('Video multipliers')}
      trigger={
        <Button variant='outline' size='sm'>
          {t('Video multipliers')}
        </Button>
      }
    >
      {open && <TaskRatioOptions close={() => setOpen(false)} />}
    </Dialog>
  )
}
