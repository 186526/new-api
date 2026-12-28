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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Textarea } from '@/components/ui/textarea'
import { downloadCsv, toCsvLine } from '@/features/usage-logs/lib/export'
import { handleServerError } from '@/lib/handle-server-error'

import { useAdminAction, writeAdmin, type Preview } from './admin-api'

const header = 'name,external_id,email,key,display_name,note'

export function ImportPanel(props: {
  versionId: number
  onBatch: (id: number) => void
}) {
  const { t } = useTranslation()
  const [csv, setCsv] = useState('')
  const [count, setCount] = useState('1')
  const [importId, setImportId] = useState(() => crypto.randomUUID())
  const [preview, setPreview] = useState<Preview>()
  const action = useAdminAction()
  const errors = Object.entries(preview?.errors ?? {})
  function reset() {
    setPreview(undefined)
    setImportId(crypto.randomUUID())
  }
  function submit(check: boolean) {
    action.mutate(async () => {
      const result = await writeAdmin<Preview>('pre-registrations', {
        version_id: props.versionId,
        import_id: importId,
        count: csv ? 0 : Number(count),
        csv,
        preview: check,
      })
      setPreview(result)
      if (result.batch_id) props.onBatch(result.batch_id)
    })
  }
  return (
    <fieldset className='grid gap-3' disabled={action.isPending}>
      <label>
        {t('Quantity')}
        <Input
          type='number'
          min={1}
          max={1000}
          disabled={Boolean(csv)}
          value={count}
          onChange={(event) => {
            reset()
            setCount(event.target.value)
          }}
        />
      </label>
      <Input
        type='file'
        accept='.csv,text/csv'
        aria-label={t('Import CSV')}
        onChange={async (event) => {
          const file = event.target.files?.[0]
          if (!file) return
          reset()
          try {
            setCsv(await file.text())
          } catch (error) {
            handleServerError(error)
          }
        }}
      />
      <label>
        CSV
        <Textarea
          placeholder={header}
          value={csv}
          onChange={(event) => {
            reset()
            setCsv(event.target.value)
          }}
        />
      </label>
      <p className='text-muted-foreground text-xs break-all'>{header}</p>
      <Button
        disabled={
          !props.versionId ||
          (!csv && !(Number(count) >= 1 && Number(count) <= 1000)) ||
          Boolean(preview?.batch_id)
        }
        onClick={() => submit(true)}
      >
        {t('Preview')}
      </Button>
      {preview && (
        <div className='grid gap-2'>
          <p>
            {t('Quantity')} {preview.count} · {t('Quota')} {preview.wallet} ·{' '}
            {t('Subscriptions')} {preview.subscriptions} · {t('Group')}{' '}
            {preview.final_group}
          </p>
          {errors.length > 0 && (
            <>
              <ul className='text-destructive max-h-48 overflow-auto'>
                {errors.map(([row, column]) => (
                  <li key={row}>
                    {row} · {column}
                  </li>
                ))}
              </ul>
              <Button
                variant='outline'
                onClick={() =>
                  downloadCsv('errors.csv', [
                    toCsvLine(['row', 'column']),
                    ...errors.map(toCsvLine),
                  ])
                }
              >
                {t('Download errors')}
              </Button>
            </>
          )}
          {!errors.length && !preview.batch_id && (
            <Button onClick={() => submit(false)}>
              {t('Create accounts')}
            </Button>
          )}
          {preview.batch_id > 0 && (
            <>
              <p>
                {t('Batch ID')} {preview.batch_id}
              </p>
              <p className='max-h-32 overflow-auto break-all'>
                {t('User ID')}{' '}
                {preview.accounts.map((item) => item.user_id).join(', ')}
              </p>
              <Button variant='outline' onClick={reset}>
                {t('New batch')}
              </Button>
            </>
          )}
        </div>
      )}
    </fieldset>
  )
}
