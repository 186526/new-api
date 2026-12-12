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
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { cn } from '@/lib/utils'

/**
 * Two columns from `lg` up: the request builder on the left scrolls on its own,
 * the response on the right keeps a bounded height so a long answer never
 * pushes the form off screen. Below `lg` the two panes stack and the page
 * scrolls as a whole.
 *
 * The panes get their height from the surrounding `TabsContent`
 * (`overflow-y-auto` inside `min-h-0`), which is already bounded by the page
 * chrome. The layout therefore sizes itself to the container and never
 * subtracts a viewport offset, which a toolbar of unknown height would falsify.
 */
export function WorkbenchLayout(props: {
  request: ReactNode
  response: ReactNode
  toolbar?: ReactNode
  className?: string
}) {
  const { t } = useTranslation()

  return (
    <div
      data-slot='workbench-layout'
      className={cn('flex size-full min-h-0 flex-col', props.className)}
    >
      {props.toolbar != null && (
        <div
          data-slot='workbench-toolbar'
          className='border-b px-4 py-3 sm:px-6'
        >
          {props.toolbar}
        </div>
      )}
      <div className='grid min-h-0 flex-1 gap-4 p-4 sm:p-6 lg:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]'>
        <section
          data-slot='workbench-request'
          aria-label={t('Request builder')}
          className='flex min-w-0 flex-col gap-4 lg:min-h-0 lg:overflow-y-auto lg:pr-1'
        >
          {props.request}
        </section>
        <section
          data-slot='workbench-response'
          aria-label={t('Response')}
          className='flex min-w-0 flex-col gap-4 lg:min-h-0 lg:overflow-y-auto lg:pr-1'
        >
          {props.response}
        </section>
      </div>
    </div>
  )
}
