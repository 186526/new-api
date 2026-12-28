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
import { within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { expect, it, vi } from 'vitest'

import zh from '@/i18n/locales/zh.json'

import { buildAuditDetails } from '../lib/audit-details'
import { entry, openDetails } from './details-fixture'

it('shows the quota target and committed balances before operator information', async () => {
  const user = userEvent.setup()
  const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
  const { dialog } = await openDetails({
    ...entry,
    action: 'user.quota_override',
    other: {
      op: {
        action: 'user.quota_override',
        params: {
          target_user_id: 42,
          target_username: '1',
          mode: 'override',
          requested_quota: -500000,
          from: 500000,
          to: -500000,
        },
      },
    },
  })
  expect(
    within(dialog).getByText('Override quota for user “1” (ID: 42)')
  ).toBeVisible()
  const target = within(dialog).getByText('Target username')
  const operator = within(dialog).getByText('Operator')
  expect(
    target.compareDocumentPosition(operator) & Node.DOCUMENT_POSITION_FOLLOWING
  ).toBeTruthy()
  expect(within(dialog).getByText('Quota before adjustment')).toBeVisible()
  expect(within(dialog).getByText('Quota after adjustment')).toBeVisible()
  expect(within(dialog).getByText('$1')).toBeVisible()
  expect(within(dialog).getAllByText('-$1')).toHaveLength(2)
  await user.click(within(dialog).getByRole('button', { name: 'Copy User ID' }))
  expect(copy).toHaveBeenCalledWith('42')
})

it('shows failed quota attempts without claiming a balance change', async () => {
  const { dialog } = await openDetails({
    ...entry,
    success: false,
    action: 'user.quota_subtract',
    other: {
      op: {
        action: 'user.quota_subtract',
        params: {
          target_user_id: 42,
          mode: 'subtract',
          requested_quota: 500000,
          from: 1000000,
          to: 500000,
          failure_reason: 'permission_denied',
        },
      },
    },
  })
  expect(within(dialog).getByText('Failed')).toBeVisible()
  expect(within(dialog).getByText('Decrease user quota (ID: 42)')).toBeVisible()
  expect(
    within(dialog).getByText('Insufficient permission to adjust this user')
  ).toBeVisible()
  expect(within(dialog).getByText('$1')).toBeVisible()
  expect(within(dialog).queryByText('Quota before adjustment')).toBeNull()
  expect(within(dialog).queryByText('Quota after adjustment')).toBeNull()
  expect(dialog).not.toHaveTextContent('→')
})

it('distinguishes unchanged zero quota from missing or legacy balance metadata', async () => {
  const i18n = createInstance()
  await i18n.init({ lng: 'en' })
  const unchanged = buildAuditDetails(
    {
      ...entry,
      action: 'user.quota_override',
      other: {
        op: {
          action: 'user.quota_override',
          params: { target_user_id: 42, requested_quota: 0, from: 0, to: 0 },
        },
      },
    },
    i18n.t
  )
  expect(unchanged.summary).toBe('Override user quota (ID: 42)')
  expect(unchanged.operation?.description).toBe(
    'Requested quota: $0 · Quota unchanged · $0 → $0'
  )
  const missing = buildAuditDetails(
    {
      ...entry,
      action: 'user.quota_add',
      other: {
        op: { action: 'user.quota_add', params: { quota: '¥1.000000额度' } },
      },
    },
    i18n.t
  )
  expect(missing.summary).toContain('Target not recorded')
  expect(missing.operation?.description).toBe(
    'Requested quota: ¥1.000000额度 · Not recorded → Not recorded'
  )
  expect(missing.operation?.description).not.toContain('Quota unchanged')
  const legacy = buildAuditDetails(
    {
      ...entry,
      action: 'user.quota_override',
      other: {
        op: {
          action: 'user.quota_override',
          params: { from: 'legacy before', to: 'legacy after' },
        },
      },
    },
    i18n.t
  )
  expect(legacy.operation?.description).toContain(
    'legacy before → legacy after'
  )
})

it.each([
  [
    'redemption.delete_batch',
    '/api/redemption/batch',
    { count: 15 },
    true,
    '批量删除了 15 个兑换码',
  ],
  [
    'redemption.delete_batch',
    '/api/redemption/batch',
    { count: 0 },
    true,
    '批量删除了 0 个兑换码',
  ],
  [
    'redemption.delete',
    '/api/redemption/batch',
    {},
    true,
    '批量删除兑换码（数量未记录）',
  ],
  [
    'redemption.delete_batch',
    '/api/redemption/batch',
    {},
    false,
    '批量删除兑换码失败',
  ],
  ['redemption.delete', '/api/redemption/:id', {}, true, '删除了一个兑换码'],
])(
  'renders redemption audit %s at %s with recorded result %j',
  async (action, route, params, success, summary) => {
    const i18n = createInstance()
    await i18n.init({ lng: 'zh', resources: { zh } })
    const detail = buildAuditDetails(
      {
        ...entry,
        action,
        route,
        method: route.endsWith('/batch') ? 'POST' : 'DELETE',
        success,
        other: { op: { action, params } },
      },
      i18n.t
    )
    expect(detail.summary).toBe(summary)
  }
)

it('shows the affected count separately from requested redemption IDs', async () => {
  const i18n = createInstance()
  await i18n.init({ lng: 'en', resources: {} })
  const detail = buildAuditDetails(
    {
      ...entry,
      action: 'redemption.delete_batch',
      route: '/api/redemption/batch',
      method: 'POST',
      other: {
        op: {
          action: 'redemption.delete_batch',
          params: {
            count: 2,
            total: 4,
            requested_redemption_ids: [11, 12, 11, 999],
          },
        },
      },
    },
    i18n.t
  )
  expect(detail.summary).toBe('Batch deleted 2 redemption codes')
  expect(detail.fields).toEqual(
    expect.arrayContaining([
      { label: 'Count', value: 2 },
      { label: 'Total', value: 4 },
      { label: 'Requested redemption code IDs', value: [11, 12, 11, 999] },
    ])
  )
})
