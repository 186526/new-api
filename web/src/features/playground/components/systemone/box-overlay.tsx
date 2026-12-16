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

import { cn } from '@/lib/utils'

export type SystemOneBox = {
  top: number
  bottom: number
  left: number
  right: number
}

function clampFraction(value: number): number {
  return Math.min(1, Math.max(0, value))
}

function percent(value: number): string {
  return `${clampFraction(value) * 100}%`
}

/**
 * Draws a box answer on the image it was asked about. The contract reports the
 * edges as fractions of the image height and width measured from the top-left
 * corner, so the rectangle is positioned in percentages and needs no image size
 * to be known before the bytes load.
 */
export function BoxOverlay(props: {
  src: string
  alt: string
  boxes: { label: string; box: SystemOneBox }[]
  className?: string
}) {
  const { t } = useTranslation()

  return (
    <figure className={cn('flex min-w-0 flex-col gap-2', props.className)}>
      <div className='bg-muted relative w-fit max-w-full overflow-hidden rounded-lg border'>
        <img
          src={props.src}
          alt={props.alt}
          className='block max-h-96 max-w-full'
        />
        {props.boxes.map((entry) => {
          const top = clampFraction(entry.box.top)
          const bottom = clampFraction(entry.box.bottom)
          const left = clampFraction(entry.box.left)
          const right = clampFraction(entry.box.right)
          const height = Math.max(0, bottom - top)
          const width = Math.max(0, right - left)
          return (
            <div
              key={entry.label}
              data-slot='systemone-box'
              role='img'
              aria-label={`${t('Box')} ${entry.label}`}
              title={entry.label}
              className='pointer-events-none absolute border-2 border-amber-500 bg-amber-500/15'
              style={{
                top: percent(top),
                left: percent(left),
                height: percent(height),
                width: percent(width),
              }}
            >
              <span className='absolute -top-5 left-0 rounded-sm bg-amber-500 px-1 text-[10px] leading-4 font-medium text-black'>
                {entry.label}
              </span>
            </div>
          )
        })}
      </div>
      <figcaption className='text-muted-foreground text-xs'>
        {t('Box coordinates')}
      </figcaption>
    </figure>
  )
}
