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
import { useMutation } from '@tanstack/react-query'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import type { z } from 'zod'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Input } from '@/components/ui/input'
import { Textarea } from '@/components/ui/textarea'

import {
  reviewBatch,
  reviewInputs,
  type BatchReview,
  type ReviewAction,
} from '../lib/batch-review'

export type Selection = { row: BatchReview; action: ReviewAction }

export function ReviewConfirmation(props: {
  selection: Selection
  title: string
  close: () => void
  complete: () => void
}) {
  const { t } = useTranslation()
  const { row, action } = props.selection
  const form = useForm<z.infer<typeof reviewInputs>>({
    resolver: zodResolver(reviewInputs),
  })
  const mutation = useMutation({
    mutationFn: reviewBatch,
    retry: false,
    onSuccess: () => {
      toast.success(t('Operation successful'))
      props.complete()
    },
  })
  const submit = form.handleSubmit((values) => {
    const change = {
      operation_id: row.operation_id,
      action,
      reason: values.reason,
    }
    if (action === 'link') {
      if (!values.batch_id?.startsWith(`batch-${row.channel_id}-`)) {
        form.setError('batch_id', { type: 'prefix' })
        return
      }
      mutation.mutate({ ...change, batch_id: values.batch_id })
    } else if (action === 'settle') {
      if (!values.actual) {
        form.setError('actual', { type: 'required' })
        return
      }
      mutation.mutate({ ...change, actual: Number(values.actual) })
    } else mutation.mutate(change)
  })
  return (
    <ConfirmDialog
      open
      onOpenChange={(open) => {
        if (!open && !mutation.isPending) props.close()
      }}
      title={props.title}
      desc={
        <code className='break-all'>{row.batch_id ?? row.operation_id}</code>
      }
      destructive={action !== 'link'}
      isLoading={mutation.isPending}
      confirmText={t('Confirm')}
      handleConfirm={() => void submit()}
    >
      {action === 'link' && (
        <label>
          {t('Batch ID')}
          <Input
            disabled={mutation.isPending}
            placeholder={`batch-${row.channel_id}-…`}
            maxLength={255}
            aria-invalid={!!form.formState.errors.batch_id}
            {...form.register('batch_id')}
          />
        </label>
      )}
      {action === 'settle' && (
        <label>
          {t('Actual charge (quota units)')}
          <Input
            disabled={mutation.isPending}
            inputMode='numeric'
            aria-invalid={!!form.formState.errors.actual}
            {...form.register('actual')}
          />
        </label>
      )}
      <label>
        {t('Confirmation reason')}
        <Textarea
          disabled={mutation.isPending}
          maxLength={2000}
          aria-invalid={!!form.formState.errors.reason}
          {...form.register('reason')}
        />
      </label>
      {Object.keys(form.formState.errors).length > 0 && (
        <p role='alert'>{t('Check the highlighted fields.')}</p>
      )}
      {mutation.isError && <p role='alert'>{t('Operation failed')}</p>}
    </ConfirmDialog>
  )
}
