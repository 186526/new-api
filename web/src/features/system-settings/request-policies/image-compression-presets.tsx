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
import { useFormContext, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'

import {
  imageCompressionDefaults,
  type ImageCompressionSettings,
} from './image-compression-settings'

export function ImageCompressionPresets(props: { enabled: boolean }) {
  const { t } = useTranslation()
  const form = useFormContext<ImageCompressionSettings>()
  function preset(changes: Partial<ImageCompressionSettings>) {
    const keys = [
      'min_bytes_kb',
      'min_dimension',
      'max_dimension',
      'target_format',
      'jpeg_quality',
      'resampler',
    ] as const
    for (const key of keys) {
      form.setValue(key, changes[key] ?? imageCompressionDefaults[key], {
        shouldDirty: true,
      })
    }
    void form.trigger()
  }

  const watchedMaxEdge = useWatch({
    control: form.control,
    name: 'max_dimension',
  })
  const watchedQuality = useWatch({
    control: form.control,
    name: 'jpeg_quality',
  })
  const watchedMinKb = useWatch({ control: form.control, name: 'min_bytes_kb' })
  const watchedResampler = useWatch({
    control: form.control,
    name: 'resampler',
  })

  let activePreset: 'smaller' | 'quality' | 'balanced' | null = null
  if (
    watchedMaxEdge === 1024 &&
    watchedQuality === 62 &&
    watchedMinKb === 128 &&
    watchedResampler === 'bilinear'
  ) {
    activePreset = 'smaller'
  } else if (
    watchedMaxEdge === 4096 &&
    watchedQuality === 92 &&
    watchedMinKb === 1024
  ) {
    activePreset = 'quality'
  } else if (
    watchedMaxEdge === imageCompressionDefaults.max_dimension &&
    watchedQuality === imageCompressionDefaults.jpeg_quality &&
    watchedMinKb === imageCompressionDefaults.min_bytes_kb
  ) {
    activePreset = 'balanced'
  }
  return (
    <div className='grid gap-2 sm:grid-cols-3'>
      <Button
        type='button'
        variant={activePreset === 'balanced' ? 'secondary' : 'outline'}
        className='h-auto flex-col items-start gap-0.5 px-3 py-2.5 text-left'
        disabled={!props.enabled}
        onClick={() => preset({})}
      >
        <span className='text-sm font-medium'>{t('Balanced')}</span>
        <span className='text-muted-foreground text-xs font-normal'>
          2048px · Q82 · Catmull–Rom
        </span>
      </Button>
      <Button
        type='button'
        variant={activePreset === 'smaller' ? 'secondary' : 'outline'}
        className='h-auto flex-col items-start gap-0.5 px-3 py-2.5 text-left'
        disabled={!props.enabled}
        onClick={() =>
          preset({
            min_bytes_kb: 128,
            min_dimension: 1024,
            max_dimension: 1024,
            jpeg_quality: 62,
            resampler: 'bilinear',
          })
        }
      >
        <span className='text-sm font-medium'>{t('Smaller files')}</span>
        <span className='text-muted-foreground text-xs font-normal'>
          1024px · Q62 · Bilinear
        </span>
      </Button>
      <Button
        type='button'
        variant={activePreset === 'quality' ? 'secondary' : 'outline'}
        className='h-auto flex-col items-start gap-0.5 px-3 py-2.5 text-left'
        disabled={!props.enabled}
        onClick={() =>
          preset({
            min_bytes_kb: 1024,
            min_dimension: 4096,
            max_dimension: 4096,
            jpeg_quality: 92,
          })
        }
      >
        <span className='text-sm font-medium'>{t('Higher quality')}</span>
        <span className='text-muted-foreground text-xs font-normal'>
          4096px · Q92 · Catmull–Rom
        </span>
      </Button>
    </div>
  )
}
