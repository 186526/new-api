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
import type { TFunction } from 'i18next'
import { useId, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { EmptyState } from '@/components/empty-state'
import { LoadingState } from '@/components/loading-state'
import { Badge } from '@/components/ui/badge'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { cn } from '@/lib/utils'

export type ResponseStatus = {
  /** HTTP status of the answered request. */
  status: number
  ok: boolean
  /** Round-trip time in milliseconds. */
  durationMs?: number
  inputTokens?: number
  outputTokens?: number
}

function statusVariant(status: ResponseStatus): 'destructive' | 'secondary' {
  return status.ok ? 'secondary' : 'destructive'
}

function parseBody(raw: string): { pretty: string; json: boolean } {
  try {
    return { pretty: JSON.stringify(JSON.parse(raw), null, 2), json: true }
  } catch {
    return { pretty: raw, json: false }
  }
}

function formattedContent(
  props: {
    pending?: boolean
    loading?: ReactNode
    response?: ResponseStatus
    formatted?: ReactNode
    empty?: ReactNode
  },
  t: TFunction
): ReactNode {
  if (props.pending) {
    return props.loading ?? <LoadingState inline message={t('Running...')} />
  }
  if (!props.response) {
    return (
      props.empty ?? (
        <EmptyState
          title={t('No response yet.')}
          description={t('Run a request to see its answer here.')}
          className='min-h-[240px]'
        />
      )
    )
  }
  return (
    props.formatted ?? (
      <p className='text-muted-foreground text-sm'>
        {t('No structured view for this response.')}
      </p>
    )
  )
}

/**
 * The right-hand pane of a workbench: the status header, then the answer as
 * the workbench's own structured view, as raw text, and as a copyable curl.
 *
 * `formatted` is a render prop because each protocol renders its answer
 * differently; the other two tabs are the same for every protocol.
 */
export function ResponseViewer(props: {
  /** The answered request; omitted until one has run. */
  response?: ResponseStatus
  body?: string
  /** The model the answered request was sent to, shown beside the status. */
  model?: string
  /** Rendered in the Formatted tab by the workbench that owns the protocol. */
  formatted?: ReactNode
  curl?: string
  pending?: boolean
  /** Overrides the empty, pending and formatted states. */
  empty?: ReactNode
  loading?: ReactNode
  className?: string
}) {
  const { t } = useTranslation()
  const id = useId()
  const body = props.body ?? ''
  const parsed = parseBody(body)

  return (
    <div
      data-slot='response-viewer'
      className={cn('flex min-w-0 flex-col gap-3', props.className)}
    >
      <header className='flex flex-wrap items-center gap-2'>
        <h2 className='text-sm font-medium'>{t('Response')}</h2>
        {props.response && (
          <>
            <Badge
              variant={statusVariant(props.response)}
              aria-label={t('HTTP {{status}}', {
                status: props.response.status,
              })}
            >
              {props.response.status}
            </Badge>
            {props.response.durationMs !== undefined && (
              <span className='text-muted-foreground text-xs tabular-nums'>
                {t('{{value}}ms', {
                  value: Math.round(props.response.durationMs),
                })}
              </span>
            )}
            {(props.response.inputTokens !== undefined ||
              props.response.outputTokens !== undefined) && (
              <span className='text-muted-foreground text-xs tabular-nums'>
                {t('Token usage: {{value}}', {
                  value:
                    (props.response.inputTokens ?? 0) +
                    (props.response.outputTokens ?? 0),
                })}
              </span>
            )}
            {!props.response.ok && (
              <span className='text-destructive text-xs'>
                {t('Request failed')}
              </span>
            )}
          </>
        )}
        {props.model && (
          <span
            data-slot='response-model'
            className='text-muted-foreground min-w-0 truncate font-mono text-xs'
          >
            {props.model}
          </span>
        )}
      </header>

      <Tabs defaultValue='formatted' className='min-h-0'>
        <TabsList aria-label={t('Response view')}>
          <TabsTrigger value='formatted'>{t('Formatted')}</TabsTrigger>
          <TabsTrigger value='raw'>{t('Raw')}</TabsTrigger>
          <TabsTrigger value='curl'>{t('cURL')}</TabsTrigger>
        </TabsList>
        <TabsContent value='formatted' className='min-h-0'>
          {formattedContent(props, t)}
        </TabsContent>
        <TabsContent value='raw' className='min-h-0'>
          {body ? (
            <div className='relative'>
              <pre
                id={`${id}-raw`}
                data-format={parsed.json ? 'json' : 'text'}
                className='bg-muted max-h-[60vh] min-h-24 overflow-auto rounded-md p-3 font-mono text-xs break-words whitespace-pre-wrap'
              >
                <code>{parsed.pretty}</code>
              </pre>
              <CopyButton
                value={body}
                className='bg-background/80 absolute top-2 right-2'
                size='icon'
                variant='outline'
              />
            </div>
          ) : (
            <p className='text-muted-foreground text-sm'>
              {t('No response yet.')}
            </p>
          )}
        </TabsContent>
        <TabsContent value='curl' className='min-h-0'>
          {props.curl ? (
            <div className='relative'>
              <pre className='bg-muted max-h-[60vh] min-h-24 overflow-auto rounded-md p-3 font-mono text-xs break-words whitespace-pre-wrap'>
                <code>{props.curl}</code>
              </pre>
              <CopyButton
                value={props.curl}
                aria-label={t('Copy cURL')}
                className='bg-background/80 absolute top-2 right-2'
                size='icon'
                variant='outline'
              />
            </div>
          ) : (
            <p className='text-muted-foreground text-sm'>
              {t('Nothing to export yet.')}
            </p>
          )}
        </TabsContent>
      </Tabs>
    </div>
  )
}
