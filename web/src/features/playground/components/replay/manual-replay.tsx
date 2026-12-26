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
import { useEffect, useId, useRef, useState } from 'react'
import { Controller, useForm, useFormContext } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { JsonCodeEditor } from '@/components/json-code-editor'
import { Button } from '@/components/ui/button'
import { Field, FieldError, FieldLabel } from '@/components/ui/field'
import { Form } from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { handleServerError } from '@/lib/handle-server-error'

import { buildCurlCommand } from '../../lib/curl-builder'
import type { ReplaySnapshot } from '../../lib/replay-api'
import {
  manualSchema,
  sendManual,
  type ManualRequest,
  type ManualResponse,
} from '../../lib/replay-request'
import { PlaygroundGroupSelect } from '../shared/playground-group-select'
import { ResponseViewer } from '../shared/response-viewer'
import { WorkbenchLayout } from '../shared/workbench-layout'
import { SnapshotDiff } from './snapshot-diff'

function RequestFields({ path }: { path: string }) {
  const { t } = useTranslation()
  const id = useId()
  const {
    control,
    register,
    formState: { isSubmitting, errors },
  } = useFormContext<ManualRequest>()
  return (
    <>
      <code className='text-xs break-all'>{path}</code>
      <div className='grid gap-3 sm:grid-cols-2'>
        <Controller
          control={control}
          name='group'
          render={({ field }) => (
            <PlaygroundGroupSelect
              value={field.value}
              onChange={field.onChange}
              allGroups
              disabled={isSubmitting}
            />
          )}
        />
        <Field>
          <FieldLabel htmlFor={id}>{t('Channel ID (optional)')}</FieldLabel>
          <Input
            id={id}
            inputMode='numeric'
            autoComplete='off'
            disabled={isSubmitting}
            aria-invalid={!!errors.channel}
            {...register('channel')}
          />
          {errors.channel && (
            <FieldError>{t('Enter a positive integer.')}</FieldError>
          )}
        </Field>
      </div>
      <Controller
        control={control}
        name='body'
        render={({ field }) => (
          <Field>
            <FieldLabel htmlFor={`${id}-body`}>
              {t('Sanitized request')}
            </FieldLabel>
            <JsonCodeEditor
              id={`${id}-body`}
              ariaLabel={t('Sanitized request')}
              heightClassName='h-80'
              disabled={isSubmitting}
              value={field.value}
              onChange={field.onChange}
              textareaRef={field.ref}
              aria-invalid={!!errors.body}
            />
            {errors.body && (
              <FieldError>
                {t('Enter a JSON object without the group field.')}
              </FieldError>
            )}
          </Field>
        )}
      />
    </>
  )
}

export function ManualReplay(props: {
  snapshot: ReplaySnapshot
  path: string
  body: string
}) {
  const { t } = useTranslation()
  const pending = useRef<AbortController | null>(null)
  const [result, setResult] = useState<ManualResponse>()
  const [curl, setCurl] = useState('')
  const form = useForm<ManualRequest>({
    defaultValues: { body: props.body, channel: '', group: '' },
    resolver: zodResolver(manualSchema),
  })
  useEffect(() => () => pending.current?.abort(), [])
  const send = form.handleSubmit(async (draft) => {
    if (pending.current) return
    const controller = new AbortController()
    pending.current = controller
    setResult(undefined)
    const path = props.path.replace(
      /^\/pg\//,
      props.path.startsWith('/pg/v1beta/') ? '/' : '/v1/'
    )
    setCurl(
      buildCurlCommand({
        path,
        baseUrl: window.location.origin,
        payload: JSON.parse(draft.body),
      })
    )
    try {
      const answer = await sendManual(props.snapshot, draft, controller.signal)
      if (!controller.signal.aborted) setResult(answer)
    } catch (error) {
      if (!controller.signal.aborted) {
        handleServerError(error, t('Request failed'))
      }
    } finally {
      pending.current = null
    }
  })
  return (
    <WorkbenchLayout
      request={
        <Form {...form}>
          <RequestFields path={props.path} />
          <div className='flex flex-wrap gap-2'>
            <Button
              type='button'
              onClick={() => void send()}
              disabled={form.formState.isSubmitting}
            >
              {t('Send request')}
            </Button>
            {form.formState.isSubmitting && (
              <Button
                type='button'
                variant='outline'
                onClick={() => pending.current?.abort()}
              >
                {t('Stop')}
              </Button>
            )}
          </div>
        </Form>
      }
      response={
        <>
          <SnapshotDiff snapshot={props.snapshot} />
          <ResponseViewer
            pending={form.formState.isSubmitting}
            response={result}
            body={result?.body}
            curl={curl}
            formatted={
              result && (
                <pre className='max-h-96 overflow-auto text-xs break-all whitespace-pre-wrap'>
                  {result.body}
                </pre>
              )
            }
          />
        </>
      }
    />
  )
}
