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
import { FingerprintIcon, ExternalLinkIcon } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ZodError } from 'zod'

import { PromptInputButton } from '@/components/ai-elements/prompt-input'
import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { getServerErrorMessage } from '@/lib/server-error-message'

import { useFingerprint } from '../hooks/use-fingerprint'
import type { FingerprintTarget } from '../lib/dubias'
import { FingerprintOptions } from './fingerprint-options'
import { FingerprintPrice } from './fingerprint-price'
import { FingerprintProgress } from './fingerprint-progress'

type FingerprintProps = FingerprintTarget & { disabled: boolean }

export function ModelFingerprint(props: FingerprintProps) {
  return (
    <FingerprintDialog
      key={JSON.stringify([props.userId, props.model, props.group])}
      {...props}
    />
  )
}

function RoundError(props: { error: unknown; retry?: () => void }) {
  const { t } = useTranslation()
  const error = props.error
  let title = t('Request failed')
  if (error instanceof DOMException && error.name === 'TimeoutError') {
    title = t('Task timed out')
  } else if (
    !(
      error instanceof TypeError ||
      error instanceof ZodError ||
      error instanceof SyntaxError
    )
  ) {
    title = getServerErrorMessage(error, title)
  }
  return (
    <ErrorState
      title={title}
      onRetry={props.retry}
      className='min-h-0 p-2 break-words'
    />
  )
}

function Controls(props: {
  run: ReturnType<typeof useFingerprint>
  disabled: boolean
}) {
  const { t } = useTranslation()
  const run = props.run
  if (run.phase === 'running') {
    return (
      <Button type='button' variant='outline' onClick={run.stop}>
        {t('Stop')}
      </Button>
    )
  }
  if (run.phase === 'preview') {
    return (
      <Button
        type='button'
        disabled={props.disabled || !run.quote}
        onClick={() => void run.start()}
      >
        {t('Start')}
      </Button>
    )
  }
  return (
    <Button type='button' onClick={run.reset}>
      {t('New estimate')}
    </Button>
  )
}

function FingerprintDialog(props: FingerprintProps) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const run = useFingerprint(props, open)
  const preview = run.phase === 'preview'
  return (
    <Dialog
      title={t('Model fingerprint')}
      description={
        <a
          href='https://lm.ikale.io/#/?mode=api'
          target='_blank'
          rel='noopener noreferrer'
          referrerPolicy='no-referrer'
          className='inline-flex items-center gap-1 underline underline-offset-2'
        >
          Dubias
          <ExternalLinkIcon aria-hidden size={12} />
        </a>
      }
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
      onOpenChange={(next) => {
        if (!next) run.reset()
        setOpen(next)
      }}
      contentClassName='overflow-hidden sm:max-w-xl'
      bodyClassName='space-y-4 text-sm'
      footer={<Controls key={run.phase} run={run} disabled={props.disabled} />}
    >
      <dl className='grid grid-cols-[auto_1fr] gap-x-4 gap-y-1'>
        <dt className='text-muted-foreground'>{t('Model')}</dt>
        <dd className='break-all'>{props.model}</dd>
        <dt className='text-muted-foreground'>{t('Group')}</dt>
        <dd className='break-all'>
          {run.quote?.group || props.group || t('Default group')}
        </dd>
      </dl>
      {preview && (
        <FingerprintOptions
          options={run.options}
          change={run.setOptions}
          invalid={run.invalid}
        />
      )}
      <div aria-live='polite' className='space-y-3'>
        {preview && run.quote && <FingerprintPrice quote={run.quote} />}
        {preview && !run.quote && !run.invalid && !run.error && (
          <LoadingState inline size='sm' message={t('Estimated cost')} />
        )}
        {!preview && (
          <FingerprintProgress
            progress={run.progress}
            options={run.options}
            finished={run.phase !== 'running'}
          />
        )}
        {run.phase === 'stopped' && <p>{t('Stopped')}</p>}
        {run.error != null && (
          <RoundError
            error={run.error}
            retry={preview ? run.reset : undefined}
          />
        )}
      </div>
      <div className='text-muted-foreground space-y-1 text-xs'>
        {preview && (
          <p>
            {t(
              'Dubias sends three requests at normal rates. They may use different channels.'
            )}
          </p>
        )}
        <p>{t('Sent requests may still be billed after stopping.')}</p>
        <p>
          {t(
            'Matches are estimates within the Dubias reference set and cannot confirm the model identity.'
          )}
        </p>
      </div>
    </Dialog>
  )
}
