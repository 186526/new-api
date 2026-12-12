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

import type { ToolSearchResult } from './tool-answer'

/**
 * The search half of a Tools answer: one card per hit, in the same shape the
 * chat playground shows server-tool sources in, so a result reads the same
 * whether it came from a chat turn or from a Tools request.
 */
export function ToolSourceCards(props: { results: ToolSearchResult[] }) {
  const { t } = useTranslation()

  if (props.results.length === 0) {
    return <p className='text-muted-foreground text-sm'>{t('No results')}</p>
  }

  return (
    <ol className='flex flex-col gap-2'>
      {props.results.map((result) => (
        <li key={`${result.url}-${result.title}-${result.snippet}`}>
          <div className='bg-muted/30 flex flex-col gap-1 rounded-lg border p-3'>
            {result.url ? (
              <a
                href={result.url}
                target='_blank'
                rel='noreferrer noopener'
                className='text-primary text-sm font-medium underline-offset-4 hover:underline'
              >
                {result.title || result.url}
              </a>
            ) : (
              <p className='text-sm font-medium'>{result.title}</p>
            )}
            {result.url && (
              <p className='text-muted-foreground text-xs break-all'>
                {result.url}
              </p>
            )}
            {result.snippet && (
              <p className='text-muted-foreground text-xs'>{result.snippet}</p>
            )}
          </div>
        </li>
      ))}
    </ol>
  )
}
