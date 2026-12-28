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
import { FingerprintIcon } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ZodError } from 'zod'

import { PromptInputButton } from '@/components/ai-elements/prompt-input'
import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { toIntlLocale } from '@/i18n/languages'
import { markServerErrorHandled } from '@/lib/handle-server-error'
import { getServerErrorMessage } from '@/lib/server-error-message'

import {
  runFingerprint,
  type FingerprintResult,
  type FingerprintTarget,
} from '../lib/dubias'

function Ranking(props: { result: FingerprintResult }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const result = props.result
  const percent = new Intl.NumberFormat(locale, {
    style: 'percent',
    maximumFractionDigits: 1,
  })
  const date = new Date(result.built_at).toLocaleDateString(locale)
  return (
    <section className='space-y-3'>
      <div className='text-muted-foreground flex flex-wrap justify-between gap-2 text-xs'>
        <span>
          {t('Valid samples {{used}}/3', { used: result.used_outputs })}
        </span>
        <span>{t('Reference data · {{date}}', { date })}</span>
      </div>
      {result.decision === 'unscorable' && (
        <p>{t('Not enough numbers to rank models.')}</p>
      )}
      {result.decision === 'not_model' && (
        <p>{t('The sequence does not resemble a model reply.')}</p>
      )}
      {result.decision === 'partial' && (
        <p>
          {t(
            'Partial results only. Probabilities require three valid samples.'
          )}
        </p>
      )}
      {result.results.length > 0 && (
        <ol className='divide-y rounded-lg border px-3'>
          {result.results.map((candidate, index) => (
            <li key={candidate.model} className='flex items-center gap-3 py-2'>
              <span className='text-muted-foreground text-xs tabular-nums'>
                {index + 1}
              </span>
              <div className='min-w-0 flex-1 break-all'>
                <p className='font-medium'>
                  {candidate.display_name || candidate.model}
                </p>
                <p className='text-muted-foreground text-xs'>
                  {candidate.family_name}
                </p>
              </div>
              {result.decision === 'scored' &&
                candidate.probability != null && (
                  <span className='font-medium tabular-nums'>
                    {percent.format(candidate.probability)}
                  </span>
                )}
            </li>
          ))}
        </ol>
      )}
    </section>
  )
}

type FingerprintProps = FingerprintTarget & { disabled: boolean }

export function ModelFingerprint(props: FingerprintProps) {
  return (
    <FingerprintDialog
      key={JSON.stringify([props.userId, props.model, props.group])}
      {...props}
    />
  )
}

function FingerprintDialog(props: FingerprintProps) {
  const { t } = useTranslation()
  const pending = useRef<AbortController | null>(null)
  const [completed, setCompleted] = useState(0)
  const [open, setOpen] = useState(false)
  const query = useMutation({
    mutationFn: runFingerprint,
    retry: false,
    networkMode: 'always',
    gcTime: 0,
    meta: { errorToast: false },
    onError: markServerErrorHandled,
  })
  useEffect(() => () => pending.current?.abort(), [])

  function close() {
    pending.current?.abort()
    pending.current = null
    query.reset()
    setOpen(false)
    setCompleted(0)
  }

  function start() {
    if (pending.current || props.disabled || !props.model) return
    const controller = new AbortController()
    pending.current = controller
    query.mutate({
      target: props,
      controller,
      onProgress: (count) => {
        if (!controller.signal.aborted) setCompleted(count)
      },
    })
  }

  function errorMessage(error: unknown) {
    if (pending.current?.signal.reason?.name === 'TimeoutError') {
      return t('Task timed out')
    }
    if (
      error instanceof ZodError ||
      error instanceof SyntaxError ||
      error instanceof TypeError
    ) {
      return t('Request failed')
    }
    return getServerErrorMessage(error, t('Request failed'))
  }

  return (
    <Dialog
      title={t('Model fingerprint')}
      description={t(
        'Dubias sends three requests at normal rates. They may use different channels.'
      )}
      trigger={
        <PromptInputButton
          aria-label={t('Model fingerprint')}
          title={t('Model fingerprint')}
          className='text-muted-foreground hover:text-foreground'
          disabled={!props.model || props.disabled}
        >
          <FingerprintIcon size={16} />
        </PromptInputButton>
      }
      open={open}
      onOpenChange={(next) => (next ? setOpen(true) : close())}
      contentClassName='sm:max-w-md'
      showCloseButton={query.isIdle}
      bodyClassName='space-y-4 text-sm'
      footer={
        query.isIdle ? (
          <Button type='button' onClick={start} disabled={props.disabled}>
            {t('Start')}
          </Button>
        ) : (
          <Button type='button' variant='outline' onClick={close}>
            {query.isPending ? t('Stop') : t('Close')}
          </Button>
        )
      }
    >
      <dl className='grid grid-cols-[auto_1fr] gap-x-4 gap-y-1'>
        <dt className='text-muted-foreground'>{t('Model')}</dt>
        <dd className='break-all'>{props.model}</dd>
        <dt className='text-muted-foreground'>{t('Group')}</dt>
        <dd className='break-all'>
          {query.data?.group || props.group || t('Default group')}
        </dd>
      </dl>
      <div aria-live='polite'>
        {query.isPending && (
          <LoadingState
            inline
            size='sm'
            message={t('Samples collected {{completed}}/3', { completed })}
          />
        )}
        {query.isError && (
          <ErrorState
            title={errorMessage(query.error)}
            className='min-h-0 p-2 break-words'
          />
        )}
        {query.data && <Ranking result={query.data} />}
      </div>
      <p className='text-muted-foreground text-xs'>
        {t(
          'Matches are estimates within the Dubias reference set and cannot confirm the model identity.'
        )}
      </p>
    </Dialog>
  )
}
