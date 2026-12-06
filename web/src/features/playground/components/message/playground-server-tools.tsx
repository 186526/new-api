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
import { ChevronDownIcon } from 'lucide-react'
import type { TFunction } from 'i18next'
import { useTranslation } from 'react-i18next'

import {
  Source,
  Sources,
  SourcesContent,
  SourcesTrigger,
} from '@/components/ai-elements/sources'

import type { ServerToolCall } from '../../types'

type PlaygroundServerToolsProps = {
  calls: ServerToolCall[]
}

function getResultCount(call: ServerToolCall): number {
  return call.results_count ?? call.results?.length ?? 0
}

function getTriggerLabel(call: ServerToolCall, t: TFunction): string {
  if (call.status === 'failed') {
    return t('Failed')
  }

  if (call.status === 'skipped') {
    return t('Skipped')
  }

  const count = getResultCount(call)

  return call.tool === 'web_fetch'
    ? t('Read {{count}} pages', { count })
    : t('Searched {{count}} pages', { count })
}

function getTarget(call: ServerToolCall): string | undefined {
  return call.query ?? call.url
}

function getCallKeys(calls: ServerToolCall[]): string[] {
  const occurrences = new Map<string, number>()

  return calls.map((call) => {
    const base = `${call.tool}:${getTarget(call) ?? ''}`
    const occurrence = (occurrences.get(base) ?? 0) + 1
    occurrences.set(base, occurrence)

    return `${base}#${occurrence}`
  })
}

function ServerToolCard(props: { call: ServerToolCall }) {
  const { t } = useTranslation()
  const results = props.call.results ?? []
  const target = getTarget(props.call)

  return (
    <Sources>
      <SourcesTrigger count={getResultCount(props.call)}>
        <p className='font-medium'>{getTriggerLabel(props.call, t)}</p>
        <ChevronDownIcon aria-hidden='true' className='h-4 w-4' />
      </SourcesTrigger>
      <SourcesContent>
        {target && <p className='text-muted-foreground'>{target}</p>}
        {props.call.status === 'failed' ? (
          <p className='text-destructive'>{props.call.error ?? t('Failed')}</p>
        ) : null}
        {props.call.status === 'ok' && results.length === 0 ? (
          <p className='text-muted-foreground'>{t('No results')}</p>
        ) : null}
        {props.call.status === 'ok'
          ? results.map((result) =>
              result.url ? (
                <Source
                  href={result.url}
                  key={`${result.url}-${result.title}`}
                  title={result.title || result.url}
                />
              ) : (
                <p className='font-medium' key={result.title}>
                  {result.title}
                </p>
              )
            )
          : null}
      </SourcesContent>
    </Sources>
  )
}

export function PlaygroundServerTools(props: PlaygroundServerToolsProps) {
  if (props.calls.length === 0) {
    return null
  }

  const keys = getCallKeys(props.calls)

  return (
    <div className='flex flex-col gap-1'>
      {props.calls.map((call, index) => (
        <ServerToolCard call={call} key={keys[index]} />
      ))}
    </div>
  )
}
