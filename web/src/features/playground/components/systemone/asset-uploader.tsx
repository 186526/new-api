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
import { ImageIcon } from 'lucide-react'
import { useEffect, useId, useMemo, useRef } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Field, FieldDescription, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'

import {
  problemText,
  type SystemOneProblem,
  type SystemOneVisualAsset,
} from '../../lib/systemone-schema'

/** A file name without its extension, safe as a JSON key. */
function assetNameFromFile(fileName: string): string {
  const base = fileName.replace(/\.[^.]*$/, '').trim()
  const normalized = base.replaceAll(/[^\p{L}\p{N}_.-]+/gu, '_')
  return normalized || 'image'
}

/** A multipart part name that cannot collide with the `request` part. */
function partNameFromFile(file: File, taken: string[]): string {
  const base = assetNameFromFile(file.name)
  let candidate = base === 'request' ? `${base}_image` : base
  let index = 2
  while (taken.includes(candidate)) {
    candidate = `${base}_${index}`
    index += 1
  }
  return candidate
}

function uniqueAssetName(base: string, taken: string[]): string {
  if (!taken.includes(base)) return base
  let index = 2
  while (taken.includes(`${base}_${index}`)) index += 1
  return `${base}_${index}`
}

/** The preview URL of an asset, revoked when the asset's file changes. */
function usePreviewUrl(file: File | null): string | undefined {
  const url = useMemo(
    () => (file ? URL.createObjectURL(file) : undefined),
    [file]
  )
  useEffect(() => {
    if (!url) return
    return () => URL.revokeObjectURL(url)
  }, [url])
  return url
}

function AssetRow(props: {
  asset: SystemOneVisualAsset
  index: number
  disabled?: boolean
  problems: SystemOneProblem[]
  onChange: (asset: SystemOneVisualAsset) => void
  onRemove: () => void
}) {
  const { t } = useTranslation()
  const baseId = useId()
  const preview = usePreviewUrl(props.asset.file)

  return (
    <li
      data-slot='systemone-asset'
      className='bg-card flex flex-col gap-2 rounded-lg border p-3'
    >
      <div className='flex flex-wrap items-end gap-2'>
        <Field className='min-w-0 flex-1'>
          <FieldLabel htmlFor={`${baseId}-asset-name`}>{t('Asset')}</FieldLabel>
          <Input
            id={`${baseId}-asset-name`}
            value={props.asset.name}
            disabled={props.disabled}
            onChange={(event) =>
              props.onChange({
                ...props.asset,
                name: event.currentTarget.value,
              })
            }
          />
        </Field>
        <Field className='min-w-0 flex-1'>
          <FieldLabel htmlFor={`${baseId}-part`}>{t('Part')}</FieldLabel>
          <Input
            id={`${baseId}-part`}
            value={props.asset.part}
            disabled={props.disabled}
            onChange={(event) =>
              props.onChange({
                ...props.asset,
                part: event.currentTarget.value,
              })
            }
          />
        </Field>
        <Button
          type='button'
          variant='ghost'
          size='icon-sm'
          aria-label={t('Remove')}
          disabled={props.disabled}
          onClick={props.onRemove}
        >
          <ImageIcon />
        </Button>
      </div>
      {preview ? (
        <img
          src={preview}
          alt={props.asset.name}
          className='max-h-40 w-fit max-w-full rounded border object-contain'
        />
      ) : (
        <p className='text-muted-foreground text-xs'>
          {t('PNG or JPEG')}
        </p>
      )}
      {props.problems.length > 0 && (
        <ul className='text-destructive flex flex-col gap-1 text-xs'>
          {props.problems.map((item) => (
            <li key={`${item.loc.join('.')}:${item.message}`}>
              {problemText(item, t)}
            </li>
          ))}
        </ul>
      )}
    </li>
  )
}

/**
 * Picks the images a request attaches. Each row keeps three names apart: the
 * asset name keys the `assets` object, the part name is the multipart field of
 * the bytes, and both default from the file name so a rename is only needed
 * when the document's own wording wants another key.
 */
export function AssetUploader(props: {
  assets: SystemOneVisualAsset[]
  disabled?: boolean
  problems: Map<string, SystemOneProblem[]>
  onChange: (assets: SystemOneVisualAsset[]) => void
}) {
  const { t } = useTranslation()
  const inputRef = useRef<HTMLInputElement>(null)

  function addFiles(files: File[]) {
    const next = [...props.assets]
    const names = next.map((asset) => asset.name)
    const parts = next.map((asset) => asset.part)
    for (const file of files) {
      const part = partNameFromFile(file, parts)
      next.push({
        name: uniqueAssetName(assetNameFromFile(file.name), names),
        part,
        file,
      })
      parts.push(part)
    }
    props.onChange(next)
  }

  return (
    <div className='flex flex-col gap-3'>
      <div className='flex flex-wrap items-center gap-2'>
        <input
          ref={inputRef}
          type='file'
          accept='image/png,image/jpeg'
          multiple
          hidden
          onChange={(event) => {
            addFiles([...(event.currentTarget.files ?? [])])
            event.currentTarget.value = ''
          }}
        />
        <Button
          type='button'
          variant='outline'
          size='sm'
          disabled={props.disabled}
          onClick={() => inputRef.current?.click()}
        >
          {t('Upload')}
        </Button>
        <FieldDescription>{t('PNG or JPEG')}</FieldDescription>
      </div>

      {props.assets.length > 0 && (
        <ul className='flex flex-col gap-2'>
          {props.assets.map((asset, index) => (
            <AssetRow
              // eslint-disable-next-line react/no-array-index-key -- Assets are edited in place and may share a name while being renamed.
              key={index}
              asset={asset}
              index={index}
              disabled={props.disabled}
              problems={props.problems.get(asset.name.trim()) ?? []}
              onChange={(next) => {
                const assets = [...props.assets]
                assets[index] = next
                props.onChange(assets)
              }}
              onRemove={() =>
                props.onChange(props.assets.filter((_, at) => at !== index))
              }
            />
          ))}
        </ul>
      )}
    </div>
  )
}
