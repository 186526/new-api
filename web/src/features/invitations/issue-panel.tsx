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
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { CopyButton } from '@/components/copy-button'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { downloadCsv, toCsvLine } from '@/features/usage-logs/lib/export'
import {
  formatTimestamp,
  formatTimestampForInput,
  parseTimestampFromInput,
} from '@/lib/format'

import {
  useAdminList,
  useAdminAction,
  writeAdmin,
  type Invitation,
  type Registration,
  type Issue,
  type Version,
} from './admin-api'

type LinkRow = { user: string; url: string; code: string; id: number }
function credentials(invite: Issue, userIds: number[]): LinkRow[] {
  const url = `${window.location.origin}/invite#${invite.secret}`
  if (!userIds.length) return [{ user: '', url, code: '', id: invite.id }]
  return userIds.map((id) => ({
    user: String(id),
    url,
    code: invite.codes?.[id] ?? '',
    id: invite.id,
  }))
}

function Links(props: { rows: LinkRow[]; clear: () => void }) {
  const { t } = useTranslation()
  const exportLinks = () =>
    downloadCsv('invitations.csv', [
      toCsvLine(['id', 'user_id', 'url', 'code']),
      ...props.rows.map((row) =>
        toCsvLine([String(row.id), row.user, row.url, row.code])
      ),
    ])
  return (
    <div className='grid gap-2 rounded-md border p-3'>
      <p>{t('Save the links and codes before closing.')}</p>
      <div className='flex gap-2'>
        <Button onClick={exportLinks}>{t('Export CSV')}</Button>
        <Button variant='outline' onClick={props.clear}>
          {t('Clear')}
        </Button>
      </div>
      <div className='max-h-48 overflow-auto'>
        {props.rows.map((row) => (
          <div
            className='flex flex-wrap items-center gap-2'
            key={`${row.id}-${row.user}`}
          >
            {row.user && <span>#{row.user}</span>}
            <code className='break-all'>{row.url}</code>
            <CopyButton value={row.url} />
            {row.code && (
              <>
                <code className='break-all'>{row.code}</code>
                <CopyButton value={row.code} />
              </>
            )}
          </div>
        ))}
      </div>
    </div>
  )
}

export function IssuePanel(props: {
  batch: number
  version?: Version
  versions: Version[]
}) {
  const { t } = useTranslation()
  const [bound, setBound] = useState(false)
  const [batch, setBatch] = useState('')
  const [filter, setFilter] = useState('3')
  const [selected, setSelected] = useState<number[]>([])
  const [mode, setMode] = useState('code')
  const [capacity, setCapacity] = useState(1)
  const [approval, setApproval] = useState(false)
  const [links, setLinks] = useState<LinkRow[]>([])
  const action = useAdminAction()
  useEffect(() => {
    if (!props.batch) return
    setBatch(String(props.batch))
    setBound(true)
    setSelected([])
  }, [props.batch])
  const query = useAdminList<Registration[]>('pre-registrations', {
    batch_id: batch || undefined,
    status: filter,
    template_id: props.version?.template_id,
  })
  const rows = query.data ?? []
  const targets = bound
    ? rows.filter((row) => selected.includes(row.user_id))
    : []
  const ids = targets.map((row) => row.user_id)
  const versions = bound
    ? targets.map((row) =>
        props.versions.find((version) => version.id === row.version_id)
      )
    : [props.version]
  const total =
    versions.reduce(
      (sum, version) => sum + BigInt(version?.policy.quota ?? 0),
      0n
    ) * BigInt(bound ? 1 : Math.floor(capacity))
  const subscriptions =
    versions.reduce(
      (sum, version) => sum + (version?.policy.plan_ids?.length ?? 0),
      0
    ) * (bound ? 1 : capacity)
  function submit(data: FormData) {
    const payload = {
      version_id: props.version?.id,
      mode,
      capacity,
      approval,
      per_ip: Number(data.get('per_ip')),
      cidrs: String(data.get('cidrs')).trim(),
      label: data.get('label') ?? '',
      expires_at: parseTimestampFromInput(String(data.get('expires_at'))),
    }
    action.mutate(async () => {
      const groups =
        mode === 'personal' && bound ? ids.map((id) => [id]) : [ids]
      for (const group of groups) {
        const invite = await writeAdmin<Issue>('invitations', {
          ...payload,
          user_ids: group,
        })
        setLinks((previous) => [...previous, ...credentials(invite, group)])
      }
    })
  }
  return (
    <div className='grid gap-4'>
      <form
        onSubmit={(event) => {
          event.preventDefault()
          submit(new FormData(event.currentTarget))
        }}
      >
        <fieldset
          className='grid gap-3 sm:grid-cols-2'
          disabled={action.isPending}
        >
          <label className='flex items-center gap-2'>
            <Checkbox checked={bound} onCheckedChange={setBound} />
            {t('Bind accounts')}
          </label>
          <label className='flex items-center gap-2'>
            <Checkbox checked={approval} onCheckedChange={setApproval} />
            {t('Require approval')}
          </label>
          {bound ? (
            <>
              <label>
                {t('Batch ID')}
                <Input
                  value={batch}
                  type='number'
                  min={1}
                  onChange={(event) => {
                    setSelected([])
                    setBatch(event.target.value)
                  }}
                />
              </label>
              <label>
                {t('Status')}
                <NativeSelect
                  className='w-full'
                  value={filter}
                  onChange={(event) => {
                    setSelected([])
                    setFilter(event.target.value)
                  }}
                >
                  <NativeSelectOption value='3'>
                    {t('Pending activation')}
                  </NativeSelectOption>
                  <NativeSelectOption value='4'>
                    {t('Pending approval')}
                  </NativeSelectOption>
                  <NativeSelectOption value='1'>
                    {t('Enabled')}
                  </NativeSelectOption>
                </NativeSelect>
              </label>
              <div className='grid max-h-44 gap-2 overflow-auto rounded-md border p-2 sm:col-span-2'>
                {query.isPending && <LoadingState />}
                {query.isError && (
                  <ErrorState onRetry={() => void query.refetch()} />
                )}
                {query.isSuccess && !rows.length && <span>{t('No Data')}</span>}
                {rows.length > 0 && filter === '3' && (
                  <label className='flex gap-2'>
                    <Checkbox
                      checked={ids.length === rows.length}
                      onCheckedChange={(checked) =>
                        setSelected(
                          checked ? rows.map((row) => row.user_id) : []
                        )
                      }
                    />
                    {t('Select all')}
                  </label>
                )}
                {rows.map((row) => (
                  <label className='flex gap-2' key={row.user_id}>
                    <Checkbox
                      disabled={filter !== '3'}
                      checked={ids.includes(row.user_id)}
                      onCheckedChange={(checked) =>
                        setSelected((current) =>
                          checked
                            ? [...current, row.user_id]
                            : current.filter((id) => id !== row.user_id)
                        )
                      }
                    />
                    #{row.user_id} · {row.display_name || row.name} ·{' '}
                    {row.external_id} · v{row.version_id} · {t('Batch ID')}{' '}
                    {row.batch_id}
                  </label>
                ))}
              </div>
              {ids.length > 1 && (
                <label>
                  {t('Verification')}
                  <NativeSelect
                    className='w-full'
                    value={mode}
                    onChange={(event) => setMode(event.target.value)}
                  >
                    <NativeSelectOption value='code'>
                      {t('Claim code')}
                    </NativeSelectOption>
                    <NativeSelectOption value='key'>
                      {t('Verification key')}
                    </NativeSelectOption>
                    <NativeSelectOption value='email'>
                      {t('Email')}
                    </NativeSelectOption>
                    <NativeSelectOption value='personal'>
                      {t('Personal links')}
                    </NativeSelectOption>
                  </NativeSelect>
                </label>
              )}
              {mode === 'key' && ids.length > 1 && (
                <label>
                  {t('Label')}
                  <Input name='label' maxLength={64} />
                </label>
              )}
            </>
          ) : (
            <label>
              {t('Quantity')}
              <Input
                value={capacity}
                onChange={(event) => setCapacity(Number(event.target.value))}
                required
                type='number'
                min={1}
                max={1000000}
              />
            </label>
          )}
          <label>
            {t('Per IP')}
            <Input name='per_ip' type='number' min={0} defaultValue={0} />
          </label>
          <label>
            IP / CIDR
            <Input name='cidrs' placeholder='192.0.2.0/24, 2001:db8::/32' />
          </label>
          <label>
            {t('Expiration time')}
            <Input
              name='expires_at'
              required
              type='datetime-local'
              defaultValue={formatTimestampForInput(Date.now() / 1000 + 604800)}
            />
          </label>
          <p className='sm:col-span-2'>
            {t('Quota')} {total.toString()} · {t('Subscriptions')}{' '}
            {subscriptions} · {t('Group')}{' '}
            {[...new Set(versions.map((version) => version?.final_group))].join(
              ', '
            )}
          </p>
          <Button
            type='submit'
            disabled={
              Boolean(links.length) ||
              (bound ? !ids.length : !props.version) ||
              versions.includes(undefined)
            }
          >
            {t('Issue links')}
          </Button>
        </fieldset>
      </form>
      {links.length > 0 && <Links rows={links} clear={() => setLinks([])} />}
      <History />
    </div>
  )
}

function History() {
  const { t } = useTranslation()
  const query = useAdminList<Invitation[]>('invitations')
  const action = useAdminAction()
  const [target, setTarget] = useState<Invitation>()
  function update(invite: Invitation, revoke: boolean) {
    action.mutate(async () => {
      const expires =
        Math.max(invite.expires_at, Math.floor(Date.now() / 1000)) + 604800
      await writeAdmin(
        'invitations',
        { id: invite.id, revoke, expires_at: expires },
        'put'
      )
      setTarget(undefined)
    })
  }
  if (query.isPending) return <LoadingState />
  if (query.isError) return <ErrorState onRetry={() => void query.refetch()} />
  return (
    <div className='grid gap-2'>
      {query.data.map((invite) => (
        <div
          key={invite.id}
          className='flex flex-wrap items-center gap-2 border-t pt-2'
        >
          #{invite.id} · {t('Used')} {invite.used}/{invite.capacity} ·{' '}
          {t('Pending approval')} {invite.occupied - invite.used} ·{' '}
          {formatTimestamp(invite.expires_at)}
          {invite.revoked ? (
            <span>{t('Revoked')}</span>
          ) : (
            <>
              <Button
                size='sm'
                variant='outline'
                disabled={action.isPending}
                onClick={() => update(invite, false)}
              >
                {t('Extend 7 days')}
              </Button>
              <Button
                size='sm'
                variant='destructive'
                onClick={() => setTarget(invite)}
              >
                {t('Revoke')}
              </Button>
            </>
          )}
        </div>
      ))}
      <ConfirmDialog
        open={Boolean(target)}
        title={t('Revoke')}
        desc={t('Revoking this link cancels its pending applications.')}
        onOpenChange={(open) => {
          if (!open) setTarget(undefined)
        }}
        handleConfirm={() => {
          if (target) update(target, true)
        }}
        destructive
        isLoading={action.isPending}
      />
    </div>
  )
}
