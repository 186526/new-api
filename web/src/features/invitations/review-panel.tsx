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

import { ConfirmDialog } from '@/components/confirm-dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'

import {
  useAdminAction,
  useAdminList,
  writeAdmin,
  type Application,
  type Version,
} from './admin-api'

export function ReviewPanel(props: { versions: Version[] }) {
  const { t } = useTranslation()
  const [selected, setSelected] = useState<number[]>([])
  const [approve, setApprove] = useState<boolean>()
  const [reason, setReason] = useState('')
  const query = useAdminList<Application[]>('invitation-applications')
  const action = useAdminAction()
  if (query.isPending) return <LoadingState />
  if (query.isError) return <ErrorState onRetry={() => void query.refetch()} />
  const rows = query.data.filter((item) => item.status === 'pending')
  const ids = rows
    .filter((row) => selected.includes(row.id))
    .map((row) => row.id)
  const review = () =>
    action.mutate(
      async () => {
        await writeAdmin('invitation-applications', { ids, approve, reason })
        setSelected([])
        setReason('')
      },
      { onSettled: () => setApprove(undefined) }
    )
  return (
    <div className='grid gap-3'>
      {!rows.length && <p>{t('No Data')}</p>}
      {rows.map((row) => {
        const version = props.versions.find(
          (item) => item.id === row.version_id
        )
        return (
          <label
            key={row.id}
            className='flex flex-wrap items-center gap-2 rounded-lg border p-3'
          >
            <Checkbox
              checked={selected.includes(row.id)}
              onCheckedChange={(checked) =>
                setSelected((current) =>
                  checked
                    ? [...current, row.id]
                    : current.filter((id) => id !== row.id)
                )
              }
            />
            {t('User ID')} {row.user_id} · {row.ip} · v{row.version_id}
            {version && (
              <span>
                {version.policy.name} · {t('Quota')} {version.policy.quota} ·{' '}
                {version.final_group} · {t('Subscriptions')}{' '}
                {version.policy.plan_ids?.length ?? 0}
              </span>
            )}
          </label>
        )
      })}
      <Input
        value={reason}
        maxLength={255}
        onChange={(event) => setReason(event.target.value)}
        aria-label={t('Public reason')}
        placeholder={t('Public reason')}
      />
      <div className='flex gap-2'>
        <Button disabled={!ids.length} onClick={() => setApprove(true)}>
          {t('Approve')}
        </Button>
        <Button
          variant='destructive'
          disabled={!ids.length || !reason.trim()}
          onClick={() => setApprove(false)}
        >
          {t('Reject')}
        </Button>
      </div>
      <ConfirmDialog
        open={approve !== undefined}
        title={approve ? t('Approve') : t('Reject')}
        desc={`${t('Quantity')} ${ids.length}`}
        onOpenChange={(open) => {
          if (!open) setApprove(undefined)
        }}
        destructive={!approve}
        handleConfirm={review}
        isLoading={action.isPending}
      />
    </div>
  )
}
