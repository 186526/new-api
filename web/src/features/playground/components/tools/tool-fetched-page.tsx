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
import { useTranslation } from 'react-i18next'

import { Response } from '@/components/ai-elements/response'
import { Button } from '@/components/ui/button'
import { FETCH_RANGE } from '@/features/tools-api/lib/tool-call'

import type { ToolFetchResult, ToolOutlineEntry } from './tool-answer'

/** How much of a plain-text page the preview shows before the raw tab takes over. */
const PREVIEW_CHARS = 1200

/**
 * The fetch half of a Tools answer.
 *
 * `moonshot/fetch` answers with the page as markdown, so it is rendered as
 * markdown. `tools/fetch` answers with a JSON document whose `content` is
 * extracted text rather than markdown, so it is shown as a title and a short
 * body preview: rendering it as markdown would re-typeset text that never
 * claimed to be markdown.
 *
 * A page read as a range names where the rest of it is, and a source file also
 * names its declarations. Both are read back through `onReadRange`, which sends
 * the same fetch again for that range.
 */
export function ToolFetchedPage(props: {
  page: ToolFetchResult
  /** Reads another range of the same page; absent when the page is whole. */
  onReadRange?: (offset: number, maxChars: number) => void
  /** The page is being read again, so neither control may start another read. */
  busy?: boolean
}) {
  const { t } = useTranslation()
  const content = props.page.content.trim()

  if (!content) {
    return <p className='text-muted-foreground text-sm'>{t('Empty result')}</p>
  }

  const continuation =
    props.page.truncated &&
    props.page.nextOffset !== undefined &&
    props.onReadRange ? (
      <Button
        type='button'
        variant='outline'
        size='sm'
        className='w-fit'
        disabled={props.busy}
        onClick={() =>
          props.onReadRange?.(props.page.nextOffset ?? 0, FETCH_PAGE_SIZE)
        }
      >
        {t('Continue reading')}
      </Button>
    ) : undefined

  const outline = props.page.outline.length ? (
    <ToolOutline
      entries={props.page.outline}
      busy={props.busy}
      onReadRange={props.onReadRange}
    />
  ) : undefined

  if (props.page.markdown) {
    return (
      <article aria-label={t('Page')} className='flex flex-col gap-3 text-sm'>
        <Response final>{props.page.content}</Response>
        {continuation}
        {outline}
      </article>
    )
  }

  const preview =
    content.length > PREVIEW_CHARS
      ? `${content.slice(0, PREVIEW_CHARS).trimEnd()}…`
      : content

  return (
    <article aria-label={t('Page')} className='flex flex-col gap-3'>
      {props.page.title && (
        <h3 className='text-sm font-medium'>{props.page.title}</h3>
      )}
      <p className='text-muted-foreground text-xs whitespace-pre-wrap'>
        {preview}
      </p>
      {continuation}
      {outline}
    </article>
  )
}

/** How much one continuation reads; the same default range the server names. */
const FETCH_PAGE_SIZE = FETCH_RANGE.defaultMaxChars

/**
 * The declarations or headings a paged answer offers. Each one is a button that
 * reads exactly its own range, which is how a caller reaches one function in a
 * long file without reading the ranges before it.
 */
function ToolOutline(props: {
  entries: ToolOutlineEntry[]
  onReadRange?: (offset: number, maxChars: number) => void
  busy?: boolean
}) {
  const { t } = useTranslation()
  if (!props.onReadRange) return null
  return (
    <section aria-label={t('Outline')} className='flex flex-col gap-1'>
      <h4 className='text-muted-foreground text-xs font-medium'>
        {t('Outline')}
      </h4>
      <ul className='flex flex-wrap gap-1'>
        {props.entries.map((entry) => (
          <li key={`${entry.offset}-${entry.kind}-${entry.name}`}>
            <Button
              type='button'
              variant='ghost'
              size='xs'
              disabled={props.busy}
              onClick={() =>
                props.onReadRange?.(entry.offset, entry.len || FETCH_PAGE_SIZE)
              }
            >
              <span className='text-muted-foreground font-mono'>
                {entry.kind}
              </span>
              <span className='font-mono'>{entry.name}</span>
              {entry.line !== undefined && (
                <span className='text-muted-foreground'>:{entry.line}</span>
              )}
            </Button>
          </li>
        ))}
      </ul>
    </section>
  )
}
