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

import type { ToolFetchResult } from './tool-answer'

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
 */
export function ToolFetchedPage(props: { page: ToolFetchResult }) {
  const { t } = useTranslation()
  const content = props.page.content.trim()

  if (!content) {
    return <p className='text-muted-foreground text-sm'>{t('Empty result')}</p>
  }

  if (props.page.markdown) {
    return (
      <article aria-label={t('Page')} className='text-sm'>
        <Response final>{props.page.content}</Response>
      </article>
    )
  }

  const preview =
    content.length > PREVIEW_CHARS
      ? `${content.slice(0, PREVIEW_CHARS).trimEnd()}…`
      : content

  return (
    <article aria-label={t('Page')} className='flex flex-col gap-2'>
      {props.page.title && (
        <h3 className='text-sm font-medium'>{props.page.title}</h3>
      )}
      <p className='text-muted-foreground text-xs whitespace-pre-wrap'>
        {preview}
      </p>
    </article>
  )
}
